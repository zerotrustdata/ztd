// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build linux

package auth

import (
	"bufio"
	"context"
	"crypto"
	"crypto/mldsa"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/vault"
)

const (
	cliKeyAgentIOTimeout    = 5 * time.Second
	cliKeyAgentStartTimeout = 3 * time.Second
	cliKeyAgentPollInterval = 25 * time.Millisecond
)

// CLIAgentSocketPath returns the owner-only Unix socket path for this runtime's
// in-memory CLI identity session agent. When XDG_RUNTIME_DIR is set (tmpfs in
// RAM on Linux), the socket lives under $XDG_RUNTIME_DIR/ztd/; otherwise it
// falls back to .ztd/pids/cli-agent.sock.
func CLIAgentSocketPath(fileSvc fs.RuntimeFileService) (string, error) {
	runtimeID := runtimeIdentityID(fileSvc)
	if xdg := os.Getenv(string(constants.EnvVar.XDGRuntimeDir)); xdg != "" && filepath.IsAbs(xdg) {
		if info, err := os.Lstat(xdg); err == nil && info.IsDir() {
			if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) == os.Geteuid() && info.Mode().Perm()&0o077 == 0 {
				dir := filepath.Join(xdg, constants.CLIAgentRuntimeSubdir)
				sock := filepath.Join(dir, "cli-agent-"+runtimeID+".sock")
				if len(sock) <= constants.UnixSocketPathMax {
					return sock, nil
				}
			}
		}
	}
	sock := fileSvc.Resolve(filepath.Join(constants.PidDirname, constants.CLIAgentSocketFilename))
	if len(sock) > constants.UnixSocketPathMax {
		return "", fmt.Errorf("%w: socket path %q exceeds %d bytes", constants.ErrCLIKeyAgentUnavailable, sock, constants.UnixSocketPathMax)
	}
	return sock, nil
}

// ServeCLIKeyAgent runs the in-memory CLI identity session agent on sockPath.
// The private key seed lives strictly in process memory, is zeroed on delete,
// expiry, or context cancellation, and never leaves this process.
func ServeCLIKeyAgent(ctx context.Context, sockPath string) error {
	if sockPath == "" {
		return fmt.Errorf("cli key agent: %w: socket path", constants.ErrMissingRequiredField)
	}
	if len(sockPath) > constants.UnixSocketPathMax {
		return fmt.Errorf("%w: socket path exceeds %d bytes", constants.ErrCLIKeyAgentUnavailable, constants.UnixSocketPathMax)
	}
	if err := os.MkdirAll(filepath.Dir(sockPath), constants.PermDirPrivate); err != nil {
		return fmt.Errorf("cli key agent: create socket dir: %w", err)
	}
	if err := os.Chmod(filepath.Dir(sockPath), constants.PermDirPrivate); err != nil {
		return fmt.Errorf("cli key agent: chmod socket dir: %w", err)
	}

	// If another live agent already owns this socket, refuse to clobber it.
	// If another UID owns the socket, fail closed rather than removing it (INV-CODE-04).
	if resp, err := newCLIKeyAgentClient(sockPath, dialCLIKeyAgentSocket).send(cliAgentRequest{Op: cliAgentOpPing}); err == nil && resp.OK {
		return nil
	} else if errors.Is(err, constants.ErrCLIKeyAgentUntrusted) {
		return err
	}
	if fi, err := os.Lstat(sockPath); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return fmt.Errorf("%w: refuse to remove non-socket path %s", constants.ErrCLIKeyAgentUntrusted, sockPath)
		}
		_ = os.Remove(sockPath)
	}

	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: sockPath, Net: "unix"})
	if err != nil {
		return fmt.Errorf("cli key agent: listen %s: %w", sockPath, err)
	}
	if err := os.Chmod(sockPath, constants.PermFilePrivate); err != nil {
		_ = listener.Close()
		_ = os.Remove(sockPath)
		return fmt.Errorf("cli key agent: chmod socket: %w", err)
	}

	srvCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	srv := &cliKeyAgentServer{
		sockPath: sockPath,
		listener: listener,
		cancel:   cancel,
	}
	defer func() {
		srv.clearKey()
		_ = listener.Close()
		_ = os.Remove(sockPath)
	}()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-srvCtx.Done()
		_ = listener.Close()
	}()

	for {
		conn, err := listener.AcceptUnix()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || srvCtx.Err() != nil {
				break
			}
			continue
		}
		if err := checkCLIAgentPeer(conn); err != nil {
			_ = conn.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer conn.Close()
			srv.handleConn(conn)
		}()
	}
	cancel()
	wg.Wait()
	return nil
}

type cliKeyAgentServer struct {
	sockPath string
	listener *net.UnixListener
	cancel   context.CancelFunc

	mu          sync.Mutex
	seed        []byte
	key         *mldsa.PrivateKey
	expiresAt   time.Time
	expiryTimer *time.Timer
}

func (s *cliKeyAgentServer) clearKey() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearKeyLocked()
}

func (s *cliKeyAgentServer) clearKeyLocked() {
	if s.expiryTimer != nil {
		s.expiryTimer.Stop()
		s.expiryTimer = nil
	}
	if s.seed != nil {
		vault.SecureZero(s.seed)
		s.seed = nil
	}
	s.key = nil
	s.expiresAt = time.Time{}
}

func (s *cliKeyAgentServer) handleConn(conn *net.UnixConn) {
	_ = conn.SetDeadline(time.Now().Add(cliKeyAgentIOTimeout))
	const maxAgentFrameBytes = 64 * 1024
	reader := bufio.NewReaderSize(io.LimitReader(conn, maxAgentFrameBytes), maxAgentFrameBytes)
	line, err := reader.ReadBytes('\n')
	if err != nil {
		return
	}
	defer vault.SecureZero(line)

	var req cliAgentRequest
	if err := json.Unmarshal(line, &req); err != nil {
		s.writeResp(conn, cliAgentResponse{Error: "invalid request"})
		return
	}

	resp, shutdown := s.dispatch(req)
	s.writeResp(conn, resp)
	if shutdown {
		s.cancel()
	}
}

func (s *cliKeyAgentServer) writeResp(conn *net.UnixConn, resp cliAgentResponse) {
	data, err := json.Marshal(resp)
	if err != nil {
		return
	}
	data = append(data, '\n')
	_, _ = conn.Write(data)
}

func (s *cliKeyAgentServer) dispatch(req cliAgentRequest) (cliAgentResponse, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.key != nil && !s.expiresAt.IsZero() && !time.Now().Before(s.expiresAt.Add(constants.CLIReinstateWindow)) {
		s.clearKeyLocked()
	}

	switch req.Op {
	case cliAgentOpPing:
		resp := cliAgentResponse{OK: true, HasKey: s.key != nil}
		if s.key != nil {
			resp.PublicKeyB64 = base64.StdEncoding.EncodeToString(s.key.PublicKey().Bytes())
			if !s.expiresAt.IsZero() {
				resp.ExpiresAt = s.expiresAt.UTC().Format(time.RFC3339Nano)
			}
		}
		return resp, false

	case cliAgentOpStore:
		seed, err := base64.StdEncoding.DecodeString(req.SeedB64)
		if err != nil {
			return cliAgentResponse{Error: "invalid seed encoding"}, false
		}
		key, err := pqcrypto.NewPrivateKeyFromSeed(seed)
		if err != nil {
			vault.SecureZero(seed)
			return cliAgentResponse{Error: "invalid ML-DSA-65 seed"}, false
		}
		expiresAt, err := parseAgentExpiresAt(req.ExpiresAt)
		if err != nil {
			vault.SecureZero(seed)
			return cliAgentResponse{Error: "invalid expires_at"}, false
		}
		s.clearKeyLocked()
		s.seed = seed
		s.key = key
		s.expiresAt = expiresAt
		if !expiresAt.IsZero() {
			ttl := time.Until(expiresAt)
			if ttl <= 0 {
				s.clearKeyLocked()
				return cliAgentResponse{Error: "key already expired"}, false
			}
			// Keep the key available through CLIReinstateWindow past cert expiry
			// so proof-of-possession reinstatement works while the session lives,
			// then zero memory and exit automatically.
			s.expiryTimer = time.AfterFunc(ttl+constants.CLIReinstateWindow, func() {
				s.clearKey()
				s.cancel()
			})
		}
		return cliAgentResponse{
			OK:           true,
			HasKey:       true,
			PublicKeyB64: base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()),
		}, false

	case cliAgentOpPublic:
		if s.key == nil {
			return cliAgentResponse{NotFound: true}, false
		}
		return cliAgentResponse{
			OK:           true,
			HasKey:       true,
			PublicKeyB64: base64.StdEncoding.EncodeToString(s.key.PublicKey().Bytes()),
		}, false

	case cliAgentOpSign:
		if s.key == nil {
			return cliAgentResponse{NotFound: true}, false
		}
		msg, err := base64.StdEncoding.DecodeString(req.Message)
		if err != nil {
			return cliAgentResponse{Error: "invalid message encoding"}, false
		}
		var opts crypto.SignerOpts = crypto.Hash(0)
		if req.HashMu {
			opts = crypto.MLDSAMu
		} else if req.Context != "" {
			ctxBytes, err := base64.StdEncoding.DecodeString(req.Context)
			if err != nil {
				return cliAgentResponse{Error: "invalid context encoding"}, false
			}
			opts = &mldsa.Options{Context: string(ctxBytes)}
		}
		sig, err := s.key.Sign(rand.Reader, msg, opts)
		if err != nil {
			return cliAgentResponse{Error: err.Error()}, false
		}
		return cliAgentResponse{
			OK:           true,
			SignatureB64: base64.StdEncoding.EncodeToString(sig),
		}, false

	case cliAgentOpDelete:
		s.clearKeyLocked()
		return cliAgentResponse{OK: true}, true

	default:
		return cliAgentResponse{Error: "unknown operation"}, false
	}
}

func checkCLIAgentPeer(conn *net.UnixConn) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrCLIKeyAgentUnavailable, err)
	}
	var cred *unix.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return fmt.Errorf("%w: %w", constants.ErrCLIKeyAgentUnavailable, err)
	}
	if credErr != nil {
		return fmt.Errorf("%w: peer credentials: %w", constants.ErrCLIKeyAgentUnavailable, credErr)
	}
	if cred.Uid != uint32(os.Geteuid()) {
		return fmt.Errorf("%w: uid %d", constants.ErrCLIKeyAgentUntrusted, cred.Uid)
	}
	return nil
}

type cliKeyAgentDialer func(sockPath string) (*net.UnixConn, error)

type cliKeyAgentClient struct {
	sockPath string
	dial     cliKeyAgentDialer
}

func newCLIKeyAgentClient(sockPath string, dial cliKeyAgentDialer) *cliKeyAgentClient {
	return &cliKeyAgentClient{sockPath: sockPath, dial: dial}
}

func dialCLIKeyAgentSocket(sockPath string) (*net.UnixConn, error) {
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: sockPath, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrCLIKeyAgentUnavailable, err)
	}
	if err := checkCLIAgentPeer(conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func (c *cliKeyAgentClient) send(req cliAgentRequest) (cliAgentResponse, error) {
	conn, err := c.dial(c.sockPath)
	if err != nil {
		return cliAgentResponse{}, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(cliKeyAgentIOTimeout))

	payload, err := json.Marshal(req)
	if err != nil {
		return cliAgentResponse{}, fmt.Errorf("cli key agent: marshal request: %w", err)
	}
	defer vault.SecureZero(payload)
	payload = append(payload, '\n')
	if _, err := conn.Write(payload); err != nil {
		return cliAgentResponse{}, fmt.Errorf("%w: write: %w", constants.ErrCLIKeyAgentUnavailable, err)
	}

	const maxAgentFrameBytes = 64 * 1024
	reader := bufio.NewReaderSize(io.LimitReader(conn, maxAgentFrameBytes), maxAgentFrameBytes)
	line, err := reader.ReadBytes('\n')
	if err != nil {
		return cliAgentResponse{}, fmt.Errorf("%w: read: %w", constants.ErrCLIKeyAgentUnavailable, err)
	}
	var resp cliAgentResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		return cliAgentResponse{}, fmt.Errorf("cli key agent: decode response: %w", err)
	}
	return resp, nil
}

// StartDetachedCLIKeyAgent launches a detached background `ztd auth key-agent`
// process serving sockPath and waits until it answers ping.
func StartDetachedCLIKeyAgent(ctx context.Context, sockPath string) error {
	client := newCLIKeyAgentClient(sockPath, dialCLIKeyAgentSocket)
	if resp, err := client.send(cliAgentRequest{Op: cliAgentOpPing}); err == nil && resp.OK {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("cli key agent: resolve executable: %w", err)
	}
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("cli key agent: open devnull: %w", err)
	}
	defer devNull.Close()

	cmd := exec.Command(exe, "auth", "key-agent", "--socket="+sockPath)
	cmd.Stdin = devNull
	cmd.Stdout = devNull
	cmd.Stderr = devNull
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("cli key agent: start background agent: %w", err)
	}
	// Release child so it survives this short-lived CLI process without zombie buildup.
	_ = cmd.Process.Release()

	deadline := time.Now().Add(cliKeyAgentStartTimeout)
	timer := time.NewTimer(cliKeyAgentPollInterval)
	defer timer.Stop()
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if resp, err := client.send(cliAgentRequest{Op: cliAgentOpPing}); err == nil && resp.OK {
			return nil
		}
		timer.Reset(cliKeyAgentPollInterval)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	return fmt.Errorf("%w: background agent did not start at %s", constants.ErrCLIKeyAgentUnavailable, sockPath)
}

func cliKeyAgentSupported() bool { return true }

func loadAgentCLISigner(sockPath string) (crypto.Signer, error) {
	client := newCLIKeyAgentClient(sockPath, dialCLIKeyAgentSocket)
	resp, err := client.send(cliAgentRequest{Op: cliAgentOpPublic})
	if err != nil {
		if errors.Is(err, constants.ErrCLIKeyAgentUnavailable) {
			return nil, constants.ErrCLIKeyNotFound
		}
		return nil, err
	}
	if resp.NotFound || !resp.HasKey {
		return nil, constants.ErrCLIKeyNotFound
	}
	if !resp.OK {
		return nil, fmt.Errorf("cli key agent: load public key: %s: %w", resp.Error, constants.ErrCLIKeyAgentUnavailable)
	}
	pubBytes, err := base64.StdEncoding.DecodeString(resp.PublicKeyB64)
	if err != nil {
		return nil, fmt.Errorf("cli key agent: decode public key: %w", err)
	}
	pub, err := mldsa.NewPublicKey(mldsa.MLDSA65(), pubBytes)
	if err != nil {
		return nil, fmt.Errorf("cli key agent: parse public key: %w", err)
	}
	return &agentCLISigner{client: client, pub: pub}, nil
}

func storeAgentCLIKey(ctx context.Context, sockPath string, key *mldsa.PrivateKey, expiresAt time.Time) error {
	if err := StartDetachedCLIKeyAgent(ctx, sockPath); err != nil {
		return err
	}
	seed := key.Bytes()
	defer vault.SecureZero(seed)
	req := cliAgentRequest{
		Op:      cliAgentOpStore,
		SeedB64: base64.StdEncoding.EncodeToString(seed),
	}
	if !expiresAt.IsZero() {
		req.ExpiresAt = expiresAt.UTC().Format(time.RFC3339Nano)
	}
	resp, err := newCLIKeyAgentClient(sockPath, dialCLIKeyAgentSocket).send(req)
	if err != nil {
		return err
	}
	if !resp.OK {
		return fmt.Errorf("cli key agent: store failed: %s: %w", resp.Error, constants.ErrCLIKeyAgentUnavailable)
	}
	return nil
}

func deleteAgentCLIKey(sockPath string) error {
	resp, err := newCLIKeyAgentClient(sockPath, dialCLIKeyAgentSocket).send(cliAgentRequest{Op: cliAgentOpDelete})
	if err != nil {
		if errors.Is(err, constants.ErrCLIKeyAgentUnavailable) {
			return nil
		}
		return err
	}
	if !resp.OK {
		return fmt.Errorf("cli key agent: delete failed: %s", resp.Error)
	}
	return nil
}

func agentCLIKeyExists(sockPath string) (bool, error) {
	resp, err := newCLIKeyAgentClient(sockPath, dialCLIKeyAgentSocket).send(cliAgentRequest{Op: cliAgentOpPing})
	if err != nil {
		if errors.Is(err, constants.ErrCLIKeyAgentUnavailable) {
			return false, nil
		}
		return false, err
	}
	return resp.OK && resp.HasKey, nil
}
