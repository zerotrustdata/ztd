// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"fmt"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/governance"
)

// LoadedDomainPack binds a resolved governance.ResolvedDomainPack with its
// compiled engine.Policy (and verified digest) plus optional L1Doctrine overlay.
type LoadedDomainPack struct {
	Pack         *governance.ResolvedDomainPack
	EnginePolicy *Policy
	Doctrine     *governance.L1Doctrine
}

// LoadDomainPack loads and verifies every artifact referenced by a
// ztd-domain-pack-v1 manifest: CEL PolicyBundle, engine.Policy (checking any
// pinned engine_policy_sha256), and optional L1Doctrine overlay directory.
func LoadDomainPack(path string) (*LoadedDomainPack, error) {
	resolved, err := governance.LoadDomainPack(path)
	if err != nil {
		return nil, err
	}
	var engPol *Policy
	if resolved.EnginePolicyPath != "" {
		engPol, err = LoadPolicy(resolved.EnginePolicyPath)
		if err != nil {
			return nil, err
		}
		if want := strings.ToLower(strings.TrimSpace(resolved.Manifest.EnginePolicySHA256)); want != "" && engPol.Digest() != want {
			return nil, fmt.Errorf("%w: engine_policy_sha256 mismatch: got %s, want %s", constants.ErrEnginePolicyInvalid, engPol.Digest(), want)
		}
	}
	doctrine, err := governance.NewL1DoctrineFromDir(resolved.DoctrineOverlayDir)
	if err != nil {
		return nil, fmt.Errorf("domain pack: load doctrine overlay: %w", err)
	}
	return &LoadedDomainPack{
		Pack:         resolved,
		EnginePolicy: engPol,
		Doctrine:     doctrine,
	}, nil
}
