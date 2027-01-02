// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Package up implements the top-level `ztd up` and `ztd down` zero-config
// local-first stack commands. It preserves ztd's strict three-owner runtime
// separation (Gateway HTTP/control plane, embedded Operator substrate, and
// outbound ZtdoService Operators with zero inbound listening ports) while
// automating hardware detection, SHA-256-verified model staging, loopback
// Gateway boot, local Operator deployment, and 5-seat ML-DSA-65 Tribunal
// consensus binding.
package up

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/services/inference"
)

const (
	localStackStateSchemaVersion   = "1.0.0"
	defaultLocalStackHTTPSPort     = 8443
	defaultLocalStackListenHost    = "127.0.0.1"
	defaultTribunalQuorum          = 3
	defaultTribunalDecisionThresh  = 0.70
	localDataOperatorDirname       = "local-data"
	localEngineOperatorDirname     = "local-engine"
	localTribunalOperatorDirname   = "local-tribunal"
	localStackOperatorRoleData     = "data"
	localStackOperatorRoleEngine   = "engine"
	localStackOperatorRoleTribunal = "tribunal"
)

// LocalStackOptions holds the validated user flags for `ztd up`.
type LocalStackOptions struct {
	Mode                inference.LocalStackMode
	Posture             constants.Posture
	Profile             inference.HardwareProfileID
	ListenHost          string
	HTTPSPort           int
	Offline             bool
	BundlePath          string
	MirrorURL           string
	WorkingDir          string
	EvalExplorer        bool
	SkipModels          bool
	AcceptUnrecoverable bool
	KeepOnError         bool
	TribunalQuorum      int
	TribunalThreshold   float64
	PolicyGuardProfile  string
	PolicyBundlePath    string
}

// PlannedOperator describes one isolated outbound ZtdoService Operator that
// `ztd up` deploys via `ztd operator deploy --local --background --approve`.
type PlannedOperator struct {
	Role        string   `json:"role"` // "data", "engine", or "tribunal"
	Dir         string   `json:"dir"`
	DeployArgs  []string `json:"deploy_args"`
	EngineModel string   `json:"engine_model,omitempty"`
}

// LocalStackEndpoints collects the ready-to-use local URLs and MCP client info.
type LocalStackEndpoints struct {
	GatewayURL      string `json:"gateway_url"`
	ConsoleURL      string `json:"console_url"`
	MCPHTTPURL      string `json:"mcp_http_url"`
	MCPStdioCommand string `json:"mcp_stdio_command"`
}

// LocalStackPlan is the deterministic, pure execution blueprint computed from
// LocalStackOptions and ResolvedProfile before any process or network I/O runs.
type LocalStackPlan struct {
	Mode              inference.LocalStackMode  `json:"mode"`
	Posture           constants.Posture         `json:"posture"`
	Profile           inference.ResolvedProfile `json:"profile"`
	ListenHost        string                    `json:"listen_host"`
	DialHost          string                    `json:"dial_host"`
	HTTPSPort         int                       `json:"https_port"`
	CertMode          string                    `json:"cert_mode"`
	ModelsRoot        string                    `json:"models_root"`
	ArbiterModelID    string                    `json:"arbiter_model_id,omitempty"`
	SkipModels        bool                      `json:"skip_models"`
	BindTribunal      bool                      `json:"bind_tribunal"`
	TribunalQuorum    int                       `json:"tribunal_quorum,omitempty"`
	TribunalThreshold float64                   `json:"tribunal_threshold,omitempty"`
	GatewayStartArgs  []string                  `json:"gateway_start_args"`
	Operators         []PlannedOperator         `json:"operators"`
	Endpoints         LocalStackEndpoints       `json:"endpoints"`
}

// RunningOperatorState records one deployed outbound Operator for `ztd down`
// and status inspection.
type RunningOperatorState struct {
	Role              string `json:"role"`
	Dir               string `json:"dir"`
	OperatorID        string `json:"operator_id"`
	OperatorSessionID string `json:"operator_session_id"`
}

// LocalStackState is persisted at .ztd/pids/local-stack.json via
// RuntimeFileService after `ztd up` succeeds.
type LocalStackState struct {
	SchemaVersion     string                       `json:"schema_version"`
	StartedAt         time.Time                    `json:"started_at"`
	WorkingDir        string                       `json:"working_dir"`
	Mode              inference.LocalStackMode     `json:"mode"`
	Posture           constants.Posture            `json:"posture"`
	ProfileID         inference.HardwareProfileID  `json:"profile_id"`
	ListenHost        string                       `json:"listen_host"`
	DialHost          string                       `json:"dial_host"`
	HTTPSPort         int                          `json:"https_port"`
	ModelsRoot        string                       `json:"models_root"`
	EstimatedVRAMMiB  uint64                       `json:"estimated_vram_mib"`
	DedicatedTribunal bool                         `json:"dedicated_tribunal"`
	TribunalBound     bool                         `json:"tribunal_bound"`
	TribunalModelID   string                       `json:"tribunal_model_id,omitempty"`
	TribunalOperator  string                       `json:"tribunal_operator_id,omitempty"`
	TribunalSuspended bool                         `json:"tribunal_suspended,omitempty"`
	StagedModels      []inference.StageModelResult `json:"staged_models,omitempty"`
	Operators         []RunningOperatorState       `json:"operators"`
	Endpoints         LocalStackEndpoints          `json:"endpoints"`
	Warnings          []string                     `json:"warnings,omitempty"`
}

// BuildLocalStackPlan validates opts and constructs the deterministic Gateway +
// outbound Operator + Tribunal plan without mutating disk or spawning processes.
func BuildLocalStackPlan(
	opts LocalStackOptions,
	resolved inference.ResolvedProfile,
	modelsRoot string,
	operatorsRoot string,
) (LocalStackPlan, error) {
	if !opts.Posture.Valid() {
		return LocalStackPlan{}, fmt.Errorf("local stack: posture %q: %w", opts.Posture, constants.ErrInvalidPosture)
	}
	if opts.HTTPSPort <= 0 || opts.HTTPSPort > 65535 {
		return LocalStackPlan{}, fmt.Errorf("local stack: --https-port %d must be between 1 and 65535: %w", opts.HTTPSPort, constants.ErrLocalStackInvalid)
	}
	listenHost := strings.TrimSpace(opts.ListenHost)
	if listenHost == "" {
		listenHost = defaultLocalStackListenHost
	}
	if !isValidListenHost(listenHost) {
		return LocalStackPlan{}, fmt.Errorf("local stack: invalid --listen-host %q (want IP address, localhost, or RFC hostname): %w", listenHost, constants.ErrLocalStackInvalid)
	}

	requiresL2 := opts.Posture == constants.PostureConsensus || opts.Posture == constants.PostureNotary
	if opts.SkipModels && requiresL2 {
		return LocalStackPlan{}, fmt.Errorf("local stack: --skip-models cannot be used with --posture %s because 5-seat L2 Tribunal requires the local arbiter model (use --posture doctrine or ratify, or omit --skip-models): %w", opts.Posture, constants.ErrLocalStackInvalid)
	}

	quorum := opts.TribunalQuorum
	if quorum == 0 {
		quorum = defaultTribunalQuorum
	}
	if quorum < constants.TribunalConsensusMinQuorum || quorum > 5 {
		return LocalStackPlan{}, fmt.Errorf("local stack: --tribunal-quorum %d must be between %d and 5: %w", quorum, constants.TribunalConsensusMinQuorum, constants.ErrConsensusQuorumInvalid)
	}
	threshold := opts.TribunalThreshold
	if threshold == 0 {
		threshold = defaultTribunalDecisionThresh
	}
	if threshold <= 0 || threshold >= 1 {
		return LocalStackPlan{}, fmt.Errorf("local stack: --tribunal-threshold %v must be in (0, 1): %w", threshold, constants.ErrLocalStackInvalid)
	}

	dialHost := listenHost
	certMode := "localhost"
	if listenHost == "0.0.0.0" || listenHost == "::" {
		dialHost = "127.0.0.1"
		certMode = "full"
	} else if !isLoopbackHost(listenHost) {
		certMode = "full"
	}

	var arbiterID string
	for _, a := range resolved.Artifacts {
		if a.Role == inference.LocalModelRoleArbiter {
			arbiterID = a.ID
			break
		}
	}
	if !opts.SkipModels && requiresL2 && arbiterID == "" {
		return LocalStackPlan{}, fmt.Errorf("local stack: profile %s has no arbiter model for 5-seat Tribunal: %w", resolved.Profile.ID, constants.ErrModelManifestInvalid)
	}

	policyProfile := strings.TrimSpace(opts.PolicyGuardProfile)
	policyBundle := strings.TrimSpace(opts.PolicyBundlePath)
	if policyProfile != "" && policyBundle != "" {
		return LocalStackPlan{}, fmt.Errorf("local stack: --policy-guard-profile and --policy-bundle are mutually exclusive: %w", constants.ErrPolicyBundleInvalid)
	}
	if policyProfile != "" {
		if _, err := governance.PolicyBundleForProfile(policyProfile); err != nil {
			return LocalStackPlan{}, fmt.Errorf("local stack: --policy-guard-profile: %w", err)
		}
	}
	portStr := strconv.Itoa(opts.HTTPSPort)
	gwArgs := []string{
		"gw", "start",
		"--https-port", portStr,
		"--listen-host", listenHost,
		"--cert-mode", certMode,
		"--posture", string(opts.Posture),
		fmt.Sprintf("--eval-explorer=%t", opts.EvalExplorer),
	}
	if policyProfile != "" {
		gwArgs = append(gwArgs, "--policy-guard", "--policy-guard-profile", policyProfile)
	} else if policyBundle != "" {
		gwArgs = append(gwArgs, "--policy-guard", "--policy-bundle", policyBundle)
	}
	if opts.AcceptUnrecoverable {
		gwArgs = append(gwArgs, "--accept-unrecoverable")
	}

	dataDir := filepath.Join(operatorsRoot, localDataOperatorDirname)
	dataDeployArgs := []string{
		"-e", dialHost,
		"operator", "deploy",
		"--local",
		"--dest-dir", dataDir,
		"--background",
		"--approve",
		"--capabilities", "data",
		"--gateway-https-port", portStr,
	}
	if opts.AcceptUnrecoverable {
		dataDeployArgs = append(dataDeployArgs, "--accept-unrecoverable")
	}

	operators := []PlannedOperator{
		{
			Role:       localStackOperatorRoleData,
			Dir:        dataDir,
			DeployArgs: dataDeployArgs,
		},
	}

	if !opts.SkipModels {
		engineDir := filepath.Join(operatorsRoot, localEngineOperatorDirname)
		engineArgs := []string{
			"-e", dialHost,
			"operator", "deploy",
			"--local",
			"--dest-dir", engineDir,
			"--background",
			"--approve",
			"--capabilities", "inference,provenance,observer",
			"--inference-engine",
			"--inference-llamacpp-model-root", modelsRoot,
			"--model-storage-root", modelsRoot,
			"--model-storage-format", "llamacpp",
			"--inference-llamacpp-ctx-size", strconv.Itoa(resolved.Profile.CtxSize),
			"--inference-llamacpp-gpu-layers", resolved.Profile.GPULayers,
			"--inference-llamacpp-models-max", strconv.Itoa(resolved.Profile.ModelsMax),
			"--inference-keep-alive", "-1",
			"--gateway-https-port", portStr,
		}
		if arbiterID != "" {
			engineArgs = append(engineArgs, "--decision-model", arbiterID)
		}
		if resolved.Profile.GPULayers == "0" {
			engineArgs = append(engineArgs, "--inference-llamacpp-device", "none")
		}
		if opts.AcceptUnrecoverable {
			engineArgs = append(engineArgs, "--accept-unrecoverable")
		}
		operators = append(operators, PlannedOperator{
			Role:        localStackOperatorRoleEngine,
			Dir:         engineDir,
			DeployArgs:  engineArgs,
			EngineModel: arbiterID,
		})

		if resolved.DedicatedTribunal && arbiterID != "" {
			tribunalDir := filepath.Join(operatorsRoot, localTribunalOperatorDirname)
			tribunalArgs := []string{
				"-e", dialHost,
				"operator", "deploy",
				"--local",
				"--dest-dir", tribunalDir,
				"--background",
				"--approve",
				"--capabilities", "inference,provenance,observer",
				"--inference-engine",
				"--inference-llamacpp-model-root", modelsRoot,
				"--model-storage-root", modelsRoot,
				"--model-storage-format", "llamacpp",
				"--decision-only=true",
				"--decision-model", arbiterID,
				"--inference-llamacpp-ctx-size", strconv.Itoa(resolved.Profile.DecisionCtxSize),
				"--inference-llamacpp-gpu-layers", resolved.Profile.GPULayers,
				"--inference-llamacpp-models-max", "1",
				"--inference-keep-alive", "-1",
				"--gateway-https-port", portStr,
			}
			if resolved.Profile.GPULayers == "0" {
				tribunalArgs = append(tribunalArgs, "--inference-llamacpp-device", "none")
			}
			if opts.AcceptUnrecoverable {
				tribunalArgs = append(tribunalArgs, "--accept-unrecoverable")
			}
			operators = append(operators, PlannedOperator{
				Role:        localStackOperatorRoleTribunal,
				Dir:         tribunalDir,
				DeployArgs:  tribunalArgs,
				EngineModel: arbiterID,
			})
		}
	}

	gatewayHostPort := net.JoinHostPort(dialHost, portStr)
	consoleHostPort := gatewayHostPort
	if isLoopbackHost(listenHost) || listenHost == "0.0.0.0" || listenHost == "::" {
		consoleHostPort = net.JoinHostPort("localhost", portStr)
	}
	endpoints := LocalStackEndpoints{
		GatewayURL:      "https://" + gatewayHostPort,
		ConsoleURL:      "https://" + consoleHostPort + "/console/",
		MCPHTTPURL:      "https://" + gatewayHostPort + "/mcp",
		MCPStdioCommand: fmt.Sprintf("ztd -e %s -p %d mcp stdio", dialHost, opts.HTTPSPort),
	}

	return LocalStackPlan{
		Mode:              opts.Mode,
		Posture:           opts.Posture,
		Profile:           resolved,
		ListenHost:        listenHost,
		DialHost:          dialHost,
		HTTPSPort:         opts.HTTPSPort,
		CertMode:          certMode,
		ModelsRoot:        modelsRoot,
		ArbiterModelID:    arbiterID,
		SkipModels:        opts.SkipModels,
		BindTribunal:      !opts.SkipModels && requiresL2,
		TribunalQuorum:    quorum,
		TribunalThreshold: threshold,
		GatewayStartArgs:  gwArgs,
		Operators:         operators,
		Endpoints:         endpoints,
	}, nil
}

func localStackStateRelPath() string {
	return path.Join(constants.PidDirname, constants.LocalStackStateFilename)
}

// ReadLocalStackState reads .ztd/pids/local-stack.json through RuntimeFileService.
// Returns (nil, nil) when no local stack state file exists.
func ReadLocalStackState(ctx context.Context, fileSvc fs.RuntimeFileService) (*LocalStackState, error) {
	if fileSvc == nil {
		return nil, fmt.Errorf("local stack: read state: %w", constants.ErrMissingRequiredField)
	}
	data, err := fileSvc.ReadFile(ctx, localStackStateRelPath())
	if errors.Is(err, constants.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("local stack: read state: %w", err)
	}
	var state LocalStackState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("local stack: decode state: %w: %w", constants.ErrLocalStackStateCorrupt, err)
	}
	if state.HTTPSPort <= 0 || state.DialHost == "" {
		return nil, fmt.Errorf("local stack: state missing endpoint metadata: %w", constants.ErrLocalStackStateCorrupt)
	}
	return &state, nil
}

// WriteLocalStackState atomically writes .ztd/pids/local-stack.json via RuntimeFileService.
func WriteLocalStackState(ctx context.Context, fileSvc fs.RuntimeFileService, state LocalStackState) error {
	if fileSvc == nil {
		return fmt.Errorf("local stack: write state: %w", constants.ErrMissingRequiredField)
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("local stack: marshal state: %w", err)
	}
	data = append(data, '\n')
	return fileSvc.WriteFile(ctx, localStackStateRelPath(), data, constants.PermFilePrivate)
}

// RemoveLocalStackState removes .ztd/pids/local-stack.json via RuntimeFileService.
func RemoveLocalStackState(ctx context.Context, fileSvc fs.RuntimeFileService) error {
	if fileSvc == nil {
		return fmt.Errorf("local stack: remove state: %w", constants.ErrMissingRequiredField)
	}
	return fileSvc.Remove(ctx, localStackStateRelPath())
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isValidListenHost(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	if strings.ContainsAny(host, " \t\r\n/") {
		return false
	}
	if net.ParseIP(host) != nil {
		return true
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	if strings.Contains(host, ":") || strings.HasPrefix(host, "-") || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
			if !isAlphaNum && c != '-' {
				return false
			}
		}
	}
	return true
}
