// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestSignerCreateAndLoad_RefusesOverwriteAndParsesPublicKeys(t *testing.T) {
	dir := testutil.TempDir(t)
	keyPath := filepath.Join(dir, "engine-ed25519.key")

	_, err := LoadSigner(keyPath)
	require.ErrorIs(t, err, constants.ErrEngineSigningKey)
	require.ErrorIs(t, err, os.ErrNotExist)

	created, err := CreateSignerFile(keyPath)
	require.NoError(t, err)

	// Atomic O_EXCL prevents overwriting an existing key.
	_, err = CreateSignerFile(keyPath)
	require.ErrorIs(t, err, constants.ErrEngineSigningKey)
	require.ErrorIs(t, err, os.ErrExist)

	loaded, err := LoadSigner(keyPath)
	require.NoError(t, err)
	assert.Equal(t, created.PublicKey(), loaded.PublicKey())

	// Base64 public key parsing.
	pubB64, err := ParsePublicKey(created.PublicKey())
	require.NoError(t, err)
	assert.True(t, pubB64.Equal(created.PublicKeyBytes()))

	// OpenSSH ssh-ed25519 public key parsing.
	sshPub, err := ssh.NewPublicKey(created.PublicKeyBytes())
	require.NoError(t, err)
	pubSSH, err := ParsePublicKey(string(ssh.MarshalAuthorizedKey(sshPub)))
	require.NoError(t, err)
	assert.True(t, pubSSH.Equal(created.PublicKeyBytes()))

	for _, bad := range []string{"", "not-base64!", base64.StdEncoding.EncodeToString([]byte("short")), "ssh-ed25519 garbage"} {
		_, err := ParsePublicKey(bad)
		assert.ErrorIs(t, err, constants.ErrEngineSigningKey, bad)
	}
}

func TestVerifyDecision_DetectsForgeryReplayAndTampering(t *testing.T) {
	signer, err := GenerateSigner()
	require.NoError(t, err)
	otherSigner, err := GenerateSigner()
	require.NoError(t, err)

	req1 := sha256.Sum256([]byte(`{"nonce":"1","tool":"read_file"}`))
	req2 := sha256.Sum256([]byte(`{"nonce":"2","tool":"read_file"}`))

	signedAllow := signer.Sign(req1[:], Decision{Decision: DecisionAllow})
	require.NoError(t, VerifyDecision(signer.PublicKeyBytes(), req1[:], signedAllow))

	// Wrong key fails.
	require.ErrorIs(t, VerifyDecision(otherSigner.PublicKeyBytes(), req1[:], signedAllow), constants.ErrEngineSignatureInvalid)
	// Replay onto another request hash fails.
	require.ErrorIs(t, VerifyDecision(signer.PublicKeyBytes(), req2[:], signedAllow), constants.ErrEngineSignatureInvalid)
	// Unsigned fails.
	require.ErrorIs(t, VerifyDecision(signer.PublicKeyBytes(), req1[:], Decision{Decision: DecisionAllow}), constants.ErrEngineSignatureInvalid)
	// Altered decision (deny -> allow) fails.
	signedDeny := signer.Sign(req1[:], Decision{Decision: DecisionDeny, Reason: "blocked"})
	altered := signedDeny
	altered.Decision = DecisionAllow
	require.ErrorIs(t, VerifyDecision(signer.PublicKeyBytes(), req1[:], altered), constants.ErrEngineSignatureInvalid)
	// Altered reason fails.
	alteredReason := signedDeny
	alteredReason.Reason = "different"
	require.ErrorIs(t, VerifyDecision(signer.PublicKeyBytes(), req1[:], alteredReason), constants.ErrEngineSignatureInvalid)
	// Unknown decision fails.
	require.ErrorIs(t, VerifyDecision(signer.PublicKeyBytes(), req1[:], Decision{Decision: "maybe", Signature: signedAllow.Signature}), constants.ErrEngineSignatureInvalid)
}

func TestLedger_ResumesChainAndDetectsAllTampering(t *testing.T) {
	dir := testutil.TempDir(t)
	path := filepath.Join(dir, "decisions.jsonl")
	signer, err := GenerateSigner()
	require.NoError(t, err)

	appendOne := func(l *Ledger, body string, decision, reason string) {
		t.Helper()
		sum := sha256.Sum256([]byte(body))
		d := signer.Sign(sum[:], Decision{Decision: decision, Reason: reason})
		_, err := l.Append([]byte(body), d, nil)
		require.NoError(t, err)
	}

	l, err := OpenLedger(path)
	require.NoError(t, err)
	appendOne(l, `{"nonce":"1","tool":"read_file"}`, DecisionAllow, "")
	appendOne(l, `{"nonce":"2","tool":"run_shell"}`, DecisionDeny, "not allowed")
	require.NoError(t, l.Close())

	// Reopen resumes sequence and prev hash cleanly.
	l, err = OpenLedger(path)
	require.NoError(t, err)
	appendOne(l, `{"nonce":"3","tool":"web_fetch"}`, DecisionAllow, "")
	appendOne(l, `{"nonce":"4","tool":"send_email"}`, DecisionDeny, "tainted")
	require.NoError(t, l.Close())

	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	n, err := VerifyLog(bytes.NewReader(raw), signer.PublicKeyBytes())
	require.NoError(t, err)
	assert.EqualValues(t, 4, n)

	lines := strings.SplitAfter(string(raw), "\n")
	lines = lines[:len(lines)-1]

	rewrite := func(i int, fn func(*Record)) string {
		var r Record
		require.NoError(t, json.Unmarshal([]byte(lines[i]), &r))
		fn(&r)
		b, err := json.Marshal(r)
		require.NoError(t, err)
		out := append([]string(nil), lines...)
		out[i] = string(b) + "\n"
		return strings.Join(out, "")
	}

	cases := []struct {
		name string
		log  string
	}{
		{"edited decision", rewrite(1, func(r *Record) { r.Decision = DecisionAllow })},
		{"edited and rehashed breaks next prev", rewrite(1, func(r *Record) {
			r.Decision = DecisionAllow
			r.Hash, _ = r.computeHash()
		})},
		{"blank line injected", lines[0] + "\n" + strings.Join(lines[1:], "")},
		{"removed record", lines[0] + strings.Join(lines[2:], "")},
		{"reordered records", lines[1] + lines[0] + strings.Join(lines[2:], "")},
		{"truncated line", strings.Join(lines[:3], "") + lines[3][:20]},
		{"trailing garbage", strings.Join(lines, "") + "not json\n"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := VerifyLog(strings.NewReader(tc.log), nil)
			require.ErrorIs(t, err, constants.ErrEngineLedgerBroken)

			tamperedPath := filepath.Join(testutil.TempDir(t), "tampered.jsonl")
			require.NoError(t, os.WriteFile(tamperedPath, []byte(tc.log), constants.PermFilePrivate))
			_, err = OpenLedger(tamperedPath)
			require.ErrorIs(t, err, constants.ErrEngineLedgerBroken)
		})
	}
}

func TestLedger_RefusesSymlinkAndFailsClosedAfterClose(t *testing.T) {
	dir := testutil.TempDir(t)
	target := filepath.Join(dir, "real.jsonl")
	require.NoError(t, os.WriteFile(target, nil, constants.PermFilePrivate))
	link := filepath.Join(dir, "link.jsonl")
	testutil.Symlink(t, target, link)

	_, err := OpenLedger(link)
	require.ErrorIs(t, err, constants.ErrEngineLedgerBroken)

	l, err := OpenLedger(filepath.Join(dir, "closed.jsonl"))
	require.NoError(t, err)
	require.NoError(t, l.Close())
	// Idempotent close.
	require.NoError(t, l.Close())
	// Append after close fails closed.
	_, err = l.Append([]byte(`{"nonce":"1"}`), Decision{Decision: DecisionAllow}, nil)
	require.ErrorIs(t, err, os.ErrClosed)
}
