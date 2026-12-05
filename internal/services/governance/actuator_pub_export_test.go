// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package governance

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestActuatorPublicKeyExport(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		tmpDir := testutil.TempDir(t)
		fileSvc, err := fs.NewRuntimeFileService(tmpDir, testutil.NewTestLogger())
		require.NoError(t, err)
		privKey, err := pqcrypto.GenerateKey()
		require.NoError(t, err)
		pubKey := privKey.PublicKey()
		logger := testutil.NewTestLogger()

		err = ExportActuatorPublicKey(fileSvc, pubKey, "test-Actuator-key", logger)
		require.NoError(t, err)

		jsonRel := filepath.Join(constants.PkiDirname, constants.ActuatorPubJSONFilename)
		jsonData, err := fileSvc.ReadFile(context.Background(), jsonRel)
		require.NoError(t, err)

		var parsed models.ActuatorPublicKeyExport
		require.NoError(t, json.Unmarshal(jsonData, &parsed))
		assert.Equal(t, "test-Actuator-key", parsed.KeyID)
		assert.Equal(t, pqcrypto.EncodePublicKeyHex(pubKey), parsed.PublicKey)
		assert.Equal(t, pqcrypto.AlgorithmName, parsed.Algorithm)
	})

	t.Run("NilLogger", func(t *testing.T) {
		tmpDir := testutil.TempDir(t)
		fileSvc, err := fs.NewRuntimeFileService(tmpDir, testutil.NewTestLogger())
		require.NoError(t, err)
		privKey, err := pqcrypto.GenerateKey()
		require.NoError(t, err)
		pubKey := privKey.PublicKey()

		err = ExportActuatorPublicKey(fileSvc, pubKey, "key-id", nil)
		require.NoError(t, err)

		jsonRel := filepath.Join(constants.PkiDirname, constants.ActuatorPubJSONFilename)
		_, err = fileSvc.ReadFile(context.Background(), jsonRel)
		require.NoError(t, err, "JSON export should be created even with nil logger")
	})

	t.Run("OverwriteExisting", func(t *testing.T) {
		tmpDir := testutil.TempDir(t)
		fileSvc, err := fs.NewRuntimeFileService(tmpDir, testutil.NewTestLogger())
		require.NoError(t, err)
		privKey1, err := pqcrypto.GenerateKey()
		require.NoError(t, err)
		pubKey1 := privKey1.PublicKey()

		privKey2, err := pqcrypto.GenerateKey()
		require.NoError(t, err)
		pubKey2 := privKey2.PublicKey()

		logger := testutil.NewTestLogger()

		require.NoError(t, ExportActuatorPublicKey(fileSvc, pubKey1, "key-1", logger))
		require.NoError(t, ExportActuatorPublicKey(fileSvc, pubKey2, "key-2", logger))

		jsonRel := filepath.Join(constants.PkiDirname, constants.ActuatorPubJSONFilename)
		jsonData, err := fileSvc.ReadFile(context.Background(), jsonRel)
		require.NoError(t, err)

		var parsed models.ActuatorPublicKeyExport
		require.NoError(t, json.Unmarshal(jsonData, &parsed))
		assert.Equal(t, "key-2", parsed.KeyID)
		assert.Equal(t, pqcrypto.EncodePublicKeyHex(pubKey2), parsed.PublicKey)
	})

	t.Run("FilePermissions", func(t *testing.T) {
		tmpDir := testutil.TempDir(t)
		fileSvc, err := fs.NewRuntimeFileService(tmpDir, testutil.NewTestLogger())
		require.NoError(t, err)
		privKey, err := pqcrypto.GenerateKey()
		require.NoError(t, err)
		pubKey := privKey.PublicKey()

		logger := testutil.NewTestLogger()

		err = ExportActuatorPublicKey(fileSvc, pubKey, "key-id", logger)
		require.NoError(t, err)

		jsonRel := filepath.Join(constants.PkiDirname, constants.ActuatorPubJSONFilename)
		info, err := fileSvc.Stat(context.Background(), jsonRel)
		require.NoError(t, err)
		if runtime.GOOS != "windows" {
			assert.Equal(t, os.FileMode(constants.PermFilePrivate), info.Mode().Perm())
		}
	})
}

func TestAuditorPublicKeyExport(t *testing.T) {
	tmpDir := testutil.TempDir(t)
	fileSvc, err := fs.NewRuntimeFileService(tmpDir, testutil.NewTestLogger())
	require.NoError(t, err)
	privKey, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	pubKey := privKey.PublicKey()
	keyID := pqcrypto.KeyID(pubKey)

	require.NoError(t, ExportAuditorPublicKey(fileSvc, pubKey, keyID, nil))
	body, err := fileSvc.ReadFile(context.Background(), filepath.Join(constants.PkiDirname, constants.AuditorPubJSONFilename))
	require.NoError(t, err)
	var parsed models.AuditorPublicKeyExport
	require.NoError(t, json.Unmarshal(body, &parsed))
	assert.Equal(t, keyID, parsed.KeyID)
	assert.Equal(t, pqcrypto.EncodePublicKeyHex(pubKey), parsed.PublicKey)
	assert.Equal(t, pqcrypto.AlgorithmName, parsed.Algorithm)
}
