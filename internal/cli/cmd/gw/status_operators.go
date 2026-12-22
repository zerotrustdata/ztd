// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gw

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"

	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"

	"github.com/zerotrustdata/ztd/internal/cli/auth"
	authcmd "github.com/zerotrustdata/ztd/internal/cli/cmd/auth"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	clioperator "github.com/zerotrustdata/ztd/internal/cli/operator"
	"github.com/zerotrustdata/ztd/internal/cli/platform"
	"github.com/zerotrustdata/ztd/internal/cli/serve"
	coreconfig "github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/operatorcapability"
)

// Start flags `gw status` can attribute to an Operator. The Gateway only knows
// the values an Operator reported at registration (operatorv1.OperatorRuntimeConfig) plus,
// for the embedded Operator, the Gateway's own launch profile. rowHostedProviders
// is not a flag: it lists the hosted provider classes the Operator enrolled
// with, discovered from the API keys set when it started.
const (
	flagLog                = "--log"
	flagCloud              = "--cloud"
	flagProvider           = "--provider"
	flagInferenceEndpoint  = "--inference-ollama-endpoint"
	flagLlamaCppEndpoint   = "--inference-llamacpp-endpoint"
	flagLlamaCppModelRoot  = "--inference-llamacpp-model-root"
	flagLlamaCppManaged    = "--inference-llamacpp-managed"
	flagInferenceEngine    = "--inference-engine"
	flagLlamaCppPort       = "--inference-llamacpp-port"
	flagLlamaCppCtxSize    = "--" + config.FlagInferenceLlamaCppCtxSize
	flagLlamaCppGPULayers  = "--" + config.FlagInferenceLlamaCppGPULayers
	flagLlamaCppParallel   = "--" + config.FlagInferenceLlamaCppParallel
	flagLlamaCppDevice     = "--" + config.FlagInferenceLlamaCppDevice
	flagLlamaCppModelsMax  = "--" + config.FlagInferenceLlamaCppModelsMax
	flagInferenceKeepAlive = "--inference-keep-alive"
	rowHostedProviders     = "hosted-providers"
	flagModelStorageRoot   = "--model-storage-root"
	flagModelStorageFormat = "--model-storage-format"
	flagProvenanceID       = "--provenance-operator-id"
	flagObserverID         = "--provider-boundary-observer-id"

	flagScopeAll   = "all"
	flagUnsetValue = "(default)"
	cellUnknown    = "-"
)

// capabilityFlags lists, per capability, the start flags that tune it. They are
// shown for every Operator holding the capability and in this order.
var capabilityFlags = []struct {
	capability constants.OperatorCapability
	flags      []string
}{
	{constants.OperatorCapabilityInference, []string{flagInferenceEndpoint, flagLlamaCppEndpoint, flagLlamaCppManaged, flagInferenceEngine, flagLlamaCppModelRoot, flagLlamaCppPort, flagLlamaCppCtxSize, flagLlamaCppGPULayers, flagLlamaCppParallel, flagLlamaCppDevice, flagLlamaCppModelsMax, flagInferenceKeepAlive, rowHostedProviders}},
	{constants.OperatorCapabilityProvenance, []string{flagModelStorageRoot, flagModelStorageFormat, flagProvenanceID}},
	{constants.OperatorCapabilityObserver, []string{flagObserverID}},
}

// operatorStatus is one Operator row of `gw status`. Registry documents and the
// local launch profile both map onto it so every Operator renders identically.
type operatorStatus struct {
	ID           string
	Type         string
	Status       string
	Host         string
	Dir          string
	Capabilities constants.OperatorCapabilities

	// reported maps a start flag to its value. A missing key means the source
	// did not report the flag; an empty value means it was reported unset.
	reported map[string]string
}

type operatorInventory struct {
	Operators []operatorStatus
	// Unavailable is why the Gateway registry could not be listed ("" when it
	// could). Remote Operators are only known through the registry.
	Unavailable string
}

func operatorStatusFromDocument(op *operatorv1.OperatorDocument) operatorStatus {
	row := operatorStatus{
		ID:           op.Id,
		Type:         operatorTypeDisplay(constants.OperatorType(op.OperatorType)),
		Status:       op.Status,
		Host:         operatorHostnameDisplay(op),
		Dir:          op.LocalDir,
		Capabilities: operatorcapability.GetOperatorCapabilities(op),
		reported:     map[string]string{},
	}
	rc := op.RuntimeConfig
	if rc == nil {
		return row
	}
	if row.Dir == "" {
		row.Dir = rc.LocalDir
	}
	row.reportCustom(rc.LogLevel, rc.CloudMode, rc.CloudProvider)
	// An Inference Operator serves exactly one local provider; list only its
	// flags. Hosted providers it enrolled with are reported alongside. A
	// managed runtime's endpoint is its own loopback router, so it shows the
	// flags it was started with, never a synthesized endpoint flag.
	switch {
	case rc.InferenceEngine:
		row.reportEngine(rc.InferenceLlamacppModelRoot)
		row.reportLlamaCppTuning(llamaCppTuningFromProto(rc.InferenceLlamacppTuning))
	case rc.InferenceLlamacppManaged:
		row.reportManagedLlamaCpp(rc.InferenceLlamacppModelRoot, managedLlamaCppPort(rc.InferenceLlamacppEndpoint))
		row.reportLlamaCppTuning(llamaCppTuningFromProto(rc.InferenceLlamacppTuning))
	case rc.InferenceLlamacppEndpoint != "":
		row.reported[flagLlamaCppEndpoint] = rc.InferenceLlamacppEndpoint
		row.reported[flagLlamaCppModelRoot] = rc.InferenceLlamacppModelRoot
	default:
		row.reported[flagInferenceEndpoint] = rc.InferenceOllamaEndpoint
	}
	if len(rc.InferenceHostedProviders) > 0 {
		row.reported[rowHostedProviders] = strings.Join(rc.InferenceHostedProviders, ",")
	}
	row.reported[flagModelStorageRoot] = rc.ProvenanceOperatorModelStorageRoot
	// Operators resolve these to non-empty defaults before reporting; empty
	// means an Operator that predates reporting them, so leave them unknown.
	for flag, value := range map[string]string{
		flagInferenceKeepAlive: rc.InferenceKeepAlive,
		flagModelStorageFormat: rc.ProvenanceOperatorModelStorageFormat,
		flagProvenanceID:       rc.ProvenanceOperatorId,
		flagObserverID:         rc.ProviderBoundaryObserverId,
	} {
		if value != "" {
			row.reported[flag] = value
		}
	}
	return row
}

// reportManagedLlamaCpp records a managed llama.cpp runtime's start flags.
func (o *operatorStatus) reportManagedLlamaCpp(modelRoot, port string) {
	o.reported[flagLlamaCppManaged] = strconv.FormatBool(true)
	o.reported[flagLlamaCppModelRoot] = modelRoot
	o.reported[flagLlamaCppPort] = port
}

// reportEngine records an in-process native engine runtime's start flags.
func (o *operatorStatus) reportEngine(modelRoot string) {
	o.reported[flagInferenceEngine] = strconv.FormatBool(true)
	o.reported[flagLlamaCppModelRoot] = modelRoot
}

// reportLlamaCppTuning records each tuning flag a managed runtime set.
func (o *operatorStatus) reportLlamaCppTuning(tuning coreconfig.LlamaCppTuning) {
	for flag, value := range map[string]string{
		flagLlamaCppCtxSize:   optionalInt(tuning.CtxSize),
		flagLlamaCppGPULayers: tuning.GPULayers,
		flagLlamaCppParallel:  optionalInt(tuning.Parallel),
		flagLlamaCppDevice:    tuning.Device,
		flagLlamaCppModelsMax: optionalInt(tuning.ModelsMax),
	} {
		if value != "" {
			o.reported[flag] = value
		}
	}
}

func llamaCppTuningFromProto(tuning *operatorv1.LlamaCppTuning) coreconfig.LlamaCppTuning {
	return coreconfig.LlamaCppTuning{
		CtxSize:   int(tuning.GetCtxSize()),
		GPULayers: tuning.GetGpuLayers(),
		Parallel:  int(tuning.GetParallel()),
		Device:    tuning.GetDevice(),
		ModelsMax: int(tuning.GetModelsMax()),
	}
}

// managedLlamaCppPort returns the port of a managed runtime's loopback router
// endpoint, or "" when the endpoint names none.
func managedLlamaCppPort(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	return u.Port()
}

// reportCustom records only the common flags that differ from their defaults.
func (o *operatorStatus) reportCustom(logLevel string, cloud bool, provider string) {
	if logLevel != "" && logLevel != constants.LogLevelInfo {
		o.reported[flagLog] = logLevel
	}
	if cloud {
		o.reported[flagCloud] = "true"
		o.reported[flagProvider] = provider
	}
}

// fillFromProfile adds the values the Gateway launched its embedded Operator
// with. Values the registry already reported are kept.
func (o *operatorStatus) fillFromProfile(cfg serve.GatewayConfig) {
	if _, ok := o.reported[flagLog]; !ok {
		o.reportCustom(cfg.LogLevel, false, "")
	}
	profile := map[string]string{
		flagInferenceEndpoint:  cfg.InferenceOllamaEndpoint,
		flagLlamaCppEndpoint:   cfg.InferenceLlamaCppEndpoint,
		flagLlamaCppModelRoot:  cfg.InferenceLlamaCppModelRoot,
		flagInferenceKeepAlive: cfg.InferenceKeepAlive,
		flagModelStorageRoot:   cfg.ProvenanceOperatorModelStorageRoot,
		flagModelStorageFormat: cfg.ProvenanceOperatorModelStorageFormat,
		flagProvenanceID:       cfg.ProvenanceOperatorID,
		flagObserverID:         cfg.ProviderBoundaryObserverID,
	}
	// A managed or in-process native engine runtime has no endpoint flag of
	// either provider; its selector replaces them.
	registryEngine := o.reported[flagInferenceEngine] == strconv.FormatBool(true)
	registryManaged := o.reported[flagLlamaCppManaged] == strconv.FormatBool(true)
	switch {
	case cfg.InferenceEngine || registryEngine:
		delete(profile, flagInferenceEndpoint)
		delete(profile, flagLlamaCppEndpoint)
		profile[flagInferenceEngine] = strconv.FormatBool(true)
		if !registryEngine {
			o.reportLlamaCppTuning(cfg.InferenceLlamaCppTuning)
		}
	case cfg.InferenceLlamaCppManaged || registryManaged:
		delete(profile, flagInferenceEndpoint)
		delete(profile, flagLlamaCppEndpoint)
		profile[flagLlamaCppManaged] = strconv.FormatBool(true)
		profile[flagLlamaCppPort] = portOrDefault(cfg.InferenceLlamaCppPort, constants.InferenceLlamaCppManagedDefaultPort)
		// A registry managed row carries the running router's whole tuning,
		// unset fields included; the launch profile's tuning never mixes in.
		if !registryManaged {
			o.reportLlamaCppTuning(cfg.InferenceLlamaCppTuning)
		}
	}
	for flag, value := range profile {
		if _, ok := o.reported[flag]; !ok {
			o.reported[flag] = value
		}
	}
}

func operatorTypeDisplay(t constants.OperatorType) string {
	if t == "" {
		return cellUnknown
	}
	return string(t)
}

// flagRows returns the (capability, flag, value) rows for this Operator: common
// flags that were customised, then each held capability's flags.
func (o *operatorStatus) flagRows() [][3]string {
	var rows [][3]string
	for _, flag := range []string{flagLog, flagCloud, flagProvider} {
		if value, ok := o.reported[flag]; ok {
			rows = append(rows, [3]string{flagScopeAll, flag, flagValueDisplay(value)})
		}
	}
	for _, capability := range capabilityFlags {
		if !o.Capabilities.Has(capability.capability) {
			continue
		}
		for _, flag := range capability.flags {
			if value, ok := o.reported[flag]; ok {
				rows = append(rows, [3]string{string(capability.capability), flag, flagValueDisplay(value)})
			}
		}
	}
	return rows
}

func flagValueDisplay(value string) string {
	if value == "" {
		return flagUnsetValue
	}
	return value
}

// collectOperatorInventory lists every connected Operator as one row each. The
// registry is authoritative; the local embedded Operator is added from the
// launch profile when the registry cannot list it (for example before the CLI
// is enrolled). This is local process status, not a fabricated enrollment,
// owner binding, or Operator session.
func collectOperatorInventory(client authcmd.APIClient, fileSvc fs.RuntimeFileService, cfg *config.Config) operatorInventory {
	var inv operatorInventory
	profile, profileErr := serve.ReadLaunchProfile(fileSvc)
	hasEmbedded := false
	if client == nil {
		inv.Unavailable = "CLI not enrolled"
	} else {
		reqPath := constants.APIPaths.Operators
		if creds, _ := auth.LoadCredentials(fileSvc, cfg); creds != nil && creds.UserID != "" {
			reqPath += "?user_id=" + creds.UserID
		}
		resp, err := client.Get(reqPath)
		var response models.OperatorSlotResponse
		if err != nil || json.Unmarshal(resp, &response) != nil || !response.Success {
			inv.Unavailable = "registry query failed"
		} else {
			for _, op := range response.Operators {
				if !clioperator.IsConnected(op) {
					continue
				}
				row := operatorStatusFromDocument(op)
				if constants.OperatorType(op.OperatorType) == constants.OperatorTypeEmbedded {
					hasEmbedded = true
					if profileErr == nil {
						row.fillFromProfile(profile.Config)
					}
				}
				inv.Operators = append(inv.Operators, row)
			}
		}
	}
	if !hasEmbedded {
		if row, ok := localEmbeddedOperator(fileSvc, profile, profileErr); ok {
			inv.Operators = append(inv.Operators, row)
		}
	}
	sort.SliceStable(inv.Operators, func(i, j int) bool {
		a, b := inv.Operators[i], inv.Operators[j]
		if (a.Type == string(constants.OperatorTypeEmbedded)) != (b.Type == string(constants.OperatorTypeEmbedded)) {
			return a.Type == string(constants.OperatorTypeEmbedded)
		}
		return a.ID < b.ID
	})
	return inv
}

// localEmbeddedOperator describes the Gateway's in-process Operator from the
// managed process and its validated launch profile. A running process with an
// unreadable profile still has an Operator; its capabilities are unknown.
func localEmbeddedOperator(fileSvc fs.RuntimeFileService, profile serve.GatewayLaunchProfile, profileErr error) (operatorStatus, bool) {
	exists, err := fileSvc.FileExists(context.Background(), filepath.Join(constants.PidDirname, constants.OperatorPIDFilename))
	if err != nil || !exists {
		return operatorStatus{}, false
	}
	pm, err := platform.NewProcessManager(fileSvc)
	if err != nil {
		return operatorStatus{}, false
	}
	running, _, err := pm.OperatorStatus()
	if err != nil || !running {
		return operatorStatus{}, false
	}
	row := operatorStatus{
		ID:       string(constants.DocIDEmbeddedOperator),
		Type:     string(constants.OperatorTypeEmbedded),
		Status:   "running",
		Host:     "local",
		reported: map[string]string{},
	}
	if profileErr == nil {
		row.Capabilities = profile.Config.OperatorCapabilities.WithDefault()
		row.fillFromProfile(profile.Config)
	}
	// The embedded Operator always works in its own directory under the
	// Gateway's runtime tree.
	if row.Dir == "" {
		row.Dir = filepath.Join(fileSvc.Resolve(""), constants.OperatorsDirname, constants.EmbeddedOperatorDirname)
	}
	return row, true
}

// printOperatorTables renders the Operators table (one row per Operator ID) and
// the Operator flags table (one row per start flag value).
func printOperatorTables(w io.Writer, inv operatorInventory) {
	if len(inv.Operators) == 0 {
		if inv.Unavailable != "" {
			fmt.Fprintf(w, "Operators  unavailable (%s)\n", inv.Unavailable)
		} else {
			fmt.Fprintln(w, "Operators  none")
		}
		return
	}
	fmt.Fprintln(w, "Operators")
	table := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	fmt.Fprintln(table, "  OPERATOR ID\tTYPE\tSTATUS\tHOST\tCAPABILITIES\tDIRECTORY")
	for _, op := range inv.Operators {
		capabilities := op.Capabilities.String()
		if len(op.Capabilities) == 0 {
			capabilities = "unknown"
		}
		fmt.Fprintf(table, "  %s\t%s\t%s\t%s\t%s\t%s\n",
			op.ID, op.Type, op.Status, op.Host, capabilities, valueOrUnknown(op.Dir))
	}
	_ = table.Flush()

	flags := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	count := 0
	for _, op := range inv.Operators {
		for _, row := range op.flagRows() {
			if count == 0 {
				fmt.Fprintln(w)
				fmt.Fprintln(w, "Operator flags")
				fmt.Fprintln(flags, "  OPERATOR ID\tCAPABILITY\tFLAG\tVALUE")
			}
			count++
			fmt.Fprintf(flags, "  %s\t%s\t%s\t%s\n", op.ID, row[0], row[1], row[2])
		}
	}
	_ = flags.Flush()
	if inv.Unavailable != "" {
		fmt.Fprintf(w, "\nRemote Operators  unavailable (%s)\n", inv.Unavailable)
	}
}

func valueOrUnknown(value string) string {
	if value == "" {
		return cellUnknown
	}
	return value
}
