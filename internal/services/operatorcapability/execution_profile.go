// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package operatorcapability

import (
	"fmt"

	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
)

// ResolveExecutionProfile returns the effective execution profile from an
// OperatorRuntimeConfig, defaulting nil or unspecified to HOST. Unknown
// protobuf enum values return an empty profile so downstream validation fails
// closed instead of widening privileges.
func ResolveExecutionProfile(cfg *operatorv1.OperatorRuntimeConfig) constants.OperatorExecutionProfile {
	if cfg == nil {
		return constants.OperatorExecutionProfileHost
	}
	profile, err := models.OperatorExecutionProfileFromProto(cfg.GetExecutionProfile())
	if err != nil {
		return ""
	}
	return profile
}

// GetExecutionProfile resolves the execution profile from an OperatorDocument.
func GetExecutionProfile(op *operatorv1.OperatorDocument) constants.OperatorExecutionProfile {
	if op == nil {
		return constants.OperatorExecutionProfileHost
	}
	return ResolveExecutionProfile(op.GetRuntimeConfig())
}

// ValidateExecutionProfile validates that a protobuf execution profile value
// is recognized (UNSPECIFIED, HOST, or WORKSPACE_ONLY).
func ValidateExecutionProfile(profile operatorv1.OperatorExecutionProfile) error {
	_, err := models.OperatorExecutionProfileFromProto(profile)
	return err
}

// ValidateExecutionProfileAction enforces the action boundary for profile.
// HOST allows all actions permitted by the Operator's capabilities;
// WORKSPACE_ONLY refuses host-level shell, deployment, and port-probing actions
// fail closed; any unrecognized profile fails closed.
func ValidateExecutionProfileAction(profile constants.OperatorExecutionProfile, action constants.ActionType) error {
	switch profile {
	case constants.OperatorExecutionProfileHost:
		return nil
	case constants.OperatorExecutionProfileWorkspaceOnly:
		// Enforced below.
	default:
		return fmt.Errorf("%w: %q", constants.ErrOperatorExecutionProfileInvalid, profile)
	}
	switch action {
	case constants.ActionTypeHeartbeat,
		constants.ActionTypeShutdown,
		constants.ActionTypeCancel,
		constants.ActionTypeFileEdit,
		constants.ActionTypeEvalWorkspaceSeed,
		constants.ActionTypeFsList,
		constants.ActionTypeFsRead,
		constants.ActionTypeFsGrep,
		constants.ActionTypeFetchFileHistory,
		constants.ActionTypeFetchFileDiff,
		constants.ActionTypeRestoreFile,
		constants.ActionTypeFetchHistory,
		constants.ActionTypeFetchLogs,
		constants.ActionTypeInference,
		constants.ActionTypeLlamaCppModelStage,
		constants.ActionTypeOllamaModelInventory,
		constants.ActionTypeOllamaModelResidency,
		constants.ActionTypeOllamaModelRelease,
		constants.ActionTypeOllamaModelPull,
		constants.ActionTypeOllamaModelCopy,
		constants.ActionTypeMcpCall,
		constants.ActionTypeEvalAnswer,
		constants.ActionTypeProviderBoundaryObservation,
		constants.ActionTypeModelProvenanceObservation:
		return nil
	default:
		return fmt.Errorf("%w: action %s", constants.ErrOperatorWorkspaceOnlyActionDenied, action)
	}
}

// ValidateExecutionProfileNativeTool enforces the native MCP tool boundary for
// profile. Under WORKSPACE_ONLY, only workspace-confined file tools and local
// audit receipt reads are admitted; shell execution and host-admin/network
// probes fail closed. Unrecognized profiles fail closed.
func ValidateExecutionProfileNativeTool(profile constants.OperatorExecutionProfile, toolName string) error {
	switch profile {
	case constants.OperatorExecutionProfileHost:
		return nil
	case constants.OperatorExecutionProfileWorkspaceOnly:
		// Enforced below.
	default:
		return fmt.Errorf("%w: %q", constants.ErrOperatorExecutionProfileInvalid, profile)
	}
	switch toolName {
	case constants.MCPToolReadFile,
		constants.MCPToolListDirectory,
		constants.MCPToolSearchFile,
		constants.MCPToolSearchDirectory,
		constants.MCPToolFileEdit,
		constants.MCPToolFileHistory,
		constants.MCPToolFileDiff,
		constants.MCPToolRestoreFile,
		constants.MCPToolFsFileChecksum,
		constants.MCPToolFsFileMatch,
		constants.MCPToolFsDiskUsage,
		constants.MCPToolEventReceiptList,
		constants.MCPToolEventReceiptGet:
		return nil
	default:
		return fmt.Errorf("%w: native tool %q", constants.ErrOperatorWorkspaceOnlyActionDenied, toolName)
	}
}
