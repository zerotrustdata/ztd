// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/zerotrustdata/ztd/internal/constants"
	eng "github.com/zerotrustdata/ztd/internal/services/engine"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func wrapWithJSONFlag(sub *cobra.Command) *cobra.Command {
	root := &cobra.Command{Use: "ztd"}
	root.PersistentFlags().Bool("json", false, "")
	root.AddCommand(sub)
	return root
}

func TestEngineCLI_ValidatePolicyKeygenAndVerifyLog(t *testing.T) {
	dir := testutil.TempDir(t)

	// 1. validate-policy succeeds on a valid policy and returns JSON digest.
	policyPath := filepath.Join(dir, "policy.yaml")
	require.NoError(t, os.WriteFile(policyPath, []byte(`
version: ztd-engine-policy-v1
tools:
  read_file:
    args:
      path: {pattern: "^/workspace/[a-z]+$"}
deny_patterns:
  - "\\.\\./"
`), constants.PermFilePrivate))

	var out bytes.Buffer
	root := wrapWithJSONFlag(Cmd())
	root.SetOut(&out)
	root.SetArgs([]string{"engine", "validate-policy", policyPath, "--json"})
	require.NoError(t, root.Execute())

	var polRes validatePolicyResult
	require.NoError(t, json.Unmarshal(out.Bytes(), &polRes))
	assert.True(t, polRes.Valid)
	assert.Equal(t, eng.PolicyVersion, polRes.Version)
	assert.Len(t, polRes.DigestSHA256, 64)
	assert.Equal(t, []string{"read_file"}, polRes.AllowedTools)
	assert.Equal(t, 1, polRes.DenyPatternCount)

	// 1b. validate-pack validates the reference DevOps Domain Policy Pack.
	packPath := filepath.Join("..", "..", "..", "..", "examples", "domain-packs", "devops", "pack.yaml")
	out.Reset()
	root = wrapWithJSONFlag(Cmd())
	root.SetOut(&out)
	root.SetArgs([]string{"engine", "validate-pack", packPath, "--json"})
	require.NoError(t, root.Execute())

	var packRes validatePackResult
	require.NoError(t, json.Unmarshal(out.Bytes(), &packRes))
	assert.True(t, packRes.Valid)
	assert.Equal(t, governance.DomainPackVersion, packRes.Version)
	assert.Equal(t, "ztd-devops-reference", packRes.Name)
	assert.Len(t, packRes.PackDigestSHA256, 64)
	assert.Len(t, packRes.PolicyBundleDigest, 64)
	assert.Len(t, packRes.EnginePolicyDigest, 64)

	// 2. keygen creates a key and refuses to overwrite it.
	keyPath := filepath.Join(dir, "signing.key")
	out.Reset()
	root = wrapWithJSONFlag(Cmd())
	root.SetOut(&out)
	root.SetArgs([]string{"engine", "keygen", keyPath, "--json"})
	require.NoError(t, root.Execute())

	var kgRes keygenResult
	require.NoError(t, json.Unmarshal(out.Bytes(), &kgRes))
	assert.Equal(t, keyPath, kgRes.KeyPath)
	assert.NotEmpty(t, kgRes.PublicKey)

	root = wrapWithJSONFlag(Cmd())
	root.SetArgs([]string{"engine", "keygen", keyPath})
	err := root.Execute()
	require.ErrorIs(t, err, constants.ErrEngineSigningKey)

	// 3. Build a signed decision log and verify with base64 and OpenSSH keys.
	signer, err := eng.LoadSigner(keyPath)
	require.NoError(t, err)
	logPath := filepath.Join(dir, "decisions.jsonl")
	ledger, err := eng.OpenLedger(logPath)
	require.NoError(t, err)
	reqBody := []byte(`{"version":"1","nonce":"abc","tool_call":{"function":{"name":"read_file"}}}`)
	sum := sha256.Sum256(reqBody)
	d := signer.Sign(sum[:], eng.Decision{Decision: eng.DecisionAllow})
	_, err = ledger.Append(reqBody, d, nil)
	require.NoError(t, err)
	require.NoError(t, ledger.Close())

	out.Reset()
	root = wrapWithJSONFlag(Cmd())
	root.SetOut(&out)
	root.SetArgs([]string{"engine", "verify-log", logPath, "--public-key", kgRes.PublicKey, "--json"})
	require.NoError(t, root.Execute())

	var verRes verifyLogResult
	require.NoError(t, json.Unmarshal(out.Bytes(), &verRes))
	assert.True(t, verRes.Valid)
	assert.EqualValues(t, 1, verRes.Records)
	assert.True(t, verRes.SignaturesVerified)

	// Verify with OpenSSH ssh-ed25519 formatted public key.
	sshPub, err := ssh.NewPublicKey(signer.PublicKeyBytes())
	require.NoError(t, err)
	out.Reset()
	root = wrapWithJSONFlag(Cmd())
	root.SetOut(&out)
	root.SetArgs([]string{"engine", "verify-log", logPath, "--public-key", string(ssh.MarshalAuthorizedKey(sshPub))})
	require.NoError(t, root.Execute())
	assert.Contains(t, out.String(), "hash chain and signatures verified")

	// Tampered log fails verification.
	require.NoError(t, os.WriteFile(logPath, []byte(`{"seq":1,"prev":"bad","hash":"bad"}`+"\n"), constants.PermFilePrivate))
	root = wrapWithJSONFlag(Cmd())
	root.SetArgs([]string{"engine", "verify-log", logPath})
	err = root.Execute()
	require.ErrorIs(t, err, constants.ErrEngineLedgerBroken)
}

func TestEngineCLI_ServeRejectsNonLoopback(t *testing.T) {
	dir := testutil.TempDir(t)
	policyPath := filepath.Join(dir, "policy.yaml")
	modelPath := filepath.Join(dir, "model.gguf")

	// Non-loopback --listen fails closed before model loading.
	root := wrapWithJSONFlag(Cmd())
	root.SetArgs([]string{"engine", "serve", "--model", modelPath, "--policy", policyPath, "--listen", "0.0.0.0:8088"})
	err := root.Execute()
	require.ErrorIs(t, err, constants.ErrEngineListenAddress)
}

func TestEngineCLI_ServeValidatesPromptCacheAndKVFlags(t *testing.T) {
	dir := testutil.TempDir(t)
	policyPath := filepath.Join(dir, "policy.yaml")
	modelPath := filepath.Join(dir, "model.gguf")
	cacheDir := filepath.Join(dir, "kvcache")

	cases := map[string][]string{
		"zero prompt-cache-max-gb":          {"--prompt-cache-dir", cacheDir, "--prompt-cache-max-gb", "0"},
		"zero prompt-cache-min-tokens":      {"--prompt-cache-dir", cacheDir, "--prompt-cache-min-tokens", "0"},
		"negative prompt-cache-ram-gb":      {"--prompt-cache-ram-gb", "-1"},
		"zero kv-slots":                     {"--kv-slots", "0"},
		"excessive kv-slots":                {"--kv-slots", "128"},
		"invalid flash-attn":                {"--flash-attn", "maybe"},
		"invalid cache-type-k":              {"--cache-type-k", "int2"},
		"invalid cache-type-v":              {"--cache-type-v", "fp8"},
		"quantized cache-type-v without fa": {"--cache-type-v", "q8_0", "--flash-attn", "off"},
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			root := wrapWithJSONFlag(Cmd())
			args := append([]string{"engine", "serve", "--model", modelPath, "--policy", policyPath}, extra...)
			root.SetArgs(args)
			err := root.Execute()
			require.ErrorIs(t, err, constants.ErrEnginePromptCacheConfig)
		})
	}

	t.Run("reasoning-budget-tokens below -1", func(t *testing.T) {
		root := wrapWithJSONFlag(Cmd())
		root.SetArgs([]string{"engine", "serve", "--model", modelPath, "--policy", policyPath, "--reasoning-budget-tokens", "-2"})
		err := root.Execute()
		require.ErrorIs(t, err, constants.ErrEngineRequestInvalid)
	})

	if math.MaxInt > math.MaxInt32 {
		t.Run("reasoning-budget-tokens exceeds int32", func(t *testing.T) {
			root := wrapWithJSONFlag(Cmd())
			over := strconv.FormatInt(int64(math.MaxInt32)+1, 10)
			root.SetArgs([]string{"engine", "serve", "--model", modelPath, "--policy", policyPath, "--reasoning-budget-tokens", over})
			err := root.Execute()
			require.ErrorIs(t, err, constants.ErrEngineRequestInvalid)
		})
	}
}
