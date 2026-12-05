// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gateway

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
)

func TestPublicContractPackFixturesMLDSA65Signatures(t *testing.T) {
	t.Parallel()

	fixturesDir := filepath.Join("..", "..", "..", "ztd-adapter", "contract-pack", "public", "fixtures")
	entries, err := os.ReadDir(fixturesDir)
	require.NoError(t, err)
	require.NotEmpty(t, entries)

	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(fixturesDir, entry.Name()))
		require.NoError(t, err, entry.Name())

		var fixture struct {
			FixturePublicKey string                 `json:"fixture_public_key"`
			SignedBatch      models.PublicFeedBatch `json:"signed_batch"`
		}
		require.NoError(t, json.Unmarshal(data, &fixture), entry.Name())

		pub, err := pqcrypto.ParsePublicKeyHex(fixture.FixturePublicKey)
		require.NoError(t, err, entry.Name())
		require.Equal(t, pqcrypto.KeyID(pub), fixture.SignedBatch.SigningKeyID, entry.Name())

		require.NotEmpty(t, fixture.SignedBatch.Records, entry.Name())
		for _, rec := range fixture.SignedBatch.Records {
			sum := sha256.Sum256([]byte(rec.RecordBytes))
			require.Equal(t, hex.EncodeToString(sum[:]), rec.RecordHash, entry.Name())
		}

		expectedHash := models.ComputePublicFeedBatchHash(
			fixture.SignedBatch.ProtocolVersion,
			fixture.SignedBatch.SchemaVersion,
			fixture.SignedBatch.SourceID,
			fixture.SignedBatch.FirstSequence,
			fixture.SignedBatch.LastSequence,
			fixture.SignedBatch.PreviousBatchHash,
			fixture.SignedBatch.RecordHashes,
			fixture.SignedBatch.GeneratedAt,
			fixture.SignedBatch.SigningKeyID,
		)
		require.Equal(t, expectedHash, fixture.SignedBatch.ContentHash, entry.Name())

		contentHashBytes, err := hex.DecodeString(fixture.SignedBatch.ContentHash)
		require.NoError(t, err, entry.Name())
		require.True(t, pqcrypto.VerifyHex(pub, contentHashBytes, fixture.SignedBatch.Signature), entry.Name())
	}
}
