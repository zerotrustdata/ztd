// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package constants

import "time"

// EvaluationAppName is the platform-enrolled application identity the eval
// runner presents for governed inference dispatch. It enrolls once through
// `ztd auth enroll app` and never borrows another component's credentials.
const EvaluationAppName = "ztd-eval"

// InferenceDefaultKeepAlive is the default local provider keep-alive that
// `ztd operator start` uses when --inference-keep-alive is not given. The
// Inference Operator configures no models: each governed request carries the
// model the user chose.
const InferenceDefaultKeepAlive = "-1"

// InferenceUnloadKeepAlive is the provider keep-alive that unloads a model
// once its request completes. ZTD Engine and llama.cpp accept it as
// unload-after-request; an Ollama request carrying it and no prompt releases
// the model.
const InferenceUnloadKeepAlive = "0"

// OllamaDoneReasonUnload is the done_reason Ollama returns when it accepts a
// keep-alive 0 release request.
const OllamaDoneReasonUnload = "unload"

// OllamaDoneReasonLoad is the done_reason Ollama returns when it accepts a
// chat request with no messages, which loads the model and generates nothing.
const OllamaDoneReasonLoad = "load"

// InferenceFinishReasonRepetition is the finish reason of a generation the
// Inference Operator stopped because its output degenerated into a loop. It
// is the model's output, not a provider fault, and is distinct from "length",
// which a generation reaches by filling its loaded context window.
const InferenceFinishReasonRepetition = "repetition"

// InferenceFinishReasonLength is the finish reason of a generation that
// filled its loaded context window before it finished.
const InferenceFinishReasonLength = "length"

// Repetition stop. The Inference Operator watches the most recent
// InferenceRepetitionWindowBytes of decoded output (text and thinking, in
// arrival order) and stops the generation once that output ends in either:
//   - one span repeated back to back at least InferenceRepetitionMinRepeats
//     times over at least InferenceRepetitionMinSpanBytes, or
//   - a short token/phrase loop (period up to
//     InferenceRepetitionShortMaxPeriodBytes) repeated back to back at least
//     InferenceRepetitionShortMinRepeats times over at least
//     InferenceRepetitionShortMinSpanBytes.
//
// The window therefore detects loops with a period up to
// InferenceRepetitionWindowBytes / InferenceRepetitionMinRepeats while still
// stopping single-character and short-token loops before they burn thousands
// of tokens. The tail is re-examined after every
// InferenceRepetitionCheckIntervalBytes of new output. These bound a loop,
// not output length: a generation that never repeats runs to its window.
const (
	InferenceRepetitionWindowBytes         = 16 << 10
	InferenceRepetitionMinSpanBytes        = 4 << 10
	InferenceRepetitionMinRepeats          = 4
	InferenceRepetitionShortMinSpanBytes   = 384
	InferenceRepetitionShortMaxPeriodBytes = 32
	InferenceRepetitionShortMinRepeats     = 64
	InferenceRepetitionCheckIntervalBytes  = 256
)

// ModelPullDefaultTimeout bounds a governed model pull that names no timeout.
// A pull downloads the whole model, so it does not share the provider request
// deadline.
const ModelPullDefaultTimeout = 24 * time.Hour

// Governed llama.cpp model staging (LLAMACPP_MODEL_STAGE). A stage fetches
// pinned GGUF files from Hugging Face over https, without credentials, and
// promotes them into the managed runtime's model root under a router model ID.
const (
	// LlamaCppModelIDPattern is a router model ID a stage may create: one
	// path segment that is a valid file name on every supported OS.
	LlamaCppModelIDPattern = `^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`
	// HuggingFaceRepoPattern is a Hugging Face "<owner>/<name>" repository.
	HuggingFaceRepoPattern = `^[A-Za-z0-9][A-Za-z0-9._-]{0,95}/[A-Za-z0-9][A-Za-z0-9._-]{0,95}$`
	// HuggingFaceRevisionPattern is a pinned commit: 40 lowercase hex.
	HuggingFaceRevisionPattern = `^[0-9a-f]{40}$`
	// ModelStageFilePathPattern is a repository-relative file path a stage
	// may fetch: forward-slash segments that never start with a dot.
	ModelStageFilePathPattern = `^[A-Za-z0-9_-][A-Za-z0-9._-]*(/[A-Za-z0-9_-][A-Za-z0-9._-]*)*$`
	// HuggingFaceOrigin is the only origin a stage request is sent to;
	// redirects from it may lead to any https host.
	HuggingFaceOrigin = "https://huggingface.co"
	// ModelStageMaxFiles bounds the files one stage may fetch.
	ModelStageMaxFiles = 64
	// ModelStageMaxRedirects bounds the redirects one file fetch may follow.
	ModelStageMaxRedirects = 5
	// ModelStageStagingDirPrefix names the hidden directory in the model
	// root that a stage promotes from.
	ModelStageStagingDirPrefix = ".ztd-staging-"
)

// Case and investigation IDs that scope the receipts of governed provider
// model-maintenance commands on the Inference Operator. A command dispatched
// for a run carries the run ID as its case instead of the maintenance case.
const (
	ProviderModelMaintenanceCaseID        = "ollama-model-maintenance"
	ProviderModelPullInvestigationID      = "ollama-model-pull"
	ProviderModelCopyInvestigationID      = "ollama-model-copy"
	ProviderModelInventoryInvestigationID = "ollama-model-inventory"
	ProviderModelResidencyInvestigationID = "ollama-model-residency"
	ProviderModelReleaseInvestigationID   = "ollama-model-release"
	ProviderModelStageInvestigationID     = "llamacpp-model-stage"
)

// Inference provider classes. The class names the inference runtime or
// provider API an Inference Operator calls; it is recorded on provider
// inventory entries, formation models, and governed inference requests.
// ztd-engine (built-in ZTD Engine), llamacpp, and ollama are local providers
// serving weights the deployment holds. Gemini, Anthropic, OpenAI, and the
// other hosted classes call vendor APIs with vendor API keys, and the weights
// stay with the vendor.
const (
	InferenceProviderOllama     = "ollama"
	InferenceProviderLlamaCpp   = "llamacpp"
	InferenceProviderZTDEngine  = "ztd-engine"
	InferenceProviderGemini     = "gemini"
	InferenceProviderAnthropic  = "anthropic"
	InferenceProviderOpenAI     = "openai"
	InferenceProviderBaseten    = "baseten"
	InferenceProviderNebius     = "nebius"
	InferenceProviderOpenRouter = "openrouter"
	InferenceProviderMistral    = "mistral"
	InferenceProviderMeta       = "meta"
	InferenceProviderXAI        = "xai"
	// InferenceProviderTypeSafe names the hosted System One Jev decision
	// provider (https://api.typesafe.ai/v1/systemone). It is NOT a chat
	// HostedInferenceProvider; an Operator serves it only when enrolled with
	// --allow-hosted-decision and a sealed typesafe_jev_api_key vault secret.
	InferenceProviderTypeSafe = "typesafe"
)

// HostedInferenceProviders lists every hosted provider class in canonical
// order: the order an Inference Operator discovers and declares them in.
var HostedInferenceProviders = []string{
	InferenceProviderGemini,
	InferenceProviderAnthropic,
	InferenceProviderOpenAI,
	InferenceProviderBaseten,
	InferenceProviderNebius,
	InferenceProviderOpenRouter,
	InferenceProviderMistral,
	InferenceProviderMeta,
	InferenceProviderXAI,
}

// LocalInferenceProviders lists every local provider class in canonical
// order.
var LocalInferenceProviders = []string{InferenceProviderOllama, InferenceProviderLlamaCpp, InferenceProviderZTDEngine}

// IsLocalInferenceProvider reports whether class names a provider serving
// weights the deployment holds.
func IsLocalInferenceProvider(class string) bool {
	return class == InferenceProviderOllama || class == InferenceProviderLlamaCpp || class == InferenceProviderZTDEngine
}

// IsHostedInferenceProvider reports whether class names a hosted provider.
func IsHostedInferenceProvider(class string) bool {
	for _, hosted := range HostedInferenceProviders {
		if class == hosted {
			return true
		}
	}
	return false
}

// HostedInferenceProviderOrigin returns the API origin a hosted provider
// class calls. It is bound into every hosted model identity digest, so it is
// a fixed value, never configuration.
func HostedInferenceProviderOrigin(class string) (string, bool) {
	switch class {
	case InferenceProviderGemini:
		return "https://generativelanguage.googleapis.com", true
	case InferenceProviderAnthropic:
		return "https://api.anthropic.com", true
	case InferenceProviderOpenAI:
		return "https://api.openai.com", true
	case InferenceProviderBaseten:
		return "https://inference.baseten.co", true
	case InferenceProviderNebius:
		return "https://api.tokenfactory.nebius.com", true
	case InferenceProviderOpenRouter:
		return "https://openrouter.ai", true
	case InferenceProviderMistral:
		return "https://api.mistral.ai", true
	case InferenceProviderMeta:
		return "https://api.meta.ai", true
	case InferenceProviderXAI:
		return "https://api.x.ai", true
	default:
		return "", false
	}
}

// HostedInferenceProviderAPIKeyEnv returns the secret env key holding a hosted
// provider class's API key. Each is the vendor's own variable name, so the
// agent CLIs ztd mcp agent run launches read the same key.
func HostedInferenceProviderAPIKeyEnv(class string) (EnvVarKey, bool) {
	switch class {
	case InferenceProviderGemini:
		return EnvVar.GeminiAPIKey, true
	case InferenceProviderAnthropic:
		return EnvVar.AnthropicAPIKey, true
	case InferenceProviderOpenAI:
		return EnvVar.OpenAIAPIKey, true
	case InferenceProviderBaseten:
		return EnvVar.BasetenAPIKey, true
	case InferenceProviderNebius:
		return EnvVar.NebiusAPIKey, true
	case InferenceProviderOpenRouter:
		return EnvVar.OpenRouterAPIKey, true
	case InferenceProviderMistral:
		return EnvVar.MistralAPIKey, true
	case InferenceProviderMeta:
		return EnvVar.MuseAPIKey, true
	case InferenceProviderXAI:
		return EnvVar.GrokAPIKey, true
	default:
		return "", false
	}
}

// agentHostedInferenceProviders maps an external coding agent binary to the
// hosted inference provider class serving that vendor's models. Agents without
// a matching hosted provider class (such as devin or goose) are absent.
var agentHostedInferenceProviders = map[AgentBinary]string{
	AgentBinaryClaude: InferenceProviderAnthropic,
	AgentBinaryCodex:  InferenceProviderOpenAI,
	AgentBinaryGemini: InferenceProviderGemini,
}

// AgentHostedInferenceProvider returns the hosted inference provider class
// matching agent, or false when the agent has no matching hosted provider class.
func AgentHostedInferenceProvider(agent AgentBinary) (string, bool) {
	class, ok := agentHostedInferenceProviders[agent]
	return class, ok
}

// HostedModelFormat is the provider inventory format of a hosted model: the
// vendor serves it, so it has no local weight format.
const HostedModelFormat = "hosted"

// HostedModelProvenance labels a hosted generation's egress attestation: the
// provider reported the model it served; no weights were attested.
const HostedModelProvenance = "hosted-provider-reported"

// Model store layouts a Provenance Operator attests beneath its
// --model-storage-root (--model-storage-format).
const (
	// ModelStorageFormatOllama is Ollama's manifests/ + content-addressed blobs/ store.
	ModelStorageFormatOllama = "ollama"
	// ModelStorageFormatLlamaCpp is a llama-server --models-dir of GGUF files.
	ModelStorageFormatLlamaCpp = "llamacpp"
)

// ModelWeightMediaTypeGGUF labels a GGUF weight file attested from a
// llama.cpp model store.
const ModelWeightMediaTypeGGUF = "application/vnd.ggml.gguf"

// ModelWeightFormatGGUF is the provider inventory weight format of a GGUF
// model, the value Ollama reports in its model details.
const ModelWeightFormatGGUF = "gguf"

const (
	// Bound full blob hashes independently of the command-channel goroutine count.
	ModelProvenanceHashConcurrency = 2
	ModelProvenanceHashBufferBytes = 1 << 20
	// A blob whose identity changed within this window of its hash start is
	// re-hashed on next use: coarse filesystem timestamps cannot order the
	// change against the hash.
	ModelProvenanceBlobIdentitySettleWindow = time.Second
	// Strict verification waits on attestation-recorded events for durable
	// completion coverage, never a fixed sleep or a re-read timer.
	ModelProvenanceCompletionTimeout = 5 * time.Minute
)

// ProviderObservationCompletionTimeout bounds a strict run's completion wait for
// the Observer's observation-recorded events. Each assignment's windows are
// sealed as its result is recorded, so the wait covers only the run's last
// windows; FINALIZE only stops sampling and signs, so a window this late is
// missing.
const ProviderObservationCompletionTimeout = 30 * time.Second

// Managed llama-server supervision (--inference-llamacpp-managed). The
// supervisor polls a spawned router for readiness, restarts it after an
// unexpected exit with bounded exponential backoff, and stops it with a grace
// period before killing its process tree.
const (
	// InferenceLlamaCppReadyPollInterval spaces the readiness probes of a
	// spawned router.
	InferenceLlamaCppReadyPollInterval = 250 * time.Millisecond
	// InferenceLlamaCppReadyTimeout bounds how long a spawned router may take
	// to become ready before it is killed and restarted.
	InferenceLlamaCppReadyTimeout = 2 * time.Minute
	// InferenceLlamaCppProbeTimeout bounds one readiness probe request, so a
	// listener that accepts but never answers cannot stall the probe loop.
	InferenceLlamaCppProbeTimeout = 2 * time.Second
	// InferenceLlamaCppRestartInitialBackoff is the first restart delay.
	InferenceLlamaCppRestartInitialBackoff = time.Second
	// InferenceLlamaCppRestartMaxBackoff caps the doubling restart delay.
	InferenceLlamaCppRestartMaxBackoff = time.Minute
	// InferenceLlamaCppRestartStableReady is how long a router must stay
	// ready for the restart delay to reset to the initial backoff.
	InferenceLlamaCppRestartStableReady = 5 * time.Minute
	// InferenceLlamaCppStopGrace is how long a stopping router has to exit
	// after Terminate before its process tree is killed.
	InferenceLlamaCppStopGrace = 10 * time.Second
	// InferenceLlamaCppStderrLineLimit bounds one buffered line of router
	// stderr; longer lines are skipped unclassified.
	InferenceLlamaCppStderrLineLimit = 4096
)

// LlamaCppExitCause classifies why a managed llama-server router stopped
// serving. It is the only router failure detail a lifecycle log carries.
type LlamaCppExitCause string

const (
	// LlamaCppExitPortInUse: the port is held by another listener, or the
	// router could not bind it.
	LlamaCppExitPortInUse LlamaCppExitCause = "port_in_use"
	// LlamaCppExitBadModelsDir: the router could not read --models-dir.
	LlamaCppExitBadModelsDir LlamaCppExitCause = "bad_models_dir"
	// LlamaCppExitEnvironment: the router could not resolve or create a
	// directory it derives from its environment, such as its cache.
	LlamaCppExitEnvironment LlamaCppExitCause = "environment"
	// LlamaCppExitNotReady: the router did not become ready in time.
	LlamaCppExitNotReady LlamaCppExitCause = "not_ready"
	// LlamaCppExitExited: the router exited for any other reason.
	LlamaCppExitExited LlamaCppExitCause = "exited"
)

// LlamaCppComputeBackend is the compute backend a managed router reported
// loading, classified from its stderr.
type LlamaCppComputeBackend string

const (
	LlamaCppComputeCUDA   LlamaCppComputeBackend = "cuda"
	LlamaCppComputeVulkan LlamaCppComputeBackend = "vulkan"
	LlamaCppComputeMetal  LlamaCppComputeBackend = "metal"
	LlamaCppComputeCPU    LlamaCppComputeBackend = "cpu"
)

// --inference-llamacpp-gpu-layers keywords, passed through as llama-server
// --gpu-layers values. Any other value is a non-negative layer count.
const (
	// LlamaCppGPULayersAuto lets llama-server fit layers to free device memory.
	LlamaCppGPULayersAuto = "auto"
	// LlamaCppGPULayersAll offloads every layer.
	LlamaCppGPULayersAll = "all"
)
