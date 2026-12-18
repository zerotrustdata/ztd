// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/security"
	"github.com/zerotrustdata/ztd/internal/services/execution"
	"github.com/zerotrustdata/ztd/internal/services/logging"
	"github.com/zerotrustdata/ztd/internal/services/operatorcapability"
	"github.com/zerotrustdata/ztd/internal/services/webegress"
)

// isValidIdentifier validates SQLite identifiers to prevent SQL injection.
// SQLite identifiers must start with a letter or underscore, followed by letters, digits, or underscores.
func isValidIdentifier(name string) bool {
	if len(name) == 0 {
		return false
	}
	for i, r := range name {
		if i == 0 {
			if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && r != '_' {
				return false
			}
		} else {
			if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' {
				return false
			}
		}
	}
	return true
}

// NativeToolHandler executes native tools compiled into the Node binary.
type NativeToolHandler struct {
	registry          *ToolRegistry
	logger            *slog.Logger
	eventReceiptQuery EventReceiptQuery
	// operatorAuthority is set only on an executing Operator's handler. It
	// scopes event_receipt_list to the Operator's own authoritative ledger.
	operatorAuthority *eventReceiptListAuthority
	// fsGrep runs search_file and search_directory against the executing
	// runtime's WorkDir.
	fsGrep *execution.FsGrepService
	// webEgress executes web_search and web_fetch on web-capable outbound
	// Operators. Nil everywhere else, so both tools fail closed.
	webEgress webegress.Executor
	// workspaceRoot, when non-empty, confines workspace-safe file native tools
	// strictly within this directory (used by WORKSPACE_ONLY Operators).
	workspaceRoot string
}

// NewNativeToolHandler creates a new native tool handler with all native tools
// explicitly registered. This avoids init()-based auto-registration and
// mutable global state.
func NewNativeToolHandler(logger *slog.Logger) (*NativeToolHandler, error) {
	registry := NewToolRegistry()
	if err := RegisterNativeTools(registry); err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrMCPNativeToolRegistration, err)
	}
	return &NativeToolHandler{
		registry: registry,
		logger:   logger,
	}, nil
}

// NewOperatorNativeToolHandler constructs the native tool host for an
// executing Operator's Actuator. It serves the same registry as the Gateway
// against the Operator's own local-first events store, and event_receipt_list runs
// under the Operator-local ledger authority: investigation_id is mandatory and
// the query is scoped to operatorID across that Operator's sessions. The
// identity and local store are required because a missing one cannot
// establish authoritative evidence; grep is required so the search tools run
// against the Operator's own WorkDir.
func NewOperatorNativeToolHandler(logger *slog.Logger, operatorID string, query EventReceiptQuery, grep *execution.FsGrepService) (*NativeToolHandler, error) {
	if operatorID == "" {
		return nil, fmt.Errorf("operator native tool handler: %w", constants.ErrOperatorIDMissing)
	}
	if query == nil {
		return nil, fmt.Errorf("operator native tool handler: %w", constants.ErrMCPEventReceiptQueryNotConfigured)
	}
	if grep == nil {
		return nil, fmt.Errorf("operator native tool handler: %w", constants.ErrMCPFsGrepNotConfigured)
	}
	h, err := NewNativeToolHandler(logger)
	if err != nil {
		return nil, fmt.Errorf("operator native tool handler: %w", err)
	}
	h.eventReceiptQuery = query
	h.operatorAuthority = &eventReceiptListAuthority{operatorID: operatorID, name: "operator_local_ledger"}
	h.fsGrep = grep
	return h, nil
}

// SetEventReceiptQuery wires the configured local audit-store read interface into the
// handler so the event_receipt_list and event_receipt_get native tools can
// query signed EventReceipt records under governed dispatch. Called after
// construction once the Gateway's local-first events store is available.
func (h *NativeToolHandler) SetEventReceiptQuery(q EventReceiptQuery) {
	h.eventReceiptQuery = q
}

// SetFsGrepService wires the runtime's FsGrepService into the handler so the
// search_file and search_directory native tools resolve paths against its
// WorkDir. Without it those tools fail closed with
// constants.ErrMCPFsGrepNotConfigured.
func (h *NativeToolHandler) SetFsGrepService(grep *execution.FsGrepService) {
	h.fsGrep = grep
}

// SetWebEgressExecutor wires the executing outbound Operator's governed web
// egress executor into the handler. Only outbound Operators carrying the web
// capability configure this; without it web_search and web_fetch fail closed.
func (h *NativeToolHandler) SetWebEgressExecutor(exec webegress.Executor) {
	h.webEgress = exec
}

// SetWorkspaceRoot confines workspace file native tools strictly within dir
// (resolving relative paths against dir and rejecting any path escaping dir or
// entering .ztd/). An empty dir disables confinement (HOST profile default).
func (h *NativeToolHandler) SetWorkspaceRoot(dir string) {
	h.workspaceRoot = strings.TrimSpace(dir)
}

type workspaceRootContextKey struct{}

func withWorkspaceRoot(ctx context.Context, root string) context.Context {
	return context.WithValue(ctx, workspaceRootContextKey{}, root)
}

func workspaceRootFromContext(ctx context.Context) (string, bool) {
	root, ok := ctx.Value(workspaceRootContextKey{}).(string)
	if !ok || root == "" {
		return "", false
	}
	return root, true
}

// resolveToolPath resolves path for a native file tool. When ctx carries a
// workspace confinement root, path is confined via security.ConfinePathToWorkspace;
// otherwise it returns path unchanged so existing HOST-profile tools keep their
// exact path resolution behavior.
func resolveToolPath(ctx context.Context, path string) (string, bool, error) {
	root, confined := workspaceRootFromContext(ctx)
	if !confined {
		return path, false, nil
	}
	resolved, err := security.ConfinePathToWorkspace(path, root)
	if err != nil {
		return "", true, err
	}
	return resolved, true, nil
}

// readBoundedRegularFile validates that absPath is a regular file within
// maxBytes (rejecting directories, FIFOs, and oversized files before reading)
// and reads at most maxBytes bytes.
func readBoundedRegularFile(absPath string, maxBytes int64) ([]byte, error) {
	info, err := os.Stat(absPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrMCPReadFile, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%w: %w: %s", constants.ErrMCPReadFile, constants.ErrPathIsDirectory, absPath)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: non-regular file", constants.ErrMCPReadFile)
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("%w: %d > %d bytes", constants.ErrPayloadExceedsLimit, info.Size(), maxBytes)
	}
	f, err := os.Open(absPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrMCPReadFile, err)
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrMCPReadFile, err)
	}
	if !finfo.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: non-regular file", constants.ErrMCPReadFile)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrMCPReadFile, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: %d > %d bytes", constants.ErrPayloadExceedsLimit, len(data), maxBytes)
	}
	return data, nil
}

// HandleTool executes a native tool by name and returns the result.
func (h *NativeToolHandler) HandleTool(ctx context.Context, toolName string, arguments json.RawMessage) (CallToolResult, error) {
	if h.logger != nil {
		h.logger.Info("Executing native tool", "tool", toolName)
	}
	if h.workspaceRoot != "" {
		if err := operatorcapability.ValidateExecutionProfileNativeTool(constants.OperatorExecutionProfileWorkspaceOnly, toolName); err != nil {
			return CallToolResult{}, err
		}
	}
	tool, ok := h.registry.Get(toolName)
	if !ok {
		if h.logger != nil {
			h.logger.Error("Unknown native tool requested", "tool", toolName)
		}
		availableTools := h.registry.List()
		toolNames := make([]string, 0, len(availableTools))
		for _, t := range availableTools {
			toolNames = append(toolNames, t.Name())
		}
		return CallToolResult{}, fmt.Errorf("%w: %s (available tools: %s)", constants.ErrMCPNativeToolUnknown, toolName, strings.Join(toolNames, ", "))
	}
	if h.eventReceiptQuery != nil {
		ctx = withEventReceiptQuery(ctx, h.eventReceiptQuery)
	}
	if h.operatorAuthority != nil {
		ctx = withEventReceiptListAuthority(ctx, *h.operatorAuthority)
	}
	if h.fsGrep != nil {
		ctx = withFsGrepService(ctx, h.fsGrep)
	}
	if h.webEgress != nil {
		ctx = withWebEgressExecutor(ctx, h.webEgress)
	}
	if h.workspaceRoot != "" {
		ctx = withWorkspaceRoot(ctx, h.workspaceRoot)
	}
	if len(arguments) == 0 {
		arguments = json.RawMessage("{}")
	}
	result, err := tool.Execute(ctx, arguments)
	if h.logger != nil {
		if err != nil {
			// Native tool errors embed the requested paths and arguments.
			h.logger.Error("Native tool execution failed", slog.Any("tool", toolName), logging.ErrorKind(err))
		} else {
			h.logger.Info("Native tool execution completed", "tool", toolName)
		}
	}
	return result, err
}

// ListTools returns all registered native tools.
func (h *NativeToolHandler) ListTools() []NativeTool {
	return h.registry.List()
}

// ToolResultSummary joins a tool result's text content into the receipt
// summary stamped by the Actuator, defaulting to "completed" for tools that
// return no text.
func ToolResultSummary(result CallToolResult) string {
	var sb strings.Builder
	for _, c := range result.Content {
		if c.Type == "text" {
			sb.WriteString(c.Text)
			sb.WriteString("\n")
		}
	}
	summary := strings.TrimRight(sb.String(), "\n")
	if summary == "" {
		return "completed"
	}
	return summary
}

// scrubLine redacts sensitive patterns from log lines.
func scrubLine(line string) string {
	scrubbed := line

	sensitivePatterns := []struct {
		pattern string
		repl    string
	}{
		{`password[=:]\s*\S+`, "password=REDACTED"},
		{`api[_-]?key[=:]\s*\S+`, "api_key=REDACTED"},
		{`secret[=:]\s*\S+`, "secret=REDACTED"},
		{`token[=:]\s*\S+`, "token=REDACTED"},
		{`bearer\s+\S+`, "bearer REDACTED"},
	}

	for _, sp := range sensitivePatterns {
		re := regexp.MustCompile(`(?i)` + sp.pattern)
		scrubbed = re.ReplaceAllString(scrubbed, sp.repl)
	}

	return scrubbed
}

// maskSecret redacts secret values in configuration lines.
func maskSecret(line string) string {
	if strings.Contains(strings.ToLower(line), "password") ||
		strings.Contains(strings.ToLower(line), "secret") ||
		strings.Contains(strings.ToLower(line), "token") ||
		strings.Contains(strings.ToLower(line), "key") {
		return "REDACTED"
	}
	return line
}

// parseSocketAddr parses /proc/net socket address format.
func parseSocketAddr(hexAddr string) (string, int, error) {
	if len(hexAddr) < 8 {
		return "0.0.0.0", 0, nil
	}

	portHex := hexAddr[len(hexAddr)-4:]
	ipHex := hexAddr[:len(hexAddr)-4]

	port, err := strconv.ParseInt(portHex, 16, 32)
	if err != nil {
		return "0.0.0.0", 0, fmt.Errorf("%w: %w", constants.ErrMCPParseSocketPort, err)
	}

	var ip string
	if len(ipHex) == 8 {
		octets := make([]int64, 4)
		for i := 0; i < 4; i++ {
			start := 6 - (i * 2)
			end := start + 2
			octet, err := strconv.ParseInt(ipHex[start:end], 16, 32)
			if err != nil {
				return "0.0.0.0", 0, fmt.Errorf("%w: %w", constants.ErrMCPParseSocketIPOctet, err)
			}
			octets[i] = octet
		}
		ip = fmt.Sprintf("%d.%d.%d.%d", octets[0], octets[1], octets[2], octets[3])
	} else {
		ip = "unknown"
	}

	return ip, int(port), nil
}
