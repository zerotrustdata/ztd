// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package ssh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sshlib "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestBuildAuthMethods(t *testing.T) {
	t.Run("empty host config", func(t *testing.T) {
		r := HostConfig{}
		methods, err := BuildAuthMethods(r, "", "")
		require.NoError(t, err)
		assert.Empty(t, methods)
	})

	t.Run("non-existent key file", func(t *testing.T) {
		r := HostConfig{KeyFiles: []string{"/nonexistent/key"}}
		_, err := BuildAuthMethods(r, "", "")
		require.Error(t, err)
	})

	t.Run("invalid key file content", func(t *testing.T) {
		dir := testutil.TempDir(t)
		keyPath := filepath.Join(dir, "invalid_key")
		require.NoError(t, os.WriteFile(keyPath, []byte("not a valid key"), 0600))

		r := HostConfig{KeyFiles: []string{keyPath}}
		_, err := BuildAuthMethods(r, "", "")
		require.Error(t, err)
	})

	t.Run("invalid SSH agent socket", func(t *testing.T) {
		r := HostConfig{}
		_, err := BuildAuthMethods(r, "/nonexistent/agent.sock", "")
		require.Error(t, err)
	})

	t.Run("empty key file", func(t *testing.T) {
		dir := testutil.TempDir(t)
		keyPath := filepath.Join(dir, "empty_key")
		require.NoError(t, os.WriteFile(keyPath, []byte(""), 0600))

		r := HostConfig{KeyFiles: []string{keyPath}}
		_, err := BuildAuthMethods(r, "", "")
		require.Error(t, err)
	})

	t.Run("encrypted key without agent fails with passphrase missing", func(t *testing.T) {
		dir := testutil.TempDir(t)
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		keyPath := writeEncryptedTestKey(t, dir, "id_ed25519", priv, "secret-passphrase")

		r := HostConfig{KeyFiles: []string{keyPath}}
		_, err = BuildAuthMethods(r, "", "")
		require.Error(t, err)
		var passErr *sshlib.PassphraseMissingError
		assert.ErrorAs(t, err, &passErr)
	})

	t.Run("encrypted key with empty agent fails with passphrase missing", func(t *testing.T) {
		dir := testutil.TempDir(t)
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		keyPath := writeEncryptedTestKey(t, dir, "id_ed25519", priv, "secret-passphrase")
		agentSock := startTestSSHAgent(t, dir, agent.NewKeyring())

		r := HostConfig{KeyFiles: []string{keyPath}}
		_, err = BuildAuthMethods(r, agentSock, "")
		require.Error(t, err)
		var passErr *sshlib.PassphraseMissingError
		assert.ErrorAs(t, err, &passErr)
	})

	t.Run("empty agent with no key files returns empty methods", func(t *testing.T) {
		dir := testutil.TempDir(t)
		agentSock := startTestSSHAgent(t, dir, agent.NewKeyring())

		methods, err := BuildAuthMethods(HostConfig{}, agentSock, "")
		require.NoError(t, err)
		assert.Empty(t, methods)
	})

	t.Run("agent authenticates DialSSH when key file is passphrase protected", func(t *testing.T) {
		dir := testutil.TempDir(t)
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		keyPath := writeEncryptedTestKey(t, dir, "id_ed25519", priv, "secret-passphrase")

		keyring := agent.NewKeyring()
		require.NoError(t, keyring.Add(agent.AddedKey{PrivateKey: priv}))
		agentSock := startTestSSHAgent(t, dir, keyring)

		sshPub, err := sshlib.NewPublicKey(pub)
		require.NoError(t, err)
		addr := startPubKeyTestSSHServer(t, newTestSigner(t), sshPub)

		methods, err := BuildAuthMethods(HostConfig{KeyFiles: []string{keyPath}}, agentSock, "")
		require.NoError(t, err)
		require.NotEmpty(t, methods)

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		client, err := DialSSH(ctx, HostConfig{Hostname: "127.0.0.1"}, &sshlib.ClientConfig{
			User:            "testuser",
			Auth:            methods,
			HostKeyCallback: sshlib.InsecureIgnoreHostKey(),
			Timeout:         5 * time.Second,
		}, addr)
		require.NoError(t, err)
		require.NoError(t, client.Close())
	})
}

func writeEncryptedTestKey(t *testing.T, dir, name string, priv ed25519.PrivateKey, passphrase string) string {
	t.Helper()
	block, err := sshlib.MarshalPrivateKeyWithPassphrase(priv, "", []byte(passphrase))
	require.NoError(t, err)
	keyPath := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(keyPath, pem.EncodeToMemory(block), 0o600))
	return keyPath
}

func startTestSSHAgent(t *testing.T, dir string, keyring agent.Agent) string {
	t.Helper()
	sockPath := filepath.Join(dir, "agent.sock")
	l, err := net.Listen("unix", sockPath)
	require.NoError(t, err)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer c.Close()
				err := agent.ServeAgent(keyring, c)
				if err != nil && !errors.Is(err, io.EOF) {
					return
				}
			}(conn)
		}
	}()

	t.Cleanup(func() {
		_ = l.Close()
		wg.Wait()
	})
	return sockPath
}

func startPubKeyTestSSHServer(t *testing.T, hostSigner sshlib.Signer, allowed sshlib.PublicKey) string {
	t.Helper()
	allowedBytes := allowed.Marshal()
	cfg := &sshlib.ServerConfig{
		PublicKeyCallback: func(_ sshlib.ConnMetadata, key sshlib.PublicKey) (*sshlib.Permissions, error) {
			if bytes.Equal(key.Marshal(), allowedBytes) {
				return &sshlib.Permissions{}, nil
			}
			return nil, errors.New("unauthorized public key")
		},
	}
	cfg.AddHostKey(hostSigner)

	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				sConn, chans, reqs, err := sshlib.NewServerConn(c, cfg)
				if err != nil {
					_ = c.Close()
					return
				}
				defer sConn.Close()
				go sshlib.DiscardRequests(reqs)
				for ch := range chans {
					_ = ch.Reject(sshlib.Prohibited, "sessions not supported")
				}
			}(conn)
		}
	}()

	t.Cleanup(func() {
		_ = l.Close()
		wg.Wait()
	})
	return l.Addr().String()
}
