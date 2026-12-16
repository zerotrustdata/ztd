// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build !linux

package shared

import (
	"context"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// SSHAgentUnlockOptions customizes Linux ssh-agent unlock recovery; unused on
// non-Linux platforms.
type SSHAgentUnlockOptions struct {
	Subject         string
	RecoveryCommand string
	ContinueMessage string
	AfterUnlockNote string
	RetryCommand    string
	Check           func() error
	FindKey         func(string) (string, error)
	LoadKey         func(context.Context, string) error
	Interactive     *bool
	AgentSocket     *string
}

func IsSSHAgentUnlockHandled(error) bool { return false }

func MarkSSHAgentUnlockHandled(err error) error { return err }

func PrepareSSHAgentKeystore(*cobra.Command, fs.RuntimeFileService, SSHAgentUnlockOptions) error {
	return nil
}

func HandleSSHAgentUnlockError(_ *cobra.Command, _ []string, cmdErr error, _ func() fs.RuntimeFileService) (bool, error) {
	return false, cmdErr
}
