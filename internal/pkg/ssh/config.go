// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package ssh

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/zerotrustdata/ztd/internal/paths"
)

// ConfigBlock holds parsed values for a single Host block from SSH config.
type ConfigBlock struct {
	Hostname      string
	User          string
	Port          string
	IdentityFiles []string
	ProxyCommand  string
}

// HostConfig holds resolved SSH connection parameters for a target.
type HostConfig struct {
	Original     string
	Hostname     string
	User         string
	Port         string
	KeyFiles     []string
	ProxyCommand string
}

type orderedConfigBlock struct {
	pattern string
	block   *ConfigBlock
}

// ParseConfig reads an OpenSSH-format config file and returns a map of
// pattern → block for the fields relevant to SSH connections:
// HostName, User, Port, IdentityFile, ProxyCommand.
//
// This is a minimal parser that handles the subset of directives we need.
// It does not handle Match blocks, Include, or multi-value canonicalisation.
func ParseConfig(path string) (map[string]*ConfigBlock, error) {
	ordered, err := parseConfigOrdered(path)
	blocks := make(map[string]*ConfigBlock, len(ordered))
	for _, ob := range ordered {
		blocks[ob.pattern] = ob.block
	}
	return blocks, err
}

func parseConfigOrdered(path string) ([]orderedConfigBlock, error) {
	// path is validated by caller (validateSSHConfigPath) to satisfy CodeQL uncontrolled-data-in-path-expression rule.
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("ssh: open config file %s: %w", path, err)
	}
	defer f.Close()

	var ordered []orderedConfigBlock
	var current *ConfigBlock

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		key, val, ok := splitConfigDirective(line)
		if !ok {
			continue
		}

		switch key {
		case "host":
			pattern := strings.Join(strings.Fields(val), " ")
			b := &ConfigBlock{}
			ordered = append(ordered, orderedConfigBlock{pattern: pattern, block: b})
			current = b
		case "hostname":
			if current != nil {
				current.Hostname = val
			}
		case "user":
			if current != nil {
				current.User = val
			}
		case "port":
			if current != nil {
				current.Port = val
			}
		case "identityfile":
			if current != nil {
				expanded, err := ExpandTilde(val)
				if err != nil {
					return ordered, fmt.Errorf("ssh: expand tilde for %s: %w", val, err)
				}
				current.IdentityFiles = append(current.IdentityFiles, expanded)
			}
		case "proxycommand":
			if current != nil {
				current.ProxyCommand = val
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return ordered, fmt.Errorf("ssh: scan config file %s: %w", path, err)
	}
	return ordered, nil
}

// splitConfigDirective splits an OpenSSH config line into lowercase key and value,
// supporting whitespace or a single '=' delimiter between key and value without
// altering '=' characters inside the value.
func splitConfigDirective(line string) (string, string, bool) {
	idx := strings.IndexFunc(line, func(r rune) bool {
		return unicode.IsSpace(r) || r == '='
	})
	if idx <= 0 {
		return "", "", false
	}
	key := strings.ToLower(line[:idx])
	rest := strings.TrimSpace(line[idx:])
	if strings.HasPrefix(rest, "=") {
		rest = strings.TrimSpace(rest[1:])
	}
	if rest == "" {
		return "", "", false
	}
	return key, rest, true
}

// MatchBlock finds the first Host block in blocks whose pattern matches
// the given alias. Supports exact match and simple wildcard (*/?).
func MatchBlock(blocks map[string]*ConfigBlock, alias string) *ConfigBlock {
	// Exact match first
	if b, ok := blocks[alias]; ok {
		return b
	}
	// Wildcard patterns
	for pattern, b := range blocks {
		if PatternMatch(pattern, alias) {
			return b
		}
	}
	return nil
}

// PatternMatch implements the OpenSSH Host pattern matching rules:
// '*' matches any sequence of characters, '?' matches a single character.
// Multiple patterns in one Host line are space-separated.
func PatternMatch(patterns, alias string) bool {
	for _, p := range strings.Fields(patterns) {
		if p == "*" {
			return true
		}
		if MatchGlob(p, alias) {
			return true
		}
	}
	return false
}

// MatchGlob matches s against a simple glob (*, ?) pattern.
func MatchGlob(pattern, s string) bool {
	for len(pattern) > 0 {
		switch pattern[0] {
		case '*':
			pattern = pattern[1:]
			if len(pattern) == 0 {
				return true
			}
			for i := 0; i <= len(s); i++ {
				if MatchGlob(pattern, s[i:]) {
					return true
				}
			}
			return false
		case '?':
			if len(s) == 0 {
				return false
			}
			pattern = pattern[1:]
			s = s[1:]
		default:
			if len(s) == 0 || pattern[0] != s[0] {
				return false
			}
			pattern = pattern[1:]
			s = s[1:]
		}
	}
	return len(s) == 0
}

// ResolveHost reads ~/.ssh/config (or the provided path) and resolves SSH
// connection parameters for the given alias or user@host[:port] string.
func ResolveHost(target, sshConfigPath, username, sshIdentityFile, sshUser string) (HostConfig, error) {
	r := HostConfig{Original: target}

	// Parse user@host:port if present
	hostPart := target
	if idx := strings.LastIndex(target, "@"); idx >= 0 {
		r.User = target[:idx]
		hostPart = target[idx+1:]
	}
	if host, port, err := net.SplitHostPort(hostPart); err == nil {
		r.Hostname = host
		r.Port = port
	} else {
		r.Hostname = hostPart
	}

	// Locate SSH config file
	configPath := sshConfigPath
	if configPath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return r, fmt.Errorf("ssh: resolve home dir: %w", err)
		}
		sshPaths := paths.GetSSHConfigPaths(home)
		configPath = sshPaths.ConfigPath
	}

	blocks, err := parseConfigOrdered(configPath)
	if err != nil {
		return r, fmt.Errorf("ssh: parse config: %w", err)
	}
	alias := r.Hostname
	hostnameSet := false
	portSet := r.Port != ""
	for _, ob := range blocks {
		if !PatternMatch(ob.pattern, alias) {
			continue
		}
		block := ob.block
		if r.User == "" && block.User != "" {
			r.User = block.User
		}
		if !portSet && block.Port != "" {
			r.Port = block.Port
			portSet = true
		}
		if !hostnameSet && block.Hostname != "" {
			r.Hostname = block.Hostname
			hostnameSet = true
		}
		r.KeyFiles = append(r.KeyFiles, block.IdentityFiles...)
		if r.ProxyCommand == "" && block.ProxyCommand != "" {
			r.ProxyCommand = block.ProxyCommand
		}
	}

	// Explicit SSH user flag overrides config and parsed user@host
	if sshUser != "" {
		r.User = sshUser
	}

	// Explicit SSH identity file flag overrides config
	if sshIdentityFile != "" {
		r.KeyFiles = []string{sshIdentityFile}
	}

	// Defaults
	if r.User == "" {
		r.User = username
	}
	if r.Port == "" {
		r.Port = "22"
	}

	// Fall back to standard key paths if none found in config
	if len(r.KeyFiles) == 0 {
		home, err := os.UserHomeDir()
		if err != nil {
			return r, fmt.Errorf("ssh: resolve home dir: %w", err)
		}
		sshPaths := paths.GetSSHConfigPaths(home)
		candidates := []string{
			sshPaths.IDE25519KeyPath,
			sshPaths.IDECDSAKeyPath,
			sshPaths.IDRSAKeyPath,
		}
		for _, p := range candidates {
			if _, err := os.Stat(p); err == nil {
				r.KeyFiles = append(r.KeyFiles, p)
			}
		}
	}

	return r, nil
}

// BuildAuthMethods returns the SSH auth methods for a resolved host.
// Priority: SSH agent (when signers are loaded) → identity files.
// If passphrase is provided, it will be used to decrypt encrypted keys.
// When passphrase is empty and another auth method (such as a loaded SSH agent
// or another key file) is available, passphrase-protected key files are skipped
// rather than aborting auth construction.
func BuildAuthMethods(r HostConfig, sshAuthSock, passphrase string) ([]ssh.AuthMethod, error) {
	var methods []ssh.AuthMethod

	// SSH agent
	if sshAuthSock != "" {
		signers, err := listAgentSigners(sshAuthSock)
		if err != nil {
			return nil, err
		}
		if len(signers) > 0 {
			methods = append(methods, ssh.PublicKeysCallback(func() ([]ssh.Signer, error) {
				return listAgentSigners(sshAuthSock)
			}))
		}
	}

	// Identity files
	var firstPassphraseErr error
	for _, keyPath := range r.KeyFiles {
		data, err := os.ReadFile(keyPath)
		if err != nil {
			return nil, fmt.Errorf("ssh: read key file %s: %w", keyPath, err)
		}
		var signer ssh.Signer
		if passphrase != "" {
			// Try with passphrase first
			signer, err = ssh.ParsePrivateKeyWithPassphrase(data, []byte(passphrase))
			if err != nil {
				// Fall back to no passphrase if passphrase provided but wrong
				signer, err = ssh.ParsePrivateKey(data)
				if err != nil {
					return nil, fmt.Errorf("ssh: parse private key %s: %w", keyPath, err)
				}
			}
		} else {
			// No passphrase provided, try without
			signer, err = ssh.ParsePrivateKey(data)
			if err != nil {
				var passErr *ssh.PassphraseMissingError
				if errors.As(err, &passErr) {
					if firstPassphraseErr == nil {
						firstPassphraseErr = fmt.Errorf("ssh: parse private key %s: %w", keyPath, err)
					}
					continue
				}
				return nil, fmt.Errorf("ssh: parse private key %s: %w", keyPath, err)
			}
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}

	if len(methods) == 0 && firstPassphraseErr != nil {
		return nil, firstPassphraseErr
	}

	return methods, nil
}

func listAgentSigners(sshAuthSock string) ([]ssh.Signer, error) {
	conn, err := net.Dial("unix", sshAuthSock)
	if err != nil {
		return nil, fmt.Errorf("ssh: dial agent socket %s: %w", sshAuthSock, err)
	}
	defer conn.Close()

	signers, err := agent.NewClient(conn).Signers()
	if err != nil {
		return nil, fmt.Errorf("ssh: get agent signers: %w", err)
	}

	wrapped := make([]ssh.Signer, 0, len(signers))
	for _, s := range signers {
		wrapped = append(wrapped, &agentSocketSigner{
			sock: sshAuthSock,
			pub:  s.PublicKey(),
		})
	}
	return wrapped, nil
}

// agentSocketSigner dials the agent socket per signature operation so no Unix
// socket stays open across BuildAuthMethods and DialSSH.
type agentSocketSigner struct {
	sock string
	pub  ssh.PublicKey
}

func (s *agentSocketSigner) PublicKey() ssh.PublicKey {
	return s.pub
}

func (s *agentSocketSigner) Sign(_ io.Reader, data []byte) (*ssh.Signature, error) {
	conn, err := net.Dial("unix", s.sock)
	if err != nil {
		return nil, fmt.Errorf("ssh: dial agent socket %s: %w", s.sock, err)
	}
	defer conn.Close()

	return agent.NewClient(conn).Sign(s.pub, data)
}

func (s *agentSocketSigner) SignWithAlgorithm(rand io.Reader, data []byte, algorithm string) (*ssh.Signature, error) {
	conn, err := net.Dial("unix", s.sock)
	if err != nil {
		return nil, fmt.Errorf("ssh: dial agent socket %s: %w", s.sock, err)
	}
	defer conn.Close()

	signers, err := agent.NewClient(conn).Signers()
	if err != nil {
		return nil, fmt.Errorf("ssh: get agent signers: %w", err)
	}
	want := s.pub.Marshal()
	for _, candidate := range signers {
		if bytes.Equal(candidate.PublicKey().Marshal(), want) {
			if algSigner, ok := candidate.(ssh.AlgorithmSigner); ok {
				return algSigner.SignWithAlgorithm(rand, data, algorithm)
			}
			return candidate.Sign(rand, data)
		}
	}
	return nil, fmt.Errorf("ssh: agent signer for %s unavailable", s.pub.Type())
}

var _ ssh.AlgorithmSigner = (*agentSocketSigner)(nil)

// BuildHostKeyCallback returns a strict known_hosts-backed host-key callback.
//
// If khPath is empty, it defaults to ~/.ssh/known_hosts.
//
// Strict-only by design: there is no accept-new fallback. The caller MUST have
// pre-populated ~/.ssh/known_hosts with every target host's key. Any unknown host
// fails the SSH handshake immediately. Any I/O error reading the file is returned
// to the caller, which surfaces it as a per-host failure rather than
// silently degrading security.
func BuildHostKeyCallback(khPath string) (ssh.HostKeyCallback, error) {
	if khPath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("ssh: resolve home dir: %w", err)
		}
		sshPaths := paths.GetSSHConfigPaths(home)
		khPath = sshPaths.KnownHostsPath
	}
	if _, err := os.Stat(khPath); err != nil {
		return nil, fmt.Errorf("ssh: known hosts not found %s: %w", khPath, err)
	}
	cb, err := knownhosts.New(khPath)
	if err != nil {
		return nil, fmt.Errorf("ssh: parse known hosts %s: %w", khPath, err)
	}
	return cb, nil
}

// ExpandTilde replaces a leading ~ with the user's home directory.
func ExpandTilde(path string) (string, error) {
	if !strings.HasPrefix(path, "~") {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("ssh: resolve home dir: %w", err)
	}
	return filepath.Join(home, path[1:]), nil
}
