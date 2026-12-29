// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/mcptransport"
	"github.com/zerotrustdata/ztd/internal/services/mcp"
)

// Cmd returns the parent command for MCP stdio and agent integration operations.
func Cmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "MCP protocol operations (stdio transport with full governance)",
		Long:  `Run ztd as an MCP server using stdio transport for local agent integration. All MCP calls are proxied through the gateway with full L1-L5 governance enforcement.`,
	}

	cmd.AddCommand(
		mcpStdioCmd(),
		agentCmd(),
	)

	return cmd
}

// JSONRPCRequest represents a JSON-RPC 2.0 request.
type JSONRPCRequest = mcptransport.JSONRPCRequest

// JSONRPCResponse represents a JSON-RPC 2.0 response.
type JSONRPCResponse = mcptransport.JSONRPCResponse

// RPCError represents a JSON-RPC error object.
type RPCError = mcptransport.JSONRPCError

// ToolsListResult is the result payload for tools/list.
type ToolsListResult struct {
	Tools []Tool `json:"tools"`
}

// Tool represents a single MCP tool descriptor.
type Tool struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	InputSchema *mcp.InputSchema `json:"inputSchema"`
}
