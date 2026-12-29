// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// RenderedConfig is a human-ready native MCP configuration snippet for an agent,
// used by `ztd mcp agent show <agent>`.
type RenderedConfig struct {
	Format  ConfigFormat
	Path    string
	Snippet string
}

// mcpConfig is the mcpServers JSON structure shared by Claude, Cursor, Devin,
// and Gemini.
type mcpConfig struct {
	MCPServers   map[string]mcpServer `json:"mcpServers"`
	ExcludeTools []string             `json:"excludeTools,omitempty"`
}

// mcpServer is a single stdio MCP server entry.
type mcpServer struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

// clineMCPServer is a single stdio MCP server entry in Cline's
// cline_mcp_settings.json.
type clineMCPServer struct {
	Command  string   `json:"command"`
	Args     []string `json:"args"`
	Disabled bool     `json:"disabled"`
}

// vsCodeStdioServer is a single stdio server entry in VS Code's mcp.json.
type vsCodeStdioServer struct {
	Type    string   `json:"type"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

// vsCodeConfig is the top-level structure of VS Code's mcp.json.
type vsCodeConfig struct {
	Servers map[string]vsCodeStdioServer `json:"servers"`
}

// geminiSettings is the typed view of Gemini's settings.json used by verification.
type geminiSettings struct {
	MCPServers map[string]mcpServer `json:"mcpServers,omitempty"`
	Tools      *geminiToolsConfig   `json:"tools,omitempty"`
}

// geminiToolsConfig controls Gemini's built-in tool enablement. When
// tools.core is set to any value only the listed tools are enabled; an empty
// array means zero built-in tools, so every action must go through MCP.
type geminiToolsConfig struct {
	Core    []string `json:"core"`
	Exclude []string `json:"exclude,omitempty"`
}

// gooseConfig is the Goose config.yaml structure (an extensions map).
type gooseConfig struct {
	Extensions map[string]gooseExtension `yaml:"extensions"`
}

type gooseExtension struct {
	Enabled bool           `yaml:"enabled"`
	Config  gooseExtConfig `yaml:"config"`
}

// gooseExtConfig holds the stdio transport configuration for a Goose extension.
type gooseExtConfig struct {
	Type        string   `yaml:"type"`
	Name        string   `yaml:"name"`
	Cmd         string   `yaml:"cmd"`
	Args        []string `yaml:"args"`
	Description string   `yaml:"description"`
	Timeout     int      `yaml:"timeout"`
}

// hermesDisabledToolsets lists the built-in Hermes toolsets that perform local
// shell, filesystem, web, or browser I/O outside ztd governance.
var hermesDisabledToolsets = []string{"terminal", "file", "web", "browser"}

// hermesConfig is the typed view of Hermes Agent's config.yaml used by verification.
type hermesConfig struct {
	MCPServers map[string]hermesMCPServer `yaml:"mcp_servers"`
	Agent      *hermesAgentConfig         `yaml:"agent,omitempty"`
}

type hermesMCPServer struct {
	Command string   `yaml:"command"`
	Args    []string `yaml:"args"`
}

type hermesAgentConfig struct {
	DisabledToolsets []string `yaml:"disabled_toolsets,omitempty"`
}

// openClawDeniedToolGroups lists OpenClaw's built-in tool groups that perform
// local execution, filesystem, or web I/O outside ztd governance. Note:
// tools.profile is intentionally left unset (not "minimal") because "minimal"
// hides configured MCP servers in OpenClaw.
var openClawDeniedToolGroups = []string{"group:runtime", "group:fs", "group:web"}

// openClawConfig is the typed view of OpenClaw's openclaw.json used by verification.
type openClawConfig struct {
	MCP   *openClawMCPBlock   `json:"mcp,omitempty"`
	Tools *openClawToolsBlock `json:"tools,omitempty"`
}

type openClawMCPBlock struct {
	Servers map[string]mcpServer `json:"servers,omitempty"`
}

type openClawToolsBlock struct {
	Deny []string `json:"deny,omitempty"`
}

// openCodeSchemaURL is the canonical JSON Schema URL for OpenCode configs.
const openCodeSchemaURL = "https://opencode.ai/config.json"

// openCodeDeniedPermissions lists built-in OpenCode tools denied so local I/O
// routes through the ztd MCP server.
var openCodeDeniedPermissions = []string{
	"bash",
	"read",
	"edit",
	"glob",
	"grep",
	"webfetch",
	"websearch",
}

// openCodeConfig is the typed view of OpenCode's opencode.json used by verification.
type openCodeConfig struct {
	Schema     string                  `json:"$schema,omitempty"`
	MCP        *openCodeMCPBlock       `json:"mcp,omitempty"`
	Permission map[string]string       `json:"permission,omitempty"`
}

type openCodeMCPBlock struct {
	Servers map[string]openCodeLocalServer `json:"servers,omitempty"`
}

type openCodeLocalServer struct {
	Type     string   `json:"type"`
	Command  []string `json:"command"`
	Disabled bool     `json:"disabled"`
}

// mergeJSONObject parses existing JSON (if non-empty) into a raw field map so
// all unknown user settings (themes, auth, model choices, other MCP servers)
// survive the read-modify-write cycle verbatim without decoding into any,
// applies mutate, and returns pretty-printed JSON.
func mergeJSONObject(existing []byte, mutate func(root map[string]json.RawMessage) error) ([]byte, error) {
	root := make(map[string]json.RawMessage)
	if len(strings.TrimSpace(string(existing))) > 0 {
		if err := json.Unmarshal(existing, &root); err != nil {
			return nil, fmt.Errorf("%w: %w", constants.ErrInvalidJSONResponse, err)
		}
		if root == nil {
			root = make(map[string]json.RawMessage)
		}
	}
	if err := mutate(root); err != nil {
		return nil, err
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("agent: marshal json config: %w", err)
	}
	return append(out, '\n'), nil
}

func nestedJSONObject(parent map[string]json.RawMessage, key string) (map[string]json.RawMessage, error) {
	nested := make(map[string]json.RawMessage)
	raw, ok := parent[key]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return nested, nil
	}
	if err := json.Unmarshal(raw, &nested); err != nil {
		return nil, fmt.Errorf("%w: field %q: %w", constants.ErrInvalidJSONResponse, key, err)
	}
	if nested == nil {
		nested = make(map[string]json.RawMessage)
	}
	return nested, nil
}

func setJSONField(parent map[string]json.RawMessage, key string, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("agent: marshal field %q: %w", key, err)
	}
	parent[key] = encoded
	return nil
}

func appendUniqueStrings(existing, required []string) []string {
	out := make([]string, 0, len(existing)+len(required))
	out = append(out, existing...)
	for _, item := range required {
		if !slices.Contains(out, item) {
			out = append(out, item)
		}
	}
	return out
}

func mergeClineJSON(existing []byte, binaryPath, appName string) ([]byte, error) {
	return mergeJSONObject(existing, func(root map[string]json.RawMessage) error {
		servers, err := nestedJSONObject(root, "mcpServers")
		if err != nil {
			return err
		}
		if err := setJSONField(servers, constants.MCPServerNameZTD, clineMCPServer{
			Command:  binaryPath,
			Args:     StdioServerArgs(appName),
			Disabled: false,
		}); err != nil {
			return err
		}
		return setJSONField(root, "mcpServers", servers)
	})
}

func mergeCursorJSON(existing []byte, server mcpServer) ([]byte, error) {
	return mergeJSONObject(existing, func(root map[string]json.RawMessage) error {
		servers, err := nestedJSONObject(root, "mcpServers")
		if err != nil {
			return err
		}
		if err := setJSONField(servers, constants.MCPServerNameZTD, server); err != nil {
			return err
		}
		return setJSONField(root, "mcpServers", servers)
	})
}

func mergeGeminiJSON(existing []byte, server mcpServer) ([]byte, error) {
	return mergeJSONObject(existing, func(root map[string]json.RawMessage) error {
		servers, err := nestedJSONObject(root, "mcpServers")
		if err != nil {
			return err
		}
		if err := setJSONField(servers, constants.MCPServerNameZTD, server); err != nil {
			return err
		}
		if err := setJSONField(root, "mcpServers", servers); err != nil {
			return err
		}
		tools, err := nestedJSONObject(root, "tools")
		if err != nil {
			return err
		}
		if err := setJSONField(tools, "core", []string{}); err != nil {
			return err
		}
		return setJSONField(root, "tools", tools)
	})
}

func mergeVSCodeJSON(existing []byte, binaryPath, appName string) ([]byte, error) {
	return mergeJSONObject(existing, func(root map[string]json.RawMessage) error {
		servers, err := nestedJSONObject(root, "servers")
		if err != nil {
			return err
		}
		if err := setJSONField(servers, constants.MCPServerNameZTD, vsCodeStdioServer{
			Type:    constants.MCPTransportStdio,
			Command: binaryPath,
			Args:    StdioServerArgs(appName),
		}); err != nil {
			return err
		}
		return setJSONField(root, "servers", servers)
	})
}

func mergeOpenClawJSON(existing []byte, server mcpServer) ([]byte, error) {
	return mergeJSONObject(existing, func(root map[string]json.RawMessage) error {
		mcpObj, err := nestedJSONObject(root, "mcp")
		if err != nil {
			return err
		}
		servers, err := nestedJSONObject(mcpObj, "servers")
		if err != nil {
			return err
		}
		if err := setJSONField(servers, constants.MCPServerNameZTD, server); err != nil {
			return err
		}
		if err := setJSONField(mcpObj, "servers", servers); err != nil {
			return err
		}
		if err := setJSONField(root, "mcp", mcpObj); err != nil {
			return err
		}

		toolsObj, err := nestedJSONObject(root, "tools")
		if err != nil {
			return err
		}
		var existingDeny []string
		if rawDeny, ok := toolsObj["deny"]; ok && len(rawDeny) > 0 && string(rawDeny) != "null" {
			if err := json.Unmarshal(rawDeny, &existingDeny); err != nil {
				return fmt.Errorf("%w: field %q: %w", constants.ErrInvalidJSONResponse, "tools.deny", err)
			}
		}
		if err := setJSONField(toolsObj, "deny", appendUniqueStrings(existingDeny, openClawDeniedToolGroups)); err != nil {
			return err
		}
		return setJSONField(root, "tools", toolsObj)
	})
}

func mergeOpenCodeJSON(existing []byte, binaryPath, appName string) ([]byte, error) {
	return mergeJSONObject(existing, func(root map[string]json.RawMessage) error {
		if _, hasSchema := root["$schema"]; !hasSchema {
			if err := setJSONField(root, "$schema", openCodeSchemaURL); err != nil {
				return err
			}
		}
		mcpObj, err := nestedJSONObject(root, "mcp")
		if err != nil {
			return err
		}
		servers, err := nestedJSONObject(mcpObj, "servers")
		if err != nil {
			return err
		}
		cmdArgv := append([]string{binaryPath}, StdioServerArgs(appName)...)
		if err := setJSONField(servers, constants.MCPServerNameZTD, openCodeLocalServer{
			Type:     "local",
			Command:  cmdArgv,
			Disabled: false,
		}); err != nil {
			return err
		}
		if err := setJSONField(mcpObj, "servers", servers); err != nil {
			return err
		}
		if err := setJSONField(root, "mcp", mcpObj); err != nil {
			return err
		}

		permObj, err := nestedJSONObject(root, "permission")
		if err != nil {
			return err
		}
		for _, tool := range openCodeDeniedPermissions {
			if err := setJSONField(permObj, tool, "deny"); err != nil {
				return err
			}
		}
		return setJSONField(root, "permission", permObj)
	})
}

// mergeYAMLObject preserves unknown top-level YAML keys (provider, model,
// profile settings) during read-modify-write cycles for YAML-backed agents
// (Goose, Hermes). Schema-less passthrough is required because user config
// files hold arbitrary provider settings outside the MCP server section.
func mergeYAMLObject(existing []byte, mutate func(raw map[string]any) error) ([]byte, error) {
	var rawConfig map[string]any
	if len(strings.TrimSpace(string(existing))) > 0 {
		if err := yaml.Unmarshal(existing, &rawConfig); err != nil {
			return nil, fmt.Errorf("%w: %w", constants.ErrInvalidJSONResponse, err)
		}
	}
	if rawConfig == nil {
		rawConfig = make(map[string]any)
	}
	if err := mutate(rawConfig); err != nil {
		return nil, err
	}
	out, err := yaml.Marshal(rawConfig)
	if err != nil {
		return nil, fmt.Errorf("agent: marshal yaml config: %w", err)
	}
	return out, nil
}

func mergeGooseYAML(existing []byte, binaryPath, appName string) ([]byte, error) {
	ztdExt := gooseExtension{
		Enabled: true,
		Config: gooseExtConfig{
			Type:        constants.MCPTransportStdio,
			Name:        constants.MCPServerNameZTD,
			Cmd:         binaryPath,
			Args:        StdioServerArgs(appName),
			Description: constants.MCPZTDDescription,
			Timeout:     constants.GooseExtTimeout,
		},
	}
	return mergeYAMLObject(existing, func(raw map[string]any) error {
		extMap, _ := raw["extensions"].(map[string]any)
		if extMap == nil {
			extMap = make(map[string]any)
		}
		extMap[constants.MCPServerNameZTD] = ztdExt
		raw["extensions"] = extMap
		return nil
	})
}

func mergeHermesYAML(existing []byte, binaryPath, appName string) ([]byte, error) {
	ztdServer := hermesMCPServer{
		Command: binaryPath,
		Args:    StdioServerArgs(appName),
	}
	return mergeYAMLObject(existing, func(raw map[string]any) error {
		serversMap, _ := raw["mcp_servers"].(map[string]any)
		if serversMap == nil {
			serversMap = make(map[string]any)
		}
		serversMap[constants.MCPServerNameZTD] = ztdServer
		raw["mcp_servers"] = serversMap

		agentMap, _ := raw["agent"].(map[string]any)
		if agentMap == nil {
			agentMap = make(map[string]any)
		}
		var existingDisabled []string
		if rawList, ok := agentMap["disabled_toolsets"].([]any); ok {
			for _, item := range rawList {
				if s, ok := item.(string); ok && s != "" {
					existingDisabled = append(existingDisabled, s)
				}
			}
		}
		agentMap["disabled_toolsets"] = appendUniqueStrings(existingDisabled, hermesDisabledToolsets)
		raw["agent"] = agentMap
		return nil
	})
}

// formatTOMLMCPServerSection renders a canonical [mcp_servers.<name>] TOML
// table for stdio transport with properly quoted string values.
func formatTOMLMCPServerSection(serverName, binaryPath string, args []string) string {
	quotedArgs := make([]string, len(args))
	for i, arg := range args {
		quotedArgs[i] = strconv.Quote(arg)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "[mcp_servers.%s]\n", serverName)
	fmt.Fprintf(&sb, "command = %s\n", strconv.Quote(binaryPath))
	fmt.Fprintf(&sb, "args = [%s]\n", strings.Join(quotedArgs, ", "))
	sb.WriteString("enabled = true\n")
	return sb.String()
}

// upsertTOMLMCPServer replaces any existing [mcp_servers.<serverName>] table
// (and its [mcp_servers.<serverName>.*] subtables) in existing while keeping
// all other TOML tables, keys, and comments verbatim.
func upsertTOMLMCPServer(existing []byte, serverName, binaryPath string, args []string) []byte {
	section := formatTOMLMCPServerSection(serverName, binaryPath, args)
	if len(strings.TrimSpace(string(existing))) == 0 {
		return []byte(section)
	}

	targetHeader := "mcp_servers." + serverName
	targetPrefix := targetHeader + "."

	lines := strings.Split(strings.ReplaceAll(string(existing), "\r\n", "\n"), "\n")
	kept := make([]string, 0, len(lines))
	skipping := false
	for _, line := range lines {
		if header, ok := parseTOMLTableHeader(line); ok {
			skipping = header == targetHeader || strings.HasPrefix(header, targetPrefix)
		}
		if !skipping {
			kept = append(kept, line)
		}
	}

	trimmed := strings.TrimRight(strings.Join(kept, "\n"), "\n")
	if trimmed == "" {
		return []byte(section)
	}
	return []byte(trimmed + "\n\n" + section)
}

func parseTOMLTableHeader(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "[") {
		return "", false
	}
	if idx := strings.IndexByte(trimmed, '#'); idx >= 0 {
		trimmed = strings.TrimSpace(trimmed[:idx])
	}
	if strings.HasPrefix(trimmed, "[[") && strings.HasSuffix(trimmed, "]]") {
		return strings.TrimSpace(trimmed[2 : len(trimmed)-2]), true
	}
	if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
		return strings.TrimSpace(trimmed[1 : len(trimmed)-1]), true
	}
	return "", false
}

// parseTOMLMCPServer reads the [mcp_servers.<serverName>] table from data and
// returns its command, args, and enabled values for verification.
func parseTOMLMCPServer(data []byte, serverName string) (command string, args []string, found bool, err error) {
	targetHeader := "mcp_servers." + serverName
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	inTarget := false
	for _, line := range lines {
		if header, ok := parseTOMLTableHeader(line); ok {
			inTarget = header == targetHeader
			if inTarget {
				found = true
			}
			continue
		}
		if !inTarget {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		key, val, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		switch key {
		case "command":
			command, err = strconv.Unquote(val)
			if err != nil {
				return "", nil, true, fmt.Errorf("invalid command value: %w", err)
			}
		case "args":
			if err := json.Unmarshal([]byte(val), &args); err != nil {
				return "", nil, true, fmt.Errorf("invalid args array: %w", err)
			}
		}
	}
	return command, args, found, nil
}

// RenderConfig produces a ready-to-use native MCP configuration snippet and
// target path for the integration, using binaryPath and appName.
func (i Integration) RenderConfig(homeDir, binaryPath, appName string) (RenderedConfig, error) {
	if strings.TrimSpace(binaryPath) == "" {
		return RenderedConfig{}, fmt.Errorf("agent %s: binary path: %w", i.ID, constants.ErrMCPConfigBinaryPathEmpty)
	}
	if strings.TrimSpace(appName) == "" {
		appName = string(i.ID)
	}
	server := mcpServer{Command: binaryPath, Args: StdioServerArgs(appName)}
	targetPath := i.TargetConfigPath(homeDir)

	var (
		snippet []byte
		err     error
	)
	switch i.ConfigStrategy {
	case ConfigTempJSON:
		snippet, err = json.MarshalIndent(mcpConfig{
			MCPServers: map[string]mcpServer{constants.MCPServerNameZTD: server},
		}, "", "  ")
		if err == nil {
			snippet = append(snippet, '\n')
		}
	case ConfigClineJSON:
		snippet, err = mergeClineJSON(nil, binaryPath, appName)
	case ConfigCodexTOML:
		snippet = upsertTOMLMCPServer(nil, constants.MCPServerNameZTD, binaryPath, StdioServerArgs(appName))
	case ConfigCursorJSON:
		snippet, err = mergeCursorJSON(nil, server)
	case ConfigDevinJSON:
		snippet, err = json.MarshalIndent(mcpConfig{
			MCPServers: map[string]mcpServer{constants.MCPServerNameZTD: server},
		}, "", "  ")
		if err == nil {
			snippet = append(snippet, '\n')
		}
	case ConfigGeminiSettings:
		snippet, err = mergeGeminiJSON(nil, server)
	case ConfigGooseYAML:
		snippet, err = mergeGooseYAML(nil, binaryPath, appName)
	case ConfigHermesYAML:
		snippet, err = mergeHermesYAML(nil, binaryPath, appName)
	case ConfigOpenClawJSON:
		snippet, err = mergeOpenClawJSON(nil, server)
	case ConfigOpenCodeJSON:
		snippet, err = mergeOpenCodeJSON(nil, binaryPath, appName)
	case ConfigVSCodeJSON:
		snippet, err = mergeVSCodeJSON(nil, binaryPath, appName)
	default:
		return RenderedConfig{}, fmt.Errorf("%w: agent %q has unknown config strategy %q", constants.ErrAgentNotSupported, i.ID, i.ConfigStrategy)
	}
	if err != nil {
		return RenderedConfig{}, fmt.Errorf("agent %s: render config: %w", i.ID, err)
	}
	return RenderedConfig{
		Format:  i.ConfigFormat,
		Path:    targetPath,
		Snippet: string(snippet),
	}, nil
}
