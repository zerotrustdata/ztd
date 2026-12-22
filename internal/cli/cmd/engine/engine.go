// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Package engine implements the `ztd engine` CLI group: the in-process
// inference engine with grammar-enforced tool policy, decision signing, and
// hash-chained audit verification.
package engine

import (
	"crypto/ed25519"
	"fmt"
	"os"
	"sort"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/output"
	"github.com/zerotrustdata/ztd/internal/constants"
	eng "github.com/zerotrustdata/ztd/internal/services/engine"
)

// serveOptions holds the parsed flags of `ztd engine serve`.
type serveOptions struct {
	model            string
	name             string
	listen           string
	allowNonLoopback bool
	policy           string
	bundle           string
	decisionLog      string
	signingKey       string
	ctxSize          int
	batch            int
	threads          int
	gpuLayers        int
	verbose          bool
	jump             bool
	cacheDir         string
	cacheMaxGB       int
	cacheMinTok      int
}

type verifyLogResult struct {
	Valid              bool   `json:"valid"`
	Records            uint64 `json:"records"`
	SignaturesVerified bool   `json:"signatures_verified"`
}

type validatePolicyResult struct {
	Valid            bool     `json:"valid"`
	Version          string   `json:"version"`
	DigestSHA256     string   `json:"digest_sha256"`
	AllowedTools     []string `json:"allowed_tools"`
	DenyPatternCount int      `json:"deny_pattern_count"`
}

type keygenResult struct {
	KeyPath   string `json:"key_path"`
	PublicKey string `json:"public_key"`
}

// Cmd returns the `ztd engine` Cobra command group.
func Cmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "engine",
		Short: "In-process inference engine with policy enforced during decoding",
	}
	cmd.AddCommand(serveCmd(), verifyLogCmd(), validatePolicyCmd(), keygenCmd())
	return cmd
}

func serveCmd() *cobra.Command {
	var o serveOptions
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Serve a GGUF model over an OpenAI-compatible API with grammar-enforced tool policy",
		Long: `Loads a GGUF model into this process through llama.cpp and serves
/v1/chat/completions, /v1/models, and /health. Offered tools are narrowed to
the engine policy and compiled into the sampler grammar so disallowed tools and
argument shapes cannot be sampled. Tool calls are re-checked during decoding
(deny patterns, early abort) and at emission (closed schema, argument bounds,
and the CEL governance bundle with data-flow taint). Every decision is
Ed25519-signed and fsynced to a hash-chained JSON Lines log before leaving the
process.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := eng.ValidateListenAddr(o.listen, o.allowNonLoopback); err != nil {
				return fmt.Errorf("engine serve: %w", err)
			}
			if o.cacheDir != "" {
				if o.cacheMaxGB <= 0 || o.cacheMaxGB > 1<<20 {
					return fmt.Errorf("engine serve: --prompt-cache-max-gb must be between 1 and %d: %w", 1<<20, constants.ErrEnginePromptCacheConfig)
				}
				if o.cacheMinTok <= 0 {
					return fmt.Errorf("engine serve: --prompt-cache-min-tokens must be positive: %w", constants.ErrEnginePromptCacheConfig)
				}
			}
			return runServe(cmd, o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.model, "model", "", "path to the GGUF model file (required)")
	f.StringVar(&o.name, "model-name", "", "model name clients use (default: file name without .gguf)")
	f.StringVar(&o.listen, "listen", "127.0.0.1:8088", "listen address (loopback required unless --allow-non-loopback is set)")
	f.BoolVar(&o.allowNonLoopback, "allow-non-loopback", false, "explicitly allow binding --listen to a non-loopback interface")
	f.StringVar(&o.policy, "policy", "", "engine tool policy file, YAML or JSON (required)")
	f.StringVar(&o.bundle, "bundle", "default", "CEL governance bundle evaluated at emission: default, none, or a JSON bundle file")
	f.StringVar(&o.decisionLog, "decision-log", "ztd-engine-decisions.jsonl", "hash-chained decision log (verified at startup)")
	f.StringVar(&o.signingKey, "signing-key", "ztd-engine-ed25519.key", "Ed25519 decision signing seed file (base64, created atomically if missing)")
	f.IntVar(&o.ctxSize, "ctx-size", 8192, "context window in tokens")
	f.IntVar(&o.batch, "batch-size", 2048, "prompt batch size")
	f.IntVar(&o.threads, "threads", 0, "CPU threads (0 = llama.cpp default)")
	f.IntVar(&o.gpuLayers, "gpu-layers", -1, "layers to offload (-1 = all)")
	f.BoolVar(&o.verbose, "verbose", false, "show llama.cpp logs")
	f.BoolVar(&o.jump, "jump-forward", true, "append grammar-forced tool-call text without sampling it (per request: jump_forward)")
	f.StringVar(&o.cacheDir, "prompt-cache-dir", "", "signed on-disk prompt (KV) cache directory, e.g. on NVMe (empty = off)")
	f.IntVar(&o.cacheMaxGB, "prompt-cache-max-gb", 16, "prompt cache size limit in GiB (least recently used entries are evicted)")
	f.IntVar(&o.cacheMinTok, "prompt-cache-min-tokens", 1024, "shortest prompt saved or restored")
	_ = cmd.MarkFlagRequired("model")
	_ = cmd.MarkFlagRequired("policy")
	return cmd
}

func verifyLogCmd() *cobra.Command {
	var pub string
	cmd := &cobra.Command{
		Use:   "verify-log <decision-log>",
		Short: "Verify a decision log's hash chain and, with --public-key, every signature",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var key ed25519.PublicKey
			if pub != "" {
				parsed, err := eng.ParsePublicKey(pub)
				if err != nil {
					return fmt.Errorf("engine verify-log: --public-key: %w", err)
				}
				key = parsed
			}
			f, err := os.Open(args[0])
			if err != nil {
				return fmt.Errorf("engine verify-log: %w", err)
			}
			defer func() { _ = f.Close() }()

			n, err := eng.VerifyLog(f, key)
			if err != nil {
				return fmt.Errorf("engine verify-log: %w", err)
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), verifyLogResult{
					Valid:              true,
					Records:            n,
					SignaturesVerified: key != nil,
				})
			}
			mode := "hash chain only"
			if key != nil {
				mode = "hash chain and signatures"
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "ok: %d records, %s verified\n", n, mode)
			return err
		},
	}
	cmd.Flags().StringVar(&pub, "public-key", "", "Ed25519 public key (base64 or OpenSSH ssh-ed25519)")
	return cmd
}

func validatePolicyCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "validate-policy <policy-file>",
		Short: "Validate an engine tool policy file and print its canonical SHA-256 digest",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			pol, err := eng.LoadPolicy(args[0])
			if err != nil {
				return fmt.Errorf("engine validate-policy: %w", err)
			}
			tools := make([]string, 0, len(pol.Tools))
			for name := range pol.Tools {
				tools = append(tools, name)
			}
			sort.Strings(tools)
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), validatePolicyResult{
					Valid:            true,
					Version:          pol.Version,
					DigestSHA256:     pol.Digest(),
					AllowedTools:     tools,
					DenyPatternCount: len(pol.DenyPatterns),
				})
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "ok: %s (%d tools, %d deny patterns, sha256=%s)\n",
				pol.Version, len(tools), len(pol.DenyPatterns), pol.Digest())
			return err
		},
	}
}

func keygenCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "keygen <signing-key-file>",
		Short: "Generate a new owner-only Ed25519 decision signing key file (fails if it already exists)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			signer, err := eng.CreateSignerFile(args[0])
			if err != nil {
				return fmt.Errorf("engine keygen: %w", err)
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), keygenResult{
					KeyPath:   args[0],
					PublicKey: signer.PublicKey(),
				})
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "created %s (public_key=%s)\n", args[0], signer.PublicKey())
			return err
		},
	}
}
