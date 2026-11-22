// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package operatordeploy

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/pkg/sftp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sshlib "golang.org/x/crypto/ssh"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

// deployAgentExitStatus is the exit status the test SSH server returns for
// every exec request, standing in for a deploy-host agent that fails on the
// remote host.
const deployAgentExitStatus = 3

// exitStatusSSHServer serves SSH on a loopback listener. It answers every exec
// request with deployAgentExitStatus and serves the sftp subsystem rooted at
// sftpRoot.
type exitStatusSSHServer struct {
	addr    string
	hostKey sshlib.PublicKey
}

func startExitStatusSSHServer(t *testing.T, sftpRoot string) exitStatusSSHServer {
	t.Helper()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := sshlib.NewSignerFromKey(privateKey)
	require.NoError(t, err)
	config := &sshlib.ServerConfig{NoClientAuth: true}
	config.AddHostKey(signer)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	var wg sync.WaitGroup
	t.Cleanup(func() {
		_ = listener.Close()
		wg.Wait()
	})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				serveExitStatusConn(conn, config, sftpRoot)
			}()
		}
	}()
	return exitStatusSSHServer{addr: listener.Addr().String(), hostKey: signer.PublicKey()}
}

func serveExitStatusConn(conn net.Conn, config *sshlib.ServerConfig, sftpRoot string) {
	serverConn, channels, requests, err := sshlib.NewServerConn(conn, config)
	if err != nil {
		_ = conn.Close()
		return
	}
	defer serverConn.Close()
	go sshlib.DiscardRequests(requests)
	var sessions sync.WaitGroup
	defer sessions.Wait()
	for newChannel := range channels {
		if newChannel.ChannelType() != "session" {
			_ = newChannel.Reject(sshlib.UnknownChannelType, "session only")
			continue
		}
		channel, channelRequests, err := newChannel.Accept()
		if err != nil {
			return
		}
		sessions.Add(1)
		go func() {
			defer sessions.Done()
			serveExitStatusSession(channel, channelRequests, sftpRoot)
		}()
	}
}

func serveExitStatusSession(channel sshlib.Channel, requests <-chan *sshlib.Request, sftpRoot string) {
	defer channel.Close()
	for req := range requests {
		switch req.Type {
		case "exec":
			_ = req.Reply(true, nil)
			_, _ = channel.SendRequest("exit-status", false, sshlib.Marshal(struct{ Status uint32 }{deployAgentExitStatus}))
			return
		case "subsystem":
			_ = req.Reply(true, nil)
			server, err := sftp.NewServer(channel, sftp.WithServerWorkingDirectory(sftpRoot))
			if err != nil {
				return
			}
			_ = server.Serve()
			return
		default:
			_ = req.Reply(false, nil)
		}
	}
}

// newWSLDeployClient dials the test server and returns a deploy client that
// treats the host as WSL with workingDir as its Windows working directory.
func newWSLDeployClient(t *testing.T, server exitStatusSSHServer, workingDir string) *sshRemoteDeployClient {
	t.Helper()
	client, err := sshlib.Dial("tcp", server.addr, &sshlib.ClientConfig{
		User:            "deploy",
		HostKeyCallback: sshlib.FixedHostKey(server.hostKey),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	sftpClient, err := sftp.NewClient(client)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sftpClient.Close() })
	return &sshRemoteDeployClient{
		client:     client,
		sftpClient: sftpClient,
		host:       "wsl-host",
		isWSL:      true,
		workingDir: workingDir,
		agentPath:  "/opt/ztd/bin/ztd",
	}
}

// A WSL deploy-host failure wraps ErrWSLUnavailable beside the SSH cause, so a
// caller can still inspect the remote agent's exit status.
func TestSSHRemoteDeployClient_WSLAgentFailureKeepsTheSSHCause(t *testing.T) {
	root := testutil.TempDir(t)
	server := startExitStatusSSHServer(t, root)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	t.Run("deploy-host agent call", func(t *testing.T) {
		deployClient := newWSLDeployClient(t, server, root)

		_, err := deployClient.ExecuteAgent(ctx, models.DeployHostRequest{Action: models.DeployHostActionInstall})
		require.ErrorIs(t, err, constants.ErrWSLUnavailable)
		var exitErr *sshlib.ExitError
		require.ErrorAs(t, err, &exitErr, "the remote agent's exit status stays inspectable")
		assert.Equal(t, deployAgentExitStatus, exitErr.ExitStatus())
	})

	t.Run("WSL bootstrap after the staging upload", func(t *testing.T) {
		deployClient := newWSLDeployClient(t, server, root)
		source := filepath.Join(testutil.TempDir(t), constants.BinaryImageName)
		require.NoError(t, os.WriteFile(source, []byte("ztd"), constants.PermFileExecutable))

		_, err := deployClient.UploadBinary(ctx, source, "/opt/ztd")
		require.ErrorIs(t, err, constants.ErrWSLUnavailable)
		var exitErr *sshlib.ExitError
		require.ErrorAs(t, err, &exitErr, "the bootstrap agent's exit status stays inspectable")
		assert.Equal(t, deployAgentExitStatus, exitErr.ExitStatus())
	})
}
