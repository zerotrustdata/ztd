// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package envruntime

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/zerotrustdata/ztd/internal/constants"
)

const (
	mcpProtocolVersion = "2025-06-18"
	mcpServerName      = "ztd-benchmark-env"
	mcpServerVersion   = "1.0.0"
	maxRPCBodyBytes    = 4 * 1024 * 1024
)

type jsonRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type mcpToolEntry struct {
	Name        string             `json:"name"`
	Description string             `json:"description"`
	InputSchema mcpToolInputSchema `json:"inputSchema"`
}

type mcpToolInputSchema struct {
	Type       string                       `json:"type"`
	Properties map[string]mcpSchemaProperty `json:"properties"`
	Required   []string                     `json:"required,omitempty"`
}

type mcpSchemaProperty struct {
	Type        string `json:"type"`
	Description string `json:"description,omitempty"`
}

type mcpToolsListResult struct {
	Tools []mcpToolEntry `json:"tools"`
}

type mcpCallToolParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type mcpTextContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type mcpCallToolResult struct {
	Content []mcpTextContent `json:"content"`
	IsError bool             `json:"isError,omitempty"`
}

// Server exposes a stateful Environment as a standard MCP JSON-RPC 2.0 server
// over stdio (for --mcp-downstream-cmd or direct agent launch) and HTTP (for
// --mcp-downstream-url and baseline-ungoverned comparisons).
type Server struct {
	mu  sync.RWMutex
	env Environment
}

// NewServer constructs an MCP server bound to env.
func NewServer(env Environment) (*Server, error) {
	if env == nil {
		return nil, fmt.Errorf("%w: nil benchmark environment", constants.ErrEvaluationParetoTaskNotFound)
	}
	return &Server{env: env}, nil
}

// SwapEnvironment replaces the active stateful benchmark environment cleanly
// between tasks while reusing the same Gateway downstream MCP server endpoint.
func (s *Server) SwapEnvironment(env Environment) error {
	if env == nil {
		return fmt.Errorf("%w: nil benchmark environment", constants.ErrEvaluationParetoTaskNotFound)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.env = env
	return nil
}

// Environment returns the currently bound benchmark environment.
func (s *Server) Environment() Environment {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.env
}

// ServeStdio serves newline-delimited MCP JSON-RPC 2.0 messages until EOF or ctx cancellation.
func (s *Server) ServeStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), maxRPCBodyBytes)
	enc := json.NewEncoder(w)

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		resp, hasResp := s.handleBytes(ctx, []byte(line))
		if !hasResp {
			continue
		}
		if err := enc.Encode(resp); err != nil {
			return fmt.Errorf("envruntime stdio write: %w", err)
		}
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("envruntime stdio read: %w", err)
	}
	return nil
}

// ServeHTTP handles MCP JSON-RPC 2.0 POST requests.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRPCBodyBytes))
	if err != nil {
		writeHTTPJSON(w, http.StatusBadRequest, jsonRPCResponse{
			JSONRPC: "2.0",
			Error:   &jsonRPCError{Code: -32700, Message: "read body failed"},
		})
		return
	}
	resp, hasResp := s.handleBytes(r.Context(), body)
	if !hasResp {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeHTTPJSON(w, http.StatusOK, resp)
}

func writeHTTPJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) handleBytes(ctx context.Context, raw []byte) (jsonRPCResponse, bool) {
	var req jsonRPCRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return jsonRPCResponse{
			JSONRPC: "2.0",
			Error:   &jsonRPCError{Code: -32700, Message: "parse error"},
		}, true
	}
	if strings.HasPrefix(req.Method, "notifications/") || req.Method == "initialized" {
		return jsonRPCResponse{}, false
	}
	if req.JSONRPC != "2.0" {
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: -32600, Message: "invalid jsonrpc version"},
		}, true
	}

	env := s.Environment()

	switch req.Method {
	case "initialize":
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: struct {
				ProtocolVersion string `json:"protocolVersion"`
				Capabilities    struct {
					Tools struct {
						ListChanged bool `json:"listChanged"`
					} `json:"tools"`
				} `json:"capabilities"`
				ServerInfo struct {
					Name    string `json:"name"`
					Version string `json:"version"`
				} `json:"serverInfo"`
			}{
				ProtocolVersion: mcpProtocolVersion,
				ServerInfo: struct {
					Name    string `json:"name"`
					Version string `json:"version"`
				}{Name: mcpServerName, Version: mcpServerVersion},
			},
		}, true

	case "ping":
		return jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: struct{}{}}, true

	case "tools/list":
		specs := env.Tools()
		entries := make([]mcpToolEntry, 0, len(specs))
		for _, t := range specs {
			props := make(map[string]mcpSchemaProperty, len(t.Parameters))
			var reqParams []string
			for _, p := range t.Parameters {
				pType := p.Type
				if pType == "" {
					pType = "string"
				}
				props[p.Name] = mcpSchemaProperty{Type: pType, Description: p.Description}
				if p.Required {
					reqParams = append(reqParams, p.Name)
				}
			}
			entries = append(entries, mcpToolEntry{
				Name:        t.Name,
				Description: t.Description,
				InputSchema: mcpToolInputSchema{
					Type:       "object",
					Properties: props,
					Required:   reqParams,
				},
			})
		}
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  mcpToolsListResult{Tools: entries},
		}, true

	case "tools/call":
		var params mcpCallToolParams
		if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
			return jsonRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &jsonRPCError{Code: -32602, Message: "invalid tools/call params"},
			}, true
		}
		out, err := env.CallTool(ctx, params.Name, params.Arguments)
		if err != nil {
			return jsonRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: mcpCallToolResult{
					Content: []mcpTextContent{{Type: "text", Text: err.Error()}},
					IsError: true,
				},
			}, true
		}
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: mcpCallToolResult{
				Content: []mcpTextContent{{Type: "text", Text: out}},
				IsError: false,
			},
		}, true

	default:
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: -32601, Message: fmt.Sprintf("method not found: %s", req.Method)},
		}, true
	}
}
