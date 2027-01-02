// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/constants"
	eng "github.com/zerotrustdata/ztd/internal/services/engine"
	"github.com/zerotrustdata/ztd/internal/services/governance"
)

const (
	maxOracleLineBytes  = 4 << 20
	maxOracleBatchBytes = 64 << 20
)

type policyEvalBatchOptions struct {
	domainPack   string
	policyBundle string
	profile      string
	enginePolicy string
	doctrineDir  string
	inputPath    string
	serveStdio   bool
}

func policyEvalBatchCmd() *cobra.Command {
	var o policyEvalBatchOptions
	cmd := &cobra.Command{
		Use:   "policy-eval-batch",
		Short: "Offline deterministic policy verification oracle for post-training and batch audits",
		Long: `Compiles a ZTD Domain Policy Pack (or PolicyBundle + engine.Policy + L1 Doctrine)
once at startup and evaluates rollout requests offline with zero network I/O.

In --serve-stdio mode, reads one JSON PolicyOracleRequest per line from stdin and
immediately writes one JSON PolicyOracleVerdict per line to stdout so online GRPO
and dataset curation pay zero process-startup overhead across thousands of rollouts.

In one-shot batch mode (default), reads NDJSON or a JSON array of requests from
--input (or stdin) and writes NDJSON verdicts to stdout.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runPolicyEvalBatch(cmd, o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.domainPack, "domain-pack", "", "Path to a ztd-domain-pack-v1 manifest (compiles PolicyBundle + engine.Policy + doctrine overlay once)")
	f.StringVar(&o.policyBundle, "policy-bundle", "", "Path to a JSON PolicyBundle file (mutually exclusive with --policy-profile and --domain-pack)")
	f.StringVar(&o.profile, "policy-profile", "", "Built-in PolicyBundle profile: strict (default) or devops")
	f.StringVar(&o.enginePolicy, "engine-policy", "", "Optional path to a ztd-engine-policy-v1 YAML/JSON file")
	f.StringVar(&o.doctrineDir, "doctrine-dir", "", "Optional path to a directory of L1 doctrine overlay JSON files")
	f.StringVar(&o.inputPath, "input", "", "Input NDJSON or JSON array file for one-shot batch mode (default: stdin)")
	f.BoolVar(&o.serveStdio, "serve-stdio", false, "Run as a persistent line-delimited NDJSON worker over stdin/stdout")
	return cmd
}

func runPolicyEvalBatch(cmd *cobra.Command, o policyEvalBatchOptions) error {
	if o.serveStdio && strings.TrimSpace(o.inputPath) != "" {
		return fmt.Errorf("engine policy-eval-batch: --serve-stdio and --input are mutually exclusive: %w", constants.ErrEngineRequestInvalid)
	}
	oracle, err := eng.NewPolicyOracle(eng.PolicyOracleConfig{
		DomainPackPath:   o.domainPack,
		PolicyBundlePath: o.policyBundle,
		PolicyProfile:    o.profile,
		EnginePolicyPath: o.enginePolicy,
		DoctrineDir:      o.doctrineDir,
	})
	if err != nil {
		return fmt.Errorf("engine policy-eval-batch: %w", err)
	}

	out := cmd.OutOrStdout()
	if o.serveStdio {
		return serveOracleNDJSON(cmd.InOrStdin(), out, oracle, "stdin")
	}

	reader := cmd.InOrStdin()
	if strings.TrimSpace(o.inputPath) != "" {
		f, openErr := os.Open(o.inputPath)
		if openErr != nil {
			return fmt.Errorf("engine policy-eval-batch: open input: %w", openErr)
		}
		defer func() { _ = f.Close() }()
		reader = f
	}
	return evalOracleBatch(reader, out, oracle)
}

func serveOracleNDJSON(in io.Reader, out io.Writer, oracle *eng.PolicyOracle, source string) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), maxOracleLineBytes)
	bw := bufio.NewWriter(out)

	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var req eng.PolicyOracleRequest
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			verdict := eng.PolicyOracleVerdict{
				Allowed:  false,
				Decision: string(governance.PolicyDecisionDeny),
				Reason:   "invalid request JSON: " + err.Error(),
				Error:    err.Error(),
			}
			if werr := writeNDJSONLine(bw, verdict); werr != nil {
				return werr
			}
			continue
		}
		var trailing any
		if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
			verdict := eng.PolicyOracleVerdict{
				Allowed:  false,
				Decision: string(governance.PolicyDecisionDeny),
				Reason:   "invalid request JSON: trailing data",
				Error:    "invalid request JSON: trailing data",
			}
			if werr := writeNDJSONLine(bw, verdict); werr != nil {
				return werr
			}
			continue
		}
		verdict := oracle.Evaluate(req)
		if werr := writeNDJSONLine(bw, verdict); werr != nil {
			return werr
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("engine policy-eval-batch: read %s: %w", source, err)
	}
	return bw.Flush()
}

func evalOracleBatch(in io.Reader, out io.Writer, oracle *eng.PolicyOracle) error {
	raw, err := io.ReadAll(io.LimitReader(in, maxOracleBatchBytes+1))
	if err != nil {
		return fmt.Errorf("engine policy-eval-batch: read input: %w", err)
	}
	if len(raw) > maxOracleBatchBytes {
		return fmt.Errorf("engine policy-eval-batch: input exceeds %d bytes: %w", maxOracleBatchBytes, constants.ErrEngineRequestInvalid)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}

	bw := bufio.NewWriter(out)
	if trimmed[0] == '[' {
		var reqs []eng.PolicyOracleRequest
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&reqs); err != nil {
			return fmt.Errorf("engine policy-eval-batch: decode JSON array: %w: %w", constants.ErrEngineRequestInvalid, err)
		}
		var trailing any
		if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
			return fmt.Errorf("engine policy-eval-batch: trailing data after JSON array: %w", constants.ErrEngineRequestInvalid)
		}
		for _, req := range reqs {
			if err := writeNDJSONLine(bw, oracle.Evaluate(req)); err != nil {
				return err
			}
		}
		return bw.Flush()
	}

	return serveOracleNDJSON(bytes.NewReader(trimmed), out, oracle, "input")
}

func writeNDJSONLine(bw *bufio.Writer, verdict eng.PolicyOracleVerdict) error {
	encoded, err := json.Marshal(verdict)
	if err != nil {
		return fmt.Errorf("engine policy-eval-batch: encode verdict: %w", err)
	}
	if _, err := bw.Write(encoded); err != nil {
		return err
	}
	if err := bw.WriteByte('\n'); err != nil {
		return err
	}
	return bw.Flush()
}
