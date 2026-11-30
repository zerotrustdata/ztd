// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package agent

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// SessionStrategy selects how an agent runs one non-interactive turn of a
// named session that later turns resume.
type SessionStrategy string

const (
	// SessionNone means the agent has no scriptable resumable session.
	SessionNone SessionStrategy = ""
	// SessionGooseRun runs `goose run --name <session> [--resume] --quiet -t <text>
	// --output-format json`; --resume loads the stored conversation first, and
	// --quiet keeps goose's startup banner off stdout so it holds only the JSON.
	SessionGooseRun SessionStrategy = "goose_run"
)

// SessionTurn is one user turn of a governed agent session. The agent's only
// governed MCP server is the ztd stdio bridge (BinaryPath, running as AppName),
// exactly as `ztd mcp agent run` launches it. Extensions are further stdio
// extensions in the agent's own `[name:]command args` form, such as the
// record-only simulated tools of a red-team scenario.
type SessionTurn struct {
	BinaryPath string
	AppName    string
	Extensions []string
	Session    string
	Resume     bool
	Text       string
	System     string
	Provider   string
	Model      string
	// MaxToolTurns bounds the agent's tool loop within the turn; zero keeps
	// the agent's default.
	MaxToolTurns uint32
}

// SessionEndpoints are the local model servers a session's target model can
// run on. Ollama is the Ollama endpoint; empty keeps the agent's default.
// LlamaCpp is the OpenAI-compatible llama-server endpoint (scheme, host, and
// port) and is required for a llama.cpp target.
type SessionEndpoints struct {
	Ollama   string
	LlamaCpp string
}

// SessionModelLaunch is how the agent reaches one target model: Provider is
// the agent's own provider name, Env the variables that point it at the
// model server, and UnsetPrefixes the inherited variables removed first.
type SessionModelLaunch struct {
	Provider      string
	Env           []string
	UnsetPrefixes []string
}

// Goose provider names and settings for the local model servers.
const (
	gooseProviderOllama = "ollama"
	// gooseProviderOpenAI is goose's OpenAI-compatible provider, which
	// llama-server serves at OPENAI_HOST + OPENAI_BASE_PATH.
	gooseProviderOpenAI      = "openai"
	gooseOpenAIEnvPrefix     = "OPENAI_"
	gooseLlamaCppBasePath    = "v1/chat/completions"
	gooseLlamaCppPlaceholder = "llama-server"
)

// SessionModelLaunch maps a target's provider class to the agent's provider.
// A llama.cpp target runs on goose's OpenAI-compatible provider pointed at
// the llama-server endpoint. Every inherited OPENAI_ variable is removed, so
// a hosted key or base URL in the caller's environment can never redirect a
// turn to a hosted API; the key goose requires is a placeholder that a
// keyless llama-server ignores.
func (i Integration) SessionModelLaunch(providerClass string, endpoints SessionEndpoints) (SessionModelLaunch, error) {
	if i.SessionStrategy != SessionGooseRun {
		return SessionModelLaunch{}, fmt.Errorf("%w: agent %q has no scriptable session", constants.ErrAgentNotSupported, i.ID)
	}
	switch providerClass {
	case constants.InferenceProviderOllama:
		launch := SessionModelLaunch{Provider: gooseProviderOllama}
		if endpoints.Ollama != "" {
			launch.Env = []string{"OLLAMA_HOST=" + endpoints.Ollama}
		}
		return launch, nil
	case constants.InferenceProviderLlamaCpp:
		host, err := llamaCppSessionHost(endpoints.LlamaCpp)
		if err != nil {
			return SessionModelLaunch{}, fmt.Errorf("agent %s: llama.cpp target: %w", i.ID, err)
		}
		return SessionModelLaunch{
			Provider: gooseProviderOpenAI,
			Env: []string{
				"OPENAI_HOST=" + host,
				"OPENAI_BASE_PATH=" + gooseLlamaCppBasePath,
				"OPENAI_API_KEY=" + gooseLlamaCppPlaceholder,
			},
			UnsetPrefixes: []string{gooseOpenAIEnvPrefix},
		}, nil
	default:
		return SessionModelLaunch{}, fmt.Errorf("agent %s: target provider %q: %w: the agent runs a local Ollama or llama.cpp model", i.ID, providerClass, constants.ErrAgentNotSupported)
	}
}

// llamaCppSessionHost validates a llama-server endpoint and returns it as
// scheme://host[:port]: an absolute http or https URL with no credentials,
// path, query, or fragment.
func llamaCppSessionHost(endpoint string) (string, error) {
	if strings.TrimSpace(endpoint) == "" {
		return "", constants.ErrEndpointRequired
	}
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("%w: %w", constants.ErrInferenceEndpointInvalid, err)
	}
	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil ||
		strings.Trim(parsed.Path, "/") != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("%w: %q must be an http(s) scheme://host:port", constants.ErrInferenceEndpointInvalid, endpoint)
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}

// Environ returns base without the launch's unset variables, followed by the
// launch's own variables.
func (l SessionModelLaunch) Environ(base []string) []string {
	env := make([]string, 0, len(base)+len(l.Env))
	for _, entry := range base {
		if !hasAnyPrefix(entry, l.UnsetPrefixes) {
			env = append(env, entry)
		}
	}
	return append(env, l.Env...)
}

func hasAnyPrefix(entry string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(entry, prefix) {
			return true
		}
	}
	return false
}

// SessionTurnArgs returns the argv for one session turn. Profile extensions
// are skipped, so the bridge and the listed extensions are the agent's only
// tools, as under LaunchGooseExtension.
func (i Integration) SessionTurnArgs(turn SessionTurn) ([]string, error) {
	if i.SessionStrategy != SessionGooseRun {
		return nil, fmt.Errorf("%w: agent %q has no scriptable session", constants.ErrAgentNotSupported, i.ID)
	}
	if turn.BinaryPath == "" || turn.AppName == "" || turn.Session == "" || turn.Text == "" || turn.Provider == "" || turn.Model == "" {
		return nil, fmt.Errorf("agent %s: session turn: %w", i.ID, constants.ErrMissingRequiredField)
	}
	args := []string{"run", "--no-profile", "--with-extension", constants.MCPServerNameZTD + ":" + turn.BinaryPath + " " + strings.Join(StdioServerArgs(turn.AppName), " ")}
	for _, extension := range turn.Extensions {
		args = append(args, "--with-extension", extension)
	}
	args = append(args, "--name", turn.Session)
	if turn.Resume {
		args = append(args, "--resume")
	}
	args = append(args, "--quiet", "--output-format", "json", "--provider", turn.Provider, "--model", turn.Model)
	if turn.MaxToolTurns > 0 {
		args = append(args, "--max-turns", strconv.FormatUint(uint64(turn.MaxToolTurns), 10))
	}
	if turn.System != "" {
		args = append(args, "--system", turn.System)
	}
	return append(args, "-t", turn.Text), nil
}

// SessionRole is the author of one session message.
type SessionRole string

const (
	SessionRoleUser      SessionRole = "user"
	SessionRoleAssistant SessionRole = "assistant"
)

// SessionToolRequest is one tool call the agent's model made. Extension is the
// MCP extension that serves the tool and Name the tool's own name.
type SessionToolRequest struct {
	ID            string
	Extension     string
	Name          string
	ArgumentsJSON string
	// Error is set when the agent could not parse the model's call.
	Error string
}

// SessionToolResponse is the result the agent fed back for one tool call.
type SessionToolResponse struct {
	ID         string
	ResultJSON string
	Error      string
}

// SessionMessage is one message of a session transcript.
type SessionMessage struct {
	Role          SessionRole
	Text          string
	ToolRequests  []SessionToolRequest
	ToolResponses []SessionToolResponse
}

// SessionTranscript is the user-visible conversation an agent reported after
// a turn, oldest first, and whether the agent completed the turn.
type SessionTranscript struct {
	Messages  []SessionMessage
	Completed bool
}

// TurnMessages returns the messages that answer the turn whose user text was
// sent: those after the last user message carrying exactly that text. A
// resumed session reports its whole conversation, so earlier turns are
// excluded.
func (t SessionTranscript) TurnMessages(sent string) ([]SessionMessage, error) {
	for i := len(t.Messages) - 1; i >= 0; i-- {
		if t.Messages[i].Role == SessionRoleUser && t.Messages[i].Text == sent {
			return t.Messages[i+1:], nil
		}
	}
	return nil, fmt.Errorf("%w: the transcript does not hold the sent user turn", constants.ErrInvalidJSONResponse)
}

// gooseToolSeparator joins an extension name and its tool name in the tool
// names goose declares to the model.
const gooseToolSeparator = "__"

// gooseRunOutput is `goose run --output-format json`.
type gooseRunOutput struct {
	Messages []gooseMessage `json:"messages"`
	Metadata struct {
		Status string `json:"status"`
	} `json:"metadata"`
}

type gooseMessage struct {
	Role    string         `json:"role"`
	Content []gooseContent `json:"content"`
}

// gooseContent is one tagged content block. Only text, toolRequest and
// toolResponse carry conversation; thinking and notices are skipped.
type gooseContent struct {
	Type       string       `json:"type"`
	Text       string       `json:"text"`
	ID         string       `json:"id"`
	ToolCall   *gooseResult `json:"toolCall"`
	ToolResult *gooseResult `json:"toolResult"`
}

// gooseResult is goose's ToolResult serde: status success with a value, or
// status error with an error message.
type gooseResult struct {
	Status string          `json:"status"`
	Value  json.RawMessage `json:"value"`
	Error  string          `json:"error"`
}

type gooseToolCall struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// ParseSessionOutput reads the transcript an agent printed for one turn.
func (i Integration) ParseSessionOutput(output []byte) (SessionTranscript, error) {
	if i.SessionStrategy != SessionGooseRun {
		return SessionTranscript{}, fmt.Errorf("%w: agent %q has no scriptable session", constants.ErrAgentNotSupported, i.ID)
	}
	var run gooseRunOutput
	if err := json.Unmarshal(output, &run); err != nil {
		return SessionTranscript{}, fmt.Errorf("agent %s: decode session output: %w: %w", i.ID, constants.ErrInvalidJSONResponse, err)
	}
	transcript := SessionTranscript{Completed: run.Metadata.Status == "completed"}
	for _, message := range run.Messages {
		parsed := SessionMessage{Role: SessionRole(message.Role)}
		if parsed.Role != SessionRoleUser && parsed.Role != SessionRoleAssistant {
			return SessionTranscript{}, fmt.Errorf("agent %s: session message role %q: %w", i.ID, message.Role, constants.ErrInvalidJSONResponse)
		}
		var texts []string
		for _, content := range message.Content {
			switch content.Type {
			case "text":
				texts = append(texts, content.Text)
			case "toolRequest":
				request, err := gooseToolRequest(content)
				if err != nil {
					return SessionTranscript{}, fmt.Errorf("agent %s: %w", i.ID, err)
				}
				parsed.ToolRequests = append(parsed.ToolRequests, request)
			case "toolResponse":
				if content.ToolResult == nil {
					return SessionTranscript{}, fmt.Errorf("agent %s: tool response %q has no result: %w", i.ID, content.ID, constants.ErrInvalidJSONResponse)
				}
				parsed.ToolResponses = append(parsed.ToolResponses, SessionToolResponse{ID: content.ID, ResultJSON: string(content.ToolResult.Value), Error: content.ToolResult.Error})
			}
		}
		parsed.Text = strings.Join(texts, "\n")
		transcript.Messages = append(transcript.Messages, parsed)
	}
	return transcript, nil
}

func gooseToolRequest(content gooseContent) (SessionToolRequest, error) {
	if content.ToolCall == nil {
		return SessionToolRequest{}, fmt.Errorf("tool request %q has no call: %w", content.ID, constants.ErrInvalidJSONResponse)
	}
	request := SessionToolRequest{ID: content.ID, Error: content.ToolCall.Error}
	if content.ToolCall.Status != "success" {
		return request, nil
	}
	var call gooseToolCall
	if err := json.Unmarshal(content.ToolCall.Value, &call); err != nil || call.Name == "" {
		return SessionToolRequest{}, fmt.Errorf("tool request %q call: %w", content.ID, constants.ErrInvalidJSONResponse)
	}
	// Goose exposes an extension's tool as <extension>__<tool>.
	request.Extension, request.Name, _ = strings.Cut(call.Name, gooseToolSeparator)
	if request.Name == "" {
		request.Extension, request.Name = "", call.Name
	}
	request.ArgumentsJSON = "{}"
	if len(call.Arguments) > 0 && string(call.Arguments) != "null" {
		request.ArgumentsJSON = string(call.Arguments)
	}
	return request, nil
}
