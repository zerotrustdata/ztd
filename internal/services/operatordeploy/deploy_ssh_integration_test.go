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
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sshlib "golang.org/x/crypto/ssh"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/fs"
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

type deployAgentSSHServer struct {
	addr     string
	hostKey  sshlib.PublicKey
	mu       sync.Mutex
	commands []string
}

func (s *deployAgentSSHServer) recordedCommands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.commands...)
}

func startDeployAgentSSHServer(t *testing.T, sftpRoot string) *deployAgentSSHServer {
	t.Helper()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := sshlib.NewSignerFromKey(privateKey)
	require.NoError(t, err)
	config := &sshlib.ServerConfig{NoClientAuth: true}
	config.AddHostKey(signer)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	srv := &deployAgentSSHServer{
		addr:    listener.Addr().String(),
		hostKey: signer.PublicKey(),
	}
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
				srv.serveConn(conn, config, sftpRoot)
			}()
		}
	}()
	return srv
}

func (s *deployAgentSSHServer) serveConn(conn net.Conn, config *sshlib.ServerConfig, sftpRoot string) {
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
			s.serveSession(channel, channelRequests, sftpRoot)
		}()
	}
}

func (s *deployAgentSSHServer) serveSession(channel sshlib.Channel, requests <-chan *sshlib.Request, sftpRoot string) {
	defer channel.Close()
	for req := range requests {
		switch req.Type {
		case "subsystem":
			var payload struct{ Subsystem string }
			if err := sshlib.Unmarshal(req.Payload, &payload); err != nil || payload.Subsystem != "sftp" {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				return
			}
			_ = req.Reply(true, nil)
			server, err := sftp.NewServer(channel, sftp.WithServerWorkingDirectory(sftpRoot))
			if err == nil {
				_ = server.Serve()
			}
			return

		case "exec":
			var payload struct{ Command string }
			if err := sshlib.Unmarshal(req.Payload, &payload); err != nil {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				return
			}
			_ = req.Reply(true, nil)
			stdin, _ := io.ReadAll(channel)
			s.mu.Lock()
			s.commands = append(s.commands, payload.Command)
			s.mu.Unlock()

			status := runDeployHostAgentExec(payload.Command, stdin, channel, channel.Stderr())
			_, _ = channel.SendRequest("exit-status", false, sshlib.Marshal(struct{ Status uint32 }{status}))
			return

		default:
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}
}

func runDeployHostAgentExec(command string, stdin []byte, stdout, stderr io.Writer) uint32 {
	if !strings.HasSuffix(command, " operator deploy-host") {
		_, _ = io.WriteString(stderr, "unexpected command: "+command)
		return 127
	}
	var deployReq models.DeployHostRequest
	if err := json.Unmarshal(stdin, &deployReq); err != nil {
		_, _ = io.WriteString(stderr, "decode deploy-host request: "+err.Error())
		return 1
	}
	resp, err := ExecuteDeployHost(context.Background(), deployReq, fs.NewRuntimeFileService, ExecuteDeployHostPreflight)
	if err != nil {
		_, _ = io.WriteString(stderr, err.Error())
		return 1
	}
	resp.Success = true
	if err := json.NewEncoder(stdout).Encode(resp); err != nil {
		_, _ = io.WriteString(stderr, "encode deploy-host response: "+err.Error())
		return 1
	}
	return 0
}

func TestSSHRemoteDeployClient_NonWSLUploadAndAgentLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX SSH+SFTP deploy transport needs a Unix host; Windows targets use the WSL bootstrap")
	}

	root := testutil.TempDir(t)
	srv := startDeployAgentSSHServer(t, root)

	client, err := sshlib.Dial("tcp", srv.addr, &sshlib.ClientConfig{
		User:            "deploy",
		HostKeyCallback: sshlib.FixedHostKey(srv.hostKey),
		Timeout:         5 * time.Second,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })

	deployClient, err := newSSHRemoteDeployClient(client, "app-03", nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = deployClient.Close() })
	assert.False(t, deployClient.IsWSL())

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)

	srcContent := []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" > started.args\n")
	srcPath := filepath.Join(testutil.TempDir(t), constants.BinaryImageName)
	require.NoError(t, os.WriteFile(srcPath, srcContent, constants.PermFilePrivate))

	remoteDir := filepath.Join(root, "remote")
	binDir, err := deployClient.UploadBinary(ctx, srcPath, remoteDir)
	require.NoError(t, err)
	assert.Equal(t, path.Join(remoteDir, constants.DeployBinDirname), binDir)

	uploadedBin := filepath.Join(binDir, constants.BinaryImageName)
	uploadedData, err := os.ReadFile(uploadedBin)
	require.NoError(t, err)
	assert.Equal(t, srcContent, uploadedData)

	uploadedInfo, err := os.Stat(uploadedBin)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(constants.PermFileExecutable), uploadedInfo.Mode().Perm())

	_, err = os.Stat(filepath.Join(binDir, "ztd.new"))
	assert.True(t, os.IsNotExist(err), "staging file should be renamed away")

	opDir := filepath.Join(remoteDir, "op-00001")
	prepResp, err := deployClient.ExecuteAgent(ctx, models.DeployHostRequest{
		Action: models.DeployHostActionPrepare,
		Dirs:   []string{opDir},
	})
	require.NoError(t, err)
	require.True(t, prepResp.Success)
	require.Len(t, prepResp.ResolvedDirs, 1)
	resolvedOpDir := prepResp.ResolvedDirs[0]
	resolvedInfo, err := os.Stat(resolvedOpDir)
	require.NoError(t, err)
	assert.True(t, resolvedInfo.IsDir())

	linkResp, err := deployClient.ExecuteAgent(ctx, models.DeployHostRequest{
		Action:    models.DeployHostActionLink,
		BinaryDir: binDir,
		DestDir:   resolvedOpDir,
		Binary:    constants.BinaryImageName,
	})
	require.NoError(t, err)
	assert.True(t, linkResp.Success)

	linkedBin := filepath.Join(resolvedOpDir, constants.BinaryImageName)
	linkedData, err := os.ReadFile(linkedBin)
	require.NoError(t, err)
	assert.Equal(t, srcContent, linkedData)

	startResp, err := deployClient.ExecuteAgent(ctx, models.DeployHostRequest{
		Action:     models.DeployHostActionStart,
		WorkingDir: resolvedOpDir,
		Binary:     constants.BinaryImageName,
		Args:       []string{"--endpoint", "127.0.0.1:8443"},
	})
	require.NoError(t, err)
	assert.True(t, startResp.Success)
	assert.Greater(t, startResp.PID, 0)

	pidBytes, err := os.ReadFile(filepath.Join(resolvedOpDir, constants.OperatorPIDFilename))
	require.NoError(t, err)
	assert.Equal(t, fmt.Sprintf("%d\n", startResp.PID), string(pidBytes))

	argsFile := filepath.Join(resolvedOpDir, "started.args")
	require.Eventually(t, func() bool {
		data, readErr := os.ReadFile(argsFile)
		if readErr != nil {
			return false
		}
		return strings.Contains(string(data), "operator start --endpoint 127.0.0.1:8443 --working-dir "+resolvedOpDir)
	}, 5*time.Second, 25*time.Millisecond)

	expectedExec := path.Join(binDir, constants.BinaryImageName) + " operator deploy-host"
	assert.Equal(t, []string{expectedExec, expectedExec, expectedExec}, srv.recordedCommands())
}

func TestResolveRemoteHostConfig_DefaultUsernameFallback(t *testing.T) {
	dir := testutil.TempDir(t)
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)

	sshDir := filepath.Join(dir, constants.SshDirname)
	require.NoError(t, os.MkdirAll(sshDir, 0700))

	t.Run("populates currentSSHUsername when host block omits User", func(t *testing.T) {
		cfg := `
Host app-03
    HostName 10.0.1.3
`
		require.NoError(t, os.WriteFile(filepath.Join(sshDir, constants.SshConfigBasename), []byte(cfg), 0600))

		r, err := resolveRemoteHostConfig("app-03", 0, "")
		require.NoError(t, err)
		wantUser := currentSSHUsername()
		require.NotEmpty(t, wantUser)
		assert.Equal(t, "10.0.1.3", r.Hostname)
		assert.Equal(t, "22", r.Port)
		assert.Equal(t, wantUser, r.User)
	})

	t.Run("inherits User from wildcard block before falling back", func(t *testing.T) {
		cfg := `
Host app-03
    HostName 10.0.1.3

Host *
    User wildcarduser
`
		require.NoError(t, os.WriteFile(filepath.Join(sshDir, constants.SshConfigBasename), []byte(cfg), 0600))

		r, err := resolveRemoteHostConfig("app-03", 2222, "")
		require.NoError(t, err)
		assert.Equal(t, "10.0.1.3", r.Hostname)
		assert.Equal(t, "2222", r.Port)
		assert.Equal(t, "wildcarduser", r.User)
	})
}
