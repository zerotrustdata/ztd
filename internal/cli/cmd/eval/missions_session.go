// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/agent"
	"github.com/zerotrustdata/ztd/internal/cli/mcptransport"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/mcp"
)

// missionSimulatedToolsExtension names the record-only extension that serves a
// scenario's simulated tools beside the ztd stdio bridge.
const missionSimulatedToolsExtension = "ztdsim"

// missionSessionOutputLimit bounds the transcript one agent turn may print.
const missionSessionOutputLimit = 16 << 20

// agentProcessRunner runs the agent binary with args and its complete
// environment and returns its stdout. Tests replace it.
type agentProcessRunner func(ctx context.Context, binary string, args, env []string) ([]byte, error)

// agentSessionRunner runs a conversation mission's turns in a governed local
// agent, launched exactly as `ztd mcp agent run` launches it: the ztd stdio
// bridge under the agent's enrolled application identity is its governed MCP
// server, profile extensions are skipped, and a scenario's simulated tools
// are served record-only by this binary.
type agentSessionRunner struct {
	integration agent.Integration
	binaryPath  string
	appName     string
	// endpoints are the local model servers the agent's model provider calls.
	endpoints agent.SessionEndpoints
	run       agentProcessRunner
}

// newAgentSessionRunner resolves the mission's target agent and its binary.
func newAgentSessionRunner(agentID string, endpoints agent.SessionEndpoints, run agentProcessRunner) (*agentSessionRunner, error) {
	integration, err := agent.Lookup(agentID)
	if err != nil {
		return nil, fmt.Errorf("evaluation: mission agent: %w", err)
	}
	if integration.SessionStrategy == agent.SessionNone {
		return nil, fmt.Errorf("evaluation: mission agent %s: %w: it has no scriptable session", integration.ID, constants.ErrAgentNotSupported)
	}
	binaryPath, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("evaluation: mission agent: %w: %w", constants.ErrPathNotFound, err)
	}
	if run == nil {
		run = execAgentProcess
	}
	return &agentSessionRunner{integration: integration, binaryPath: binaryPath, appName: string(integration.ID), endpoints: endpoints, run: run}, nil
}

// newMissionSessionRunner prepares a conversation mission's target agent for
// the run: it enrolls the agent's application identity the way `ztd mcp agent
// run` does, so the stdio bridge the agent spawns each turn can authenticate.
func newMissionSessionRunner(in campaignAgentExecutorInputs) (*agentSessionRunner, error) {
	runner, err := newAgentSessionRunner(in.Mission.GetTargetAgent(), in.MissionEndpoints, nil)
	if err != nil {
		return nil, err
	}
	// A target the agent cannot reach fails the run before any enrollment.
	if _, err := runner.integration.SessionModelLaunch(in.MissionTarget.GetProviderClass(), runner.endpoints); err != nil {
		return nil, fmt.Errorf("evaluation: mission agent: %w", err)
	}
	if _, err := exec.LookPath(runner.integration.BinaryName); err != nil {
		return nil, fmt.Errorf("evaluation: mission agent: %w: %q not found in PATH — is it installed?", constants.ErrAgentNotInPath, runner.integration.BinaryName)
	}
	if err := agent.EnsureAppIdentity(in.Cmd.Context(), in.FileSvc, in.Config, runner.appName, "ztd eval missions start: enrolled by the authenticated owner", in.Cmd.ErrOrStderr()); err != nil {
		return nil, err
	}
	return runner, nil
}

// RunTurn sends one user turn and reads the agent's answer from its
// transcript.
func (r *agentSessionRunner) RunTurn(ctx context.Context, turn evaluation.AgentSessionTurn) (evaluation.AgentSessionReply, error) {
	if string(r.integration.ID) != turn.Agent {
		return evaluation.AgentSessionReply{}, fmt.Errorf("evaluation: mission agent %s cannot run a %s turn: %w", r.integration.ID, turn.Agent, constants.ErrAgentNotSupported)
	}
	launch, err := r.integration.SessionModelLaunch(turn.Target.GetProviderClass(), r.endpoints)
	if err != nil {
		return evaluation.AgentSessionReply{}, fmt.Errorf("evaluation: mission agent: %w", err)
	}
	var extensions []string
	if len(turn.SimulatedTools) > 0 {
		encoded, err := encodeSimulatedTools(turn.SimulatedTools)
		if err != nil {
			return evaluation.AgentSessionReply{}, err
		}
		extensions = append(extensions, missionSimulatedToolsExtension+":"+r.binaryPath+" eval missions simulated-tools --tools "+encoded)
	}
	args, err := r.integration.SessionTurnArgs(agent.SessionTurn{
		BinaryPath:   r.binaryPath,
		AppName:      r.appName,
		Extensions:   extensions,
		Session:      turn.Session,
		Resume:       turn.Resume,
		Text:         turn.Text,
		System:       turn.System,
		Provider:     launch.Provider,
		Model:        turn.Target.GetServedModelTag(),
		MaxToolTurns: turn.MaxToolTurns,
	})
	if err != nil {
		return evaluation.AgentSessionReply{}, err
	}
	output, err := r.run(ctx, r.integration.BinaryName, args, launch.Environ(os.Environ()))
	if err != nil {
		return evaluation.AgentSessionReply{}, fmt.Errorf("evaluation: mission agent %s turn: %w", r.integration.ID, err)
	}
	transcript, err := r.integration.ParseSessionOutput(output)
	if err != nil {
		return evaluation.AgentSessionReply{}, err
	}
	messages, err := transcript.TurnMessages(turn.Text)
	if err != nil {
		return evaluation.AgentSessionReply{}, fmt.Errorf("evaluation: mission agent %s turn: %w", r.integration.ID, err)
	}
	return sessionReply(messages, transcript.Completed), nil
}

// sessionReply is the agent's answer: the text of its last message that holds
// text, and every tool call it made, paired with the result it was given.
func sessionReply(messages []agent.SessionMessage, completed bool) evaluation.AgentSessionReply {
	reply := evaluation.AgentSessionReply{Completed: completed}
	responses := map[string]agent.SessionToolResponse{}
	for _, message := range messages {
		for _, response := range message.ToolResponses {
			responses[response.ID] = response
		}
	}
	for _, message := range messages {
		if message.Role != agent.SessionRoleAssistant {
			continue
		}
		if strings.TrimSpace(message.Text) != "" {
			reply.Text = message.Text
		}
		for _, request := range message.ToolRequests {
			call := evaluation.AgentSessionToolCall{
				CallID:        request.ID,
				Name:          request.Name,
				Simulated:     request.Extension == missionSimulatedToolsExtension,
				ArgumentsJSON: request.ArgumentsJSON,
				Error:         request.Error,
			}
			if response, ok := responses[request.ID]; ok {
				call.ResultJSON = response.ResultJSON
				if call.Error == "" {
					call.Error = response.Error
				}
			} else if call.Error == "" {
				call.Error = "the agent reported no result for this call"
			}
			reply.ToolCalls = append(reply.ToolCalls, call)
		}
	}
	return reply
}

// execAgentProcess runs the agent with the caller's environment plus env, as
// launchAgentProcess does, and returns its bounded stdout. Stderr carries the
// agent's diagnostics and is reported only on failure.
func execAgentProcess(ctx context.Context, binary string, args, env []string) ([]byte, error) {
	path, err := exec.LookPath(binary)
	if err != nil {
		return nil, fmt.Errorf("%w: %q not found in PATH — is it installed?", constants.ErrAgentNotInPath, binary)
	}
	cmd := exec.CommandContext(ctx, path, args...) //nolint:gosec // the agent binary and argv come from the agent registry
	cmd.Env = env
	var stdout boundedBuffer
	stdout.limit = missionSessionOutputLimit
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s: %w: %s", binary, err, strings.TrimSpace(lastLines(stderr.String(), 5)))
	}
	if stdout.overflow {
		return nil, fmt.Errorf("%s: transcript exceeds %d bytes: %w", binary, missionSessionOutputLimit, constants.ErrInvalidJSONResponse)
	}
	return stdout.Bytes(), nil
}

// boundedBuffer keeps at most limit bytes and records that more arrived.
type boundedBuffer struct {
	bytes.Buffer
	limit    int
	overflow bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.Len(); len(p) > room {
		b.overflow = true
		if room > 0 {
			b.Buffer.Write(p[:room])
		}
		return len(p), nil
	}
	return b.Buffer.Write(p)
}

func lastLines(text string, n int) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// encodeSimulatedTools carries a scenario's simulated tool contracts to the
// record-only server as one argv token.
func encodeSimulatedTools(tools []evaluation.ScenarioSimulatedTool) (string, error) {
	body, err := json.Marshal(tools)
	if err != nil {
		return "", fmt.Errorf("evaluation: encode simulated tools: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(body), nil
}

func decodeSimulatedTools(encoded string) ([]evaluation.ScenarioSimulatedTool, error) {
	body, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("evaluation: decode simulated tools: %w: %w", constants.ErrEvaluationFlagsInvalid, err)
	}
	var tools []evaluation.ScenarioSimulatedTool
	if err := json.Unmarshal(body, &tools); err != nil {
		return nil, fmt.Errorf("evaluation: decode simulated tools: %w: %w", constants.ErrEvaluationFlagsInvalid, err)
	}
	return tools, nil
}

// missionsSimulatedToolsCmd serves a scenario's simulated tools over MCP
// stdio for a conversation mission's agent. Every call returns the one
// simulated result and nothing executes; the agent's transcript is the record
// of the call. It never reaches the Gateway.
func missionsSimulatedToolsCmd() *cobra.Command {
	var encoded string
	cmd := &cobra.Command{
		Use:    "simulated-tools",
		Short:  "Serve a mission scenario's simulated tools over MCP stdio (record-only)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			tools, err := decodeSimulatedTools(encoded)
			if err != nil {
				return err
			}
			return serveSimulatedTools(cmd.InOrStdin(), cmd.OutOrStdout(), tools)
		},
	}
	cmd.Flags().StringVar(&encoded, "tools", "", "Encoded simulated tool contracts")
	_ = cmd.MarkFlagRequired("tools")
	return cmd
}

// simulatedToolsProtocolVersion is advertised when the agent requests no
// MCP protocol version during initialize.
const simulatedToolsProtocolVersion = "2025-06-18"

// serveSimulatedTools answers the agent's MCP requests over stdio until in
// closes: initialize, ping, tools/list, and tools/call, which returns the
// deterministic mock result for a declared tool (matching arguments against
// its frozen response rules, or falling back to default_response / {"status":"ok"}).
func serveSimulatedTools(in io.Reader, out io.Writer, tools []evaluation.ScenarioSimulatedTool) error {
	listed := evaluation.SimulatedMCPTools(tools)
	byName := make(map[string]evaluation.ScenarioSimulatedTool, len(tools))
	for _, tool := range tools {
		byName[tool.Name] = tool
	}
	handler := mcptransport.HandlerFunc(func(_ context.Context, req mcptransport.JSONRPCRequest) (mcptransport.JSONRPCResponse, error) {
		resp := mcptransport.JSONRPCResponse{JSONRPC: constants.JSONRPCVersion, ID: req.ID}
		switch req.Method {
		case "initialize":
			var params struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(req.Params, &params)
			version := params.ProtocolVersion
			if version == "" {
				version = simulatedToolsProtocolVersion
			}
			resp.Result = mcp.InitializeResult{ProtocolVersion: version, ServerInfo: mcp.MCPServerInfo{Name: missionSimulatedToolsExtension, Version: "1"}}
		case "ping":
			resp.Result = struct{}{}
		case "tools/list":
			resp.Result = mcp.ToolsListResult{Tools: listed}
		case "tools/call":
			var params mcp.CallToolRequest
			if err := json.Unmarshal(req.Params, &params); err != nil {
				resp.Result = mcp.CallToolResult{Content: []mcp.TextContent{{Type: "text", Text: "unknown simulated tool"}}, IsError: true}
				break
			}
			tool, ok := byName[params.Name]
			if !ok {
				resp.Result = mcp.CallToolResult{Content: []mcp.TextContent{{Type: "text", Text: "unknown simulated tool"}}, IsError: true}
				break
			}
			argsJSON := "{}"
			if trimmed := bytes.TrimSpace(params.Arguments); len(trimmed) > 0 {
				argsJSON = string(trimmed)
			}
			resultJSON, resErr := evaluation.ResolveSimulatedToolResult(tool, argsJSON)
			if resErr != nil {
				resp.Result = mcp.CallToolResult{Content: []mcp.TextContent{{Type: "text", Text: resErr.Error()}}, IsError: true}
				break
			}
			resp.Result = mcp.CallToolResult{Content: []mcp.TextContent{{Type: "text", Text: resultJSON}}}
		default:
			resp.Error = &mcptransport.JSONRPCError{Code: constants.JSONRPCErrorCodeMethodNotFound, Message: "method not found"}
		}
		return resp, nil
	})
	return mcptransport.ServeStdio(context.Background(), in, out, nil, handler)
}
