// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	ztd_fs "github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

type vaultENOENTFileService struct {
	ztd_fs.RuntimeFileService
	failPath string
}

func (f vaultENOENTFileService) ReadFile(ctx context.Context, relPath string) ([]byte, error) {
	if relPath == f.failPath {
		return nil, fmt.Errorf("%w: %w: dial unix /tmp/missing-agent.sock: %w",
			constants.ErrEvaluationEvidenceVaultRequired,
			constants.ErrVaultKeyReadFailed,
			os.ErrNotExist,
		)
	}
	return f.RuntimeFileService.ReadFile(ctx, relPath)
}

func TestSuiteStore_VaultENOENTNotMaskedAsNotFound(t *testing.T) {
	t.Parallel()

	root := testutil.TempDir(t)
	baseSvc, err := ztd_fs.NewRuntimeFileService(root, testutil.NewTestLogger())
	require.NoError(t, err)
	suiteRel := path.Join(constants.EvaluationSuitesPath, "diag-sec-inv-fast-v2"+constants.FileExtJSON)
	require.NoError(t, baseSvc.MkdirAll(context.Background(), constants.EvaluationSuitesPath, constants.PermDirPrivate))
	require.NoError(t, baseSvc.WriteFile(context.Background(), suiteRel, []byte("sealed-ciphertext"), constants.PermFileReadOnly))

	store := NewStore(vaultENOENTFileService{RuntimeFileService: baseSvc, failPath: suiteRel})

	_, err = store.ListSuites(context.Background())
	require.Error(t, err)
	require.ErrorIs(t, err, constants.ErrEvaluationEvidenceVaultRequired)
	require.ErrorIs(t, err, constants.ErrVaultKeyReadFailed)
	require.NotErrorIs(t, err, constants.ErrNotFound, "a missing ssh-agent socket ENOENT must not be masked as suite not found")

	_, _, err = store.ResolveSuite(context.Background(), "diag-sec-inv-fast-v2")
	require.Error(t, err)
	require.ErrorIs(t, err, constants.ErrEvaluationEvidenceVaultRequired)
	require.ErrorIs(t, err, fs.ErrNotExist)
	require.NotErrorIs(t, err, constants.ErrNotFound)
}
