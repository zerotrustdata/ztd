// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package constants

// EnvVarKey is a typed string for environment variable names.
type EnvVarKey string

// EnvVar groups all environment variable name constants consumed by ztdo.
var EnvVar = struct {
	OllamaEndpoint           EnvVarKey
	E2EFleetSessions         EnvVarKey
	TestReexec               EnvVarKey
	TestNemotronDecisionGGUF EnvVarKey
	TestCPUGGUF              EnvVarKey
	TestGGUFProbeModels      EnvVarKey
	ZTDBin                   EnvVarKey
	E2ERuntimeRoot           EnvVarKey
	E2EFleetSize             EnvVarKey
	E2EFleetBin              EnvVarKey
	E2EFleetDir              EnvVarKey
	E2EFleetSoak             EnvVarKey
	E2EFleetConcurrency      EnvVarKey
	E2EFleetRounds           EnvVarKey
	E2EFleetReport           EnvVarKey
	E2EFleetRestartReport    EnvVarKey
	E2EGatewayHTTPSPort      EnvVarKey
	Shell                    EnvVarKey
	Lang                     EnvVarKey
	Term                     EnvVarKey
	TZ                       EnvVarKey
	Home                     EnvVarKey
	User                     EnvVarKey
	SSHAuthSock              EnvVarKey
	XDGRuntimeDir            EnvVarKey
	DBusSessionBusAddress    EnvVarKey
	Display                  EnvVarKey
	WaylandDisplay           EnvVarKey
	Browser                  EnvVarKey
	UserProfile              EnvVarKey
	SystemRoot               EnvVarKey
	Path                     EnvVarKey
	Tmp                      EnvVarKey
	Temp                     EnvVarKey
	TmpDir                   EnvVarKey
	LlamaCache               EnvVarKey
	LDLibraryPath            EnvVarKey
	GOCache                  EnvVarKey
	GOModCache               EnvVarKey
	GOPath                   EnvVarKey
	CloudflareAPIToken       EnvVarKey
	GeminiAPIKey             EnvVarKey
	AnthropicAPIKey          EnvVarKey
	OpenAIAPIKey             EnvVarKey
	BasetenAPIKey            EnvVarKey
	NebiusAPIKey             EnvVarKey
	OpenRouterAPIKey         EnvVarKey
	MistralAPIKey            EnvVarKey
	MuseAPIKey               EnvVarKey
	GrokAPIKey               EnvVarKey
}{
	OllamaEndpoint:           EnvVarKey("ZTD_OLLAMA_ENDPOINT"),
	E2EFleetSessions:         EnvVarKey("ZTD_E2E_FLEET_SESSIONS"),
	TestReexec:               EnvVarKey("ZTD_TEST_REEXEC"),
	TestNemotronDecisionGGUF: EnvVarKey("ZTD_TEST_NEMOTRON_DECISION_GGUF"),
	TestCPUGGUF:              EnvVarKey("ZTD_TEST_CPU_GGUF"),
	TestGGUFProbeModels:      EnvVarKey("ZTD_TEST_GGUF_PROBE_MODELS"),
	ZTDBin:                   EnvVarKey("ZTD_BIN"),
	E2ERuntimeRoot:           EnvVarKey("ZTD_E2E_RUNTIME_ROOT"),
	E2EFleetSize:             EnvVarKey("ZTD_E2E_FLEET_SIZE"),
	E2EFleetBin:              EnvVarKey("ZTD_E2E_FLEET_BIN"),
	E2EFleetDir:              EnvVarKey("ZTD_E2E_FLEET_DIR"),
	E2EFleetSoak:             EnvVarKey("ZTD_E2E_FLEET_SOAK"),
	E2EFleetConcurrency:      EnvVarKey("ZTD_E2E_FLEET_CONCURRENCY"),
	E2EFleetRounds:           EnvVarKey("ZTD_E2E_FLEET_ROUNDS"),
	E2EFleetReport:           EnvVarKey("ZTD_E2E_FLEET_REPORT"),
	E2EFleetRestartReport:    EnvVarKey("ZTD_E2E_FLEET_RESTART_REPORT"),
	E2EGatewayHTTPSPort:      EnvVarKey("ZTD_E2E_GATEWAY_HTTPS_PORT"),
	Shell:                    EnvVarKey("SHELL"),
	Lang:                     EnvVarKey("LANG"),
	Term:                     EnvVarKey("TERM"),
	TZ:                       EnvVarKey("TZ"),
	Home:                     EnvVarKey("HOME"),
	User:                     EnvVarKey("USER"),
	SSHAuthSock:              EnvVarKey("SSH_AUTH_SOCK"),
	XDGRuntimeDir:            EnvVarKey("XDG_RUNTIME_DIR"),
	DBusSessionBusAddress:    EnvVarKey("DBUS_SESSION_BUS_ADDRESS"),
	Display:                  EnvVarKey("DISPLAY"),
	WaylandDisplay:           EnvVarKey("WAYLAND_DISPLAY"),
	Browser:                  EnvVarKey("BROWSER"),
	UserProfile:              EnvVarKey("USERPROFILE"),
	SystemRoot:               EnvVarKey("SYSTEMROOT"),
	Path:                     EnvVarKey("PATH"),
	Tmp:                      EnvVarKey("TMP"),
	Temp:                     EnvVarKey("TEMP"),
	TmpDir:                   EnvVarKey("TMPDIR"),
	LlamaCache:               EnvVarKey("LLAMA_CACHE"),
	LDLibraryPath:            EnvVarKey("LD_LIBRARY_PATH"),
	GOCache:                  EnvVarKey("GOCACHE"),
	GOModCache:               EnvVarKey("GOMODCACHE"),
	GOPath:                   EnvVarKey("GOPATH"),
	CloudflareAPIToken:       EnvVarKey("CLOUDFLARE_API_TOKEN"),
	GeminiAPIKey:             EnvVarKey("GEMINI_API_KEY"),
	AnthropicAPIKey:          EnvVarKey("ANTHROPIC_API_KEY"),
	OpenAIAPIKey:             EnvVarKey("OPENAI_API_KEY"),
	BasetenAPIKey:            EnvVarKey("BASETEN_API_KEY"),
	NebiusAPIKey:             EnvVarKey("NEBIUS_API_KEY"),
	OpenRouterAPIKey:         EnvVarKey("OPENROUTER_API_KEY"),
	MistralAPIKey:            EnvVarKey("MISTRAL_API_KEY"),
	MuseAPIKey:               EnvVarKey("MUSE_API_KEY"),
	GrokAPIKey:               EnvVarKey("GROK_API_KEY"),
}

// SecretEnvVars are the registry keys in category "secret". They are ztd's own
// credentials and are withheld from governed child processes.
var SecretEnvVars = []EnvVarKey{
	EnvVar.CloudflareAPIToken,
	EnvVar.GeminiAPIKey,
	EnvVar.AnthropicAPIKey,
	EnvVar.OpenAIAPIKey,
	EnvVar.BasetenAPIKey,
	EnvVar.NebiusAPIKey,
	EnvVar.OpenRouterAPIKey,
	EnvVar.MistralAPIKey,
	EnvVar.MuseAPIKey,
	EnvVar.GrokAPIKey,
}

// UserEndpointEnvVars are the registry keys in category "user_endpoint".
var UserEndpointEnvVars = []EnvVarKey{
	EnvVar.OllamaEndpoint,
}
