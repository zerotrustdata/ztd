// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/httpclient"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/inference/dispatch"
	"github.com/zerotrustdata/ztd/internal/services/mcp"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func (c *Client) Health(ctx context.Context) (*models.HealthResponse, []byte, error) {
	status, raw, err := c.do(ctx, c.auditorPersona(), http.MethodGet, c.cfg.MTLSBaseURL+constants.APIPaths.Health, nil)
	if err != nil {
		return nil, raw, err
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return nil, raw, fmt.Errorf("%w: gateway health returned status %d", constants.ErrHTTPStatusError, status)
	}
	health := &models.HealthResponse{}
	if err := json.Unmarshal(raw, health); err != nil {
		return nil, raw, fmt.Errorf("%w: decode gateway health: %v", constants.ErrInvalidJSONResponse, err)
	}
	if health.Posture == "" {
		return nil, raw, fmt.Errorf("%w: gateway health omits posture", constants.ErrInvalidJSONResponse)
	}
	return health, raw, nil
}

// DispatchCommand submits one governed operator command and returns the typed
// outcome of the Gateway's answer. It uses the CLI identity when one is configured,
// and the Operator identity otherwise. A transport failure is returned as an error,
// never as an outcome.
func (c *Client) DispatchCommand(ctx context.Context, persona Persona, request models.OperatorCommandRequest) (*GovernedOutcome, error) {
	if err := request.Validate(); err != nil {
		return nil, fmt.Errorf("agent harness: validate dispatch command: %w", err)
	}
	body, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("agent harness: marshal dispatch command: %w", err)
	}
	return c.DispatchCommandBody(ctx, persona, body)
}

// DispatchCommandBody posts body to the governed dispatch ingress unchanged and
// classifies the answer. It performs no validation: conformance cases use it to
// send malformed requests. The request context owns the deadline, so an action
// that outlives the default wait (a model pull) passes a context with its own;
// a context without a deadline waits for the approval TTL plus RequestDeadline.
func (c *Client) DispatchCommandBody(ctx context.Context, p Persona, body []byte) (*GovernedOutcome, error) {
	cliIdentity := c.cliHTTP != nil
	hc := c.http
	if cliIdentity {
		hc = c.cliHTTP
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, mcp.ApprovalRequestTTL+dispatch.RequestDeadline)
		defer cancel()
	}
	httpClient := httpclient.WithTimeout(hc, 0)
	status, raw, err := c.doWithClient(ctx, p, http.MethodPost, c.cfg.MTLSBaseURL+constants.APIPaths.OperatorsCommands, body, httpClient, constants.HeaderValueApplicationJSON, cliIdentity)
	if err != nil {
		return nil, fmt.Errorf("agent harness: submit dispatch command: %w", err)
	}
	return decodeHTTPOutcome(status, raw, &operatorv1.GovernedDispatchResult{}), nil
}

// marshalJSONRPC renders one JSON-RPC 2.0 request for method. A nil params is
// omitted from the envelope, as the production request omits an empty params.
func marshalJSONRPC(method string, params any) ([]byte, error) {
	var raw json.RawMessage
	if params != nil {
		encoded, err := json.Marshal(params)
		if err != nil {
			return nil, fmt.Errorf("agent harness: marshal json-rpc %s params: %w", method, err)
		}
		raw = encoded
	}
	body, err := json.Marshal(mcp.JSONRPCRequest{JSONRPC: "2.0", ID: 1, Method: method, Params: raw})
	if err != nil {
		return nil, fmt.Errorf("agent harness: marshal json-rpc %s: %w", method, err)
	}
	return body, nil
}

// rpc posts a JSON-RPC request to an MCP/A2A route and returns the raw answer.
// Governed RPCs can outlast httpclient.DefaultTimeout during L2 deliberation or
// Operator execution, so the request context owns the deadline like
// DispatchCommandBody.
func (c *Client) rpc(ctx context.Context, p Persona, path, method string, params any) (int, []byte, error) {
	body, err := marshalJSONRPC(method, params)
	if err != nil {
		return 0, nil, err
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, mcp.ApprovalRequestTTL+dispatch.RequestDeadline)
		defer cancel()
	}
	return c.doWithClient(ctx, p, http.MethodPost, c.cfg.MTLSBaseURL+path, body, httpclient.WithTimeout(c.http, 0), constants.HeaderValueApplicationJSON, c.cliHTTP == c.http)
}

// rpcWithCLI is like rpc but uses the CLI-cert TLS client so handleCLIAuth
// stamps the host user's identity onto the suspended transaction.
func (c *Client) rpcWithCLI(ctx context.Context, p Persona, path, method string, params any) (int, []byte, error) {
	if c.cliHTTP == nil {
		return 0, nil, fmt.Errorf("agent harness: %s %s needs the CLI certificate: %w", http.MethodPost, c.cfg.MTLSBaseURL+path, constants.ErrMissingCertificate)
	}
	body, err := marshalJSONRPC(method, params)
	if err != nil {
		return 0, nil, err
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, mcp.ApprovalRequestTTL+dispatch.RequestDeadline)
		defer cancel()
	}
	return c.doWithClient(ctx, p, http.MethodPost, c.cfg.MTLSBaseURL+path, body, httpclient.WithTimeout(c.cliHTTP, 0), constants.HeaderValueApplicationJSON, true)
}

// rpcResponse posts a JSON-RPC request for a caller that reads the envelope
// itself (list and read methods). The answer must be a strict JSON-RPC envelope.
func (c *Client) rpcResponse(ctx context.Context, p Persona, path, method string, params any) (*mcp.JSONRPCResponse, error) {
	_, raw, err := c.rpc(ctx, p, path, method, params)
	if err != nil {
		return nil, err
	}
	resp := &mcp.JSONRPCResponse{}
	if err := decodeStrictJSON(raw, resp); err != nil {
		return nil, fmt.Errorf("agent harness: decode %s response: %w", method, err)
	}
	return resp, nil
}

// ---- MCP --------------------------------------------------------------------

func (c *Client) MCPToolsList(ctx context.Context, p Persona) (*mcp.JSONRPCResponse, error) {
	return c.rpcResponse(ctx, p, "/mcp", "tools/list", struct{}{})
}

// MCPToolsCall invokes a tool. request is the tools/call params: its Arguments
// are the tool's production request type, marshaled by the caller. The Gateway
// wraps this into a governed MCP_CALL envelope, runs the interlock sequence, and
// dispatches to the real Operator.
func (c *Client) MCPToolsCall(ctx context.Context, p Persona, request mcp.CallToolRequest) (*GovernedOutcome, error) {
	status, raw, err := c.rpc(ctx, p, "/mcp", "tools/call", request)
	if err != nil {
		return nil, err
	}
	return decodeRPCOutcome(status, raw, decodeMCPResult), nil
}

// MCPToolsCallWithCLI is like MCPToolsCall but routes through the CLI-cert
// TLS client so the gateway's handleCLIAuth stamps the host user's identity
// onto the suspended transaction. Use this for notary-scenario submits.
func (c *Client) MCPToolsCallWithCLI(ctx context.Context, p Persona, request mcp.CallToolRequest) (*GovernedOutcome, error) {
	status, raw, err := c.rpcWithCLI(ctx, p, "/mcp", "tools/call", request)
	if err != nil {
		return nil, err
	}
	return decodeRPCOutcome(status, raw, decodeMCPResult), nil
}

func (c *Client) MCPResourcesList(ctx context.Context, p Persona) (*mcp.JSONRPCResponse, error) {
	return c.rpcResponse(ctx, p, "/mcp", "resources/list", struct{}{})
}

func (c *Client) MCPResourcesRead(ctx context.Context, p Persona, request mcp.ReadResourceRequest) (*mcp.JSONRPCResponse, error) {
	return c.rpcResponse(ctx, p, "/mcp", "resources/read", request)
}

func (c *Client) MCPPromptsList(ctx context.Context, p Persona) (*mcp.JSONRPCResponse, error) {
	return c.rpcResponse(ctx, p, "/mcp", "prompts/list", struct{}{})
}

// MCPPromptsGet invokes a named prompt. request is the prompts/get params.
func (c *Client) MCPPromptsGet(ctx context.Context, p Persona, request mcp.GetPromptRequest) (*mcp.JSONRPCResponse, error) {
	return c.rpcResponse(ctx, p, "/mcp", "prompts/get", request)
}

// ---- A2A --------------------------------------------------------------------

// A2ACall invokes an A2A skill. request is the a2a/call params; a nil Payload is
// forwarded as JSON null.
func (c *Client) A2ACall(ctx context.Context, p Persona, request mcp.A2ACallRequest) (*GovernedOutcome, error) {
	status, raw, err := c.rpc(ctx, p, constants.APIPaths.A2ACall, "a2a/call", request)
	if err != nil {
		return nil, err
	}
	return decodeRPCOutcome(status, raw, decodeA2AResult), nil
}
