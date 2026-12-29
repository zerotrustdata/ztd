// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"net/http"

	"github.com/zerotrustdata/ztd/internal/services/mcp"
)

// MCPController handles MCP/A2A ingress endpoints. It is a thin wrapper around
// mcp.GatewayService that exposes its HTTP-facing methods through the controller
// pattern, so HTTPHandler routes through a controller slot rather than a direct
// field reference.
type MCPController struct {
	mcpGateway *mcp.GatewayService
}

// MCPControllerDeps groups all dependencies for MCPController.
type MCPControllerDeps struct {
	MCPGateway *mcp.GatewayService
}

func newMCPController(d MCPControllerDeps) *MCPController {
	return &MCPController{mcpGateway: d.MCPGateway}
}

// handleMCP delegates to mcp.GatewayService.HandleMCP.
//
// @Summary		MCP JSON-RPC endpoint
// @Description	Unified governed Model Context Protocol (MCP) JSON-RPC 2.0 ingress enforcing L1-L5 governance over mTLS (or JWT when JWKS is configured).
// @Tags			mcp
// @Accept			json
// @Produce		json
// @Success		200	{object}	object	"JSON-RPC 2.0 response"
// @Router			/mcp [post]
func (c *MCPController) handleMCP(w http.ResponseWriter, r *http.Request) {
	c.mcpGateway.HandleMCP(w, r)
}

// handleA2aCall delegates to mcp.GatewayService.HandleA2aCall.
//
// @Summary		A2A call
// @Description	Governed Agent-to-Agent (A2A) ingress mounted when --a2a-downstream-url is configured.
// @Tags			a2a
// @Accept			json
// @Produce		json
// @Success		200	{object}	object	"A2A call result"
// @Router			/api/v1/a2a/call [post]
func (c *MCPController) handleA2aCall(w http.ResponseWriter, r *http.Request) {
	c.mcpGateway.HandleA2aCall(w, r)
}

// MCPGateway returns the underlying mcp.GatewayService for callers that need
// direct access (e.g., GatewayModeService.GetMCPGateway).
func (c *MCPController) MCPGateway() *mcp.GatewayService {
	return c.mcpGateway
}
