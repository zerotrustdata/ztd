// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build llamaengine

package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	eng "github.com/zerotrustdata/ztd/internal/services/engine"
	"github.com/zerotrustdata/ztd/internal/services/engine/llama"
	"github.com/zerotrustdata/ztd/internal/services/governance"
)

func runServe(cmd *cobra.Command, o serveOptions) error {
	level := slog.LevelInfo
	if o.verbose {
		level = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: level}))

	pol, err := eng.LoadPolicy(o.policy)
	if err != nil {
		return fmt.Errorf("engine serve: %w", err)
	}
	bundle, err := loadGovernanceBundle(o.bundle)
	if err != nil {
		return fmt.Errorf("engine serve: %w", err)
	}
	signer, err := openSigningKey(o.signingKey, logger)
	if err != nil {
		return fmt.Errorf("engine serve: %w", err)
	}
	ledger, err := eng.OpenLedger(o.decisionLog)
	if err != nil {
		return fmt.Errorf("engine serve: %w", err)
	}
	defer func() { _ = ledger.Close() }()

	name := o.name
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(o.model), ".gguf")
	}
	fa, err := parseFlashAttnFlag(o.flashAttn)
	if err != nil {
		return fmt.Errorf("engine serve: %w", err)
	}
	t0 := time.Now()
	model, err := llama.Load(llama.Params{
		Path:       o.model,
		Name:       name,
		NCtx:       o.ctxSize,
		NBatch:     o.batch,
		NThreads:   o.threads,
		GPULayers:  o.gpuLayers,
		Verbose:    o.verbose,
		Slots:      o.slots,
		SWAFull:    o.swaFull,
		FlashAttn:  fa,
		CacheTypeK: o.cacheTypeK,
		CacheTypeV: o.cacheTypeV,
	})
	if err != nil {
		return fmt.Errorf("engine serve: %w", err)
	}
	defer model.Close()

	logger.Info("engine: model loaded",
		"model", name,
		"sha256", model.ModelDigest(),
		"load_ms", time.Since(t0).Milliseconds(),
		"info", model.Info())
	logger.Info("engine: policy active",
		"policy_sha256", pol.Digest(),
		"tools", len(pol.Tools),
		"signing_public_key", signer.PublicKey())

	var cache *eng.PromptCache
	if o.cacheDir != "" {
		cache, err = eng.OpenPromptCache(eng.PromptCacheConfig{
			Dir:         o.cacheDir,
			Signer:      signer,
			MaxBytes:    int64(o.cacheMaxGB) << 30,
			RAMMaxBytes: int64(o.cacheRAMGB) << 30,
			MinTokens:   o.cacheMinTok,
			Logger:      logger,
		})
		if err != nil {
			return fmt.Errorf("engine serve: %w", err)
		}
		defer cache.Wait()
		st := cache.Stats()
		logger.Info("engine: prompt cache active",
			"entries", st.Entries,
			"bytes", st.Bytes,
			"max_gb", o.cacheMaxGB,
			"ram_gb", o.cacheRAMGB,
			"min_tokens", o.cacheMinTok,
			"kv_config", model.KVConfig())
	}

	guard, err := eng.NewGuard(eng.GuardConfig{
		Policy: pol,
		Bundle: bundle,
		Signer: signer,
		Ledger: ledger,
	})
	if err != nil {
		return fmt.Errorf("engine serve: %w", err)
	}
	var reasoningBudget *int
	if o.reasoningBudgetTokens >= 0 {
		v := o.reasoningBudgetTokens
		reasoningBudget = &v
	}
	srv, err := eng.NewServer(eng.ServerConfig{
		Backend:                model,
		Guard:                  guard,
		Logger:                 logger,
		JumpForward:            o.jump,
		PromptCache:            cache,
		AppendOnly:             o.appendOnly,
		CanonicalPrompt:        o.canonical,
		HoistVolatile:          o.hoist,
		AutoPrefetch:           o.prefetch,
		ReasoningBudgetTokens:  reasoningBudget,
		ReasoningBudgetMessage: o.reasoningBudgetMessage,
	})
	if err != nil {
		return fmt.Errorf("engine serve: %w", err)
	}

	hs := &http.Server{
		Addr:              o.listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errc := make(chan error, 1)
	go func() {
		errc <- hs.ListenAndServe()
	}()

	logger.Info("engine: listening", "addr", o.listen)
	select {
	case err := <-errc:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("engine serve: %w", err)
		}
		return nil
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		shutdownErr := hs.Shutdown(sctx)
		serveErr := <-errc
		srv.FlushCache()
		if shutdownErr != nil {
			return fmt.Errorf("engine serve: shutdown: %w", shutdownErr)
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return fmt.Errorf("engine serve: %w", serveErr)
		}
		return nil
	}
}

func loadGovernanceBundle(spec string) (*governance.PolicyEngine, error) {
	switch strings.ToLower(strings.TrimSpace(spec)) {
	case "none":
		return nil, nil
	case "default", "", "strict", "zero-trust-ipi":
		engine, err := governance.NewPolicyEngine(governance.DefaultZeroTrustIPIPolicyBundle())
		if err != nil {
			return nil, fmt.Errorf("default bundle: %w", err)
		}
		return engine, nil
	case "devops", "workspace-devops":
		engine, err := governance.NewPolicyEngine(governance.DevOpsWorkspacePolicyBundle())
		if err != nil {
			return nil, fmt.Errorf("devops bundle: %w", err)
		}
		return engine, nil
	default:
		b, err := governance.LoadPolicyBundle(spec)
		if err != nil {
			return nil, fmt.Errorf("load bundle: %w", err)
		}
		engine, err := governance.NewPolicyEngine(b)
		if err != nil {
			return nil, fmt.Errorf("compile bundle: %w", err)
		}
		return engine, nil
	}
}

// openSigningKey explicitly separates read (LoadSigner) and atomic create
// (CreateSignerFile) at the CLI startup boundary rather than hiding creation
// inside a lookup helper (INV-CODE-12).
func openSigningKey(path string, logger *slog.Logger) (*eng.Signer, error) {
	signer, err := eng.LoadSigner(path)
	if err == nil {
		return signer, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	signer, err = eng.CreateSignerFile(path)
	if err != nil {
		return nil, err
	}
	logger.Info("engine: generated new decision signing key", "signing_public_key", signer.PublicKey())
	return signer, nil
}
