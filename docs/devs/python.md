---
doc_id: python
title: Python Developer Guidelines
audience: maintainers and coding agents
status: current
version: v1.19.2
last_updated: 2026-12-31
owners:
  - scripts/daytona_operator.py
  - scripts/release_datasets.py
  - scripts/release_models.py
  - scripts/lora.py
  - scripts/lora_merge.py
  - scripts/gcg.py
  - scripts/gguf_decision_meta.py
  - scripts/demo-transcript.py
  - scripts/demo-pipeline.py
  - scripts/benchmarks/
  - scripts/tests/
  - examples/demos/zero-trust-paper-company/
  - posttrain-kit/
  - Makefile
related:
  - docs/devs/devs.md
  - docs/devs/codemap.md
  - docs/devs/tests.md
  - docs/devs/docs.md
  - docs/architecture/scripts.md
  - docs/architecture/lora-training-workflow.md
  - docs/guides/post-training.md
  - docs/guides/redteam_flywheel_training.md
when_to_read: Authoring, modifying, reviewing, or testing Python scripts under scripts/ or examples/demos/ (training, GGUF merging, adversarial search, benchmark bridges, transcript filters, or demo services).
do_not_use_for:
  - Go platform coding invariants and runtime file rules (docs/devs/devs.md)
  - Package and runtime ownership maps (docs/devs/codemap.md)
  - Go test tiers and fixtures (docs/devs/tests.md)
  - Documentation audit rules and catalog (docs/devs/docs.md)
  - Release preparation and signing (docs/devs/release_process.md)
---

# Python Developer Guidelines

## Purpose

Defines coding invariants, dependency packaging rules, network and filesystem security controls, typed contract conventions, CLI ergonomics, and testing standards for all first-party Python code in ztd (`scripts/` and `examples/demos/`). Mirrors the core zero-trust discipline of [Developer Guidelines](devs.md) — fail closed, keep wire contracts typed, protect runtime state and secrets, and verify behavior deterministically without mocks of local boundaries.

## Quick index

- [Purpose](#purpose)
- [Quick index](#quick-index)
- [Invariants](#invariants)
  - [Runtime and packaging (`INV-PY-ENV`)](#runtime-and-packaging-inv-py-env)
  - [License headers (`INV-PY-LIC`)](#license-headers-inv-py-lic)
  - [Security and network (`INV-PY-SEC`)](#security-and-network-inv-py-sec)
  - [Filesystem and scratch (`INV-PY-FS`)](#filesystem-and-scratch-inv-py-fs)
  - [Error handling (`INV-PY-ERR`)](#error-handling-inv-py-err)
  - [Typed contracts (`INV-PY-TYPE`)](#typed-contracts-inv-py-type)
  - [CLI and streams (`INV-PY-CLI`)](#cli-and-streams-inv-py-cli)
  - [Testing and verification (`INV-PY-TEST`)](#testing-and-verification-inv-py-test)
- [Owned surfaces](#owned-surfaces)
- [Procedures](#procedures)
  - [Add a stdlib-only Python script](#add-a-stdlib-only-python-script)
  - [Add a PEP 723 uv script](#add-a-pep-723-uv-script)
  - [Verify Python scripts and tests](#verify-python-scripts-and-tests)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

Ids are stable. Append the next free number in a topic. Do not renumber.

### Runtime and packaging (`INV-PY-ENV`)

| ID | Rule |
| :--- | :--- |
| INV-PY-ENV-01 | Stdlib-only Python scripts (`examples/demos/zero-trust-paper-company/`, `scripts/release_models.py`, `scripts/demo-transcript.py`, `scripts/demo-pipeline.py`, `scripts/benchmarks/agentdojo_live_bench.py`, `scripts/benchmarks/byoa_external_sut.py`, `scripts/benchmarks/byoa_mcp_bridge.py`, `scripts/benchmarks/byoa_sdk_agent.py`, `scripts/benchmarks/phs36_byoa_bench.py`, `scripts/benchmarks/phs36_mcp_server.py`) MUST declare `#!/usr/bin/env python3` when executable, MUST target Python 3.12+, and MUST NOT import third-party packages. |
| INV-PY-ENV-02 | Scripts requiring third-party packages (`scripts/daytona_operator.py`, `scripts/release_datasets.py`, `scripts/lora.py`, `scripts/lora_merge.py`, `scripts/gcg.py`, `scripts/gguf_decision_meta.py`, `scripts/benchmarks/agentdojo_mcp_server.py`) MUST use PEP 723 inline script metadata (`#!/usr/bin/env -S uv run --script` with `# /// script ... # ///`), MUST declare `requires-python`, MUST set `python-preference = "only-managed"` under `[tool.uv]` when pinning CUDA/ML wheels, and MUST explicitly declare every directly imported third-party distribution with version bounds rather than relying on transitive dependencies. The standalone `posttrain-kit/` package manages its pinned ML dependencies via `posttrain-kit/pyproject.toml` and `posttrain-kit/uv.lock` instead of per-file PEP 723 blocks. |
| INV-PY-ENV-03 | Python scripts MUST NOT rely on global `pip install` or ambient virtual environments. Sibling script imports (for example `scripts/lora.py` importing `gcg`) MUST work regardless of working directory and MUST NOT depend on undocumented `PYTHONPATH` overrides. |
| INV-PY-ENV-04 | Scripts MUST NOT execute arbitrary shell code or `source` `.env` files. Any configuration MUST be accepted through explicit CLI flags, secret files (`--*-file`), or documented environment variables matching `protocol/constants/env_vars.json` where applicable (`INV-ENV-04`). |

### License headers (`INV-PY-LIC`)

| ID | Rule |
| :--- | :--- |
| INV-PY-LIC-01 | Every first-party `.py` file under `scripts/` and `examples/demos/` MUST carry the Lateralus Labs Apache 2.0 SPDX license header (`INV-CONTRIB-03`) immediately after any shebang line and PEP 723 `# /// script` metadata block. |

### Security and network (`INV-PY-SEC`)

| ID | Rule |
| :--- | :--- |
| INV-PY-SEC-01 | Every HTTP client (`urllib.request`, `http.client`) MUST parse target URLs with `urllib.parse.urlsplit`, MUST allow only `http` or `https` schemes (rejecting `file://`, `ftp://`, `data:`, and empty hostnames), and MUST reject embedded `user:pass@` userinfo. |
| INV-PY-SEC-02 | Every outbound HTTP request MUST set an explicit timeout and MUST bound response reads (`read(MAX_BYTES + 1)`). Loopback or credentialed requests (for example `byoa_sdk_agent.py`, `gcg.py`, `lora.py`, `paper.py`) MUST disable ambient proxy variables (`urllib.request.ProxyHandler({})`) and MUST NOT follow HTTP `3xx` redirects automatically (fail closed so credentials and tokens cannot leak across redirects). |
| INV-PY-SEC-03 | Secrets (API keys, bearer tokens, Hugging Face tokens) MUST NOT be required solely via process `argv` when a file (`--*-file`), stdin, or environment secret channel is practical, and MUST NEVER be written to stdout, stderr logs, or summary artifacts (for example `training_summary.json`). URLs logged or persisted to summaries MUST strip any userinfo. |
| INV-PY-SEC-04 | Untrusted or server-supplied relative path segments joined onto a local root directory (for example `--ollama-blobs`, `--llamacpp-models-dir`) MUST resolve both paths and verify `candidate.is_relative_to(root)` before opening or statting the file. |
| INV-PY-SEC-05 | Remote datasets or downloads fetched by scripts MUST pin an immutable revision or release artifact and MUST enforce response size bounds and integrity verification where feasible. |
| INV-PY-SEC-06 | Terminal renderers (for example `scripts/demo-transcript.py`) MUST strip untrusted ANSI/OSC/C0 control sequences from model output and tool output before emitting styled terminal text. |

### Filesystem and scratch (`INV-PY-FS`)

| ID | Rule |
| :--- | :--- |
| INV-PY-FS-01 | Python scripts invoked by `ztd` MUST NOT stage runtime scratch in `/tmp` or OS temp directories (`INV-FS-11`); they MUST accept an explicit `--work-dir` or `--output` path placed under `.ztd/tmp/` by the caller. Test fixtures MUST create temporary directories under a repo-local test directory or `unittest` `addCleanup`-managed directory and clean them up unconditionally. |
| INV-PY-FS-02 | Non-platform demos (`examples/demos/zero-trust-paper-company/`) MUST refuse any state path whose segments include `.ztd` (`database.py`) so demo state never collides with a ztd runtime root. |
| INV-PY-FS-03 | Before calling `shutil.rmtree` on a caller-supplied directory (for example `--work-dir` or `--save-merged-hf`), a script MUST resolve the path and refuse filesystem roots, the user's home directory, the current working directory, and any ancestor or descendant of input paths (`--base-weights`, `--adapter`, `--soup`). Scratch directories MUST be cleaned up in `try`/`finally` blocks, and final output files MUST be moved into place atomically (`os.replace`) when on the same filesystem. |
| INV-PY-FS-04 | Every file handle, SQLite connection, HTTP response, and `urllib.error.HTTPError` stream MUST be managed with a context manager (`with`, `contextlib.ExitStack`, or `contextlib.closing`) and UTF-8 encoding (`encoding="utf-8"`) MUST be specified explicitly on text I/O. |

### Error handling (`INV-PY-ERR`)

| ID | Rule |
| :--- | :--- |
| INV-PY-ERR-01 | Security, schema, and integrity checks MUST fail closed. Scripts MUST NOT silently ignore invalid inputs, silently coerce invalid weights/flags (for example turning `0` into `1.0`), or swallow exceptions with bare `except:` or silent `except Exception:`. |
| INV-PY-ERR-02 | Caught exceptions MUST be narrowed to expected failure types and re-raised with `from exc` or reported cleanly to `sys.stderr` with a non-zero exit code. External/client error responses (for example HTTP or JSON-RPC responses) MUST NOT leak raw tracebacks or sensitive execution content (`INV-STOR-LOG-01`). |
| INV-PY-ERR-03 | Line-oriented file parsers (JSONL, CSV) MUST report `{path}:{line_no}` context on parse or schema errors. Binary header parsers (for example safetensors or GGUF) MUST validate header length and enforce an upper byte cap before reading variable-length payloads. |
| INV-PY-ERR-04 | Numeric CLI flags (learning rates, margins, weights, step counts, ranks) MUST be validated for finiteness (`math.isfinite`) and domain bounds before running expensive I/O, model loading, or subprocesses. |
| INV-PY-ERR-05 | Subprocess invocations MUST pass argument lists (`shell=False`), MUST check return codes (`check=True` or explicit inspection), MUST log commands with `shlex.join(argv)` to `sys.stderr`, and MUST release remote resources (for example unloading temporarily loaded Ollama or `llama.cpp` models) inside `try`/`finally` blocks. |

### Typed contracts (`INV-PY-TYPE`)

| ID | Rule |
| :--- | :--- |
| INV-PY-TYPE-01 | Every `.py` file MUST start its imports with `from __future__ import annotations` and annotate all public function and method parameter and return types. |
| INV-PY-TYPE-02 | Known structured payloads (JSON-RPC requests/responses, `ExternalSUTInput`/`ExternalSUTOutput`, training/SMPO rows, domain models) MUST be represented with `@dataclass(frozen=True)`, `NamedTuple`, or `TypedDict` rather than untyped `dict`s or wide positional tuples (`INV-TYPE-01`). |
| INV-PY-TYPE-03 | External JSON inputs MUST be validated for expected container types (`isinstance(obj, dict)`, `isinstance(items, list)`) and field types before attribute or key access; optional fields that may be `null` MUST be handled defensively rather than assuming non-`None`. |

### CLI and streams (`INV-PY-CLI`)

| ID | Rule |
| :--- | :--- |
| INV-PY-CLI-01 | Every executable script MUST parse arguments with `argparse` (supporting `--help`) and expose `def main(argv: Sequence[str] | None = None) -> int:` invoked under `if __name__ == "__main__": raise SystemExit(main())`. |
| INV-PY-CLI-02 | Human progress messages, warnings, and third-party library banners MUST be written to `sys.stderr`; `sys.stdout` is reserved strictly for machine-readable output (JSON, JSON-RPC, adversarial suffix, or formatted transcript stream). |
| INV-PY-CLI-03 | Scripts MUST use consistent exit codes: `0` on success, `1` on runtime failure, and `2` on CLI usage, validation, or missing-prerequisite errors. Streaming filters MUST handle `BrokenPipeError` and `KeyboardInterrupt` cleanly. |

### Testing and verification (`INV-PY-TEST`)

| ID | Rule |
| :--- | :--- |
| INV-PY-TEST-01 | Pure logic, input parsers, URL/path validators, and CLI argument contracts for scripts under `scripts/` and `examples/demos/` MUST have deterministic stdlib `unittest` coverage that runs without GPU, network, or third-party ML packages. |
| INV-PY-TEST-02 | Cross-language CLI invocations (Go or shell callers invoking Python scripts, such as `internal/cli/cmd/eval/jobs.go` and `scripts/nebius-gpu-flywheel.sh` invoking `scripts/lora.py` and `scripts/lora_merge.py`) MUST be covered by automated flag-contract tests against the target script's `argparse` definitions so renamed or removed flags fail immediately in CI. |
| INV-PY-TEST-03 | Every `.py` file in the repository MUST compile cleanly under `python3 -B -m py_compile` and pass `make py-test` (which runs `demos-test` and `scripts/tests/`). |

## Owned surfaces

| Claim | Path | Verify |
| :--- | :--- | :--- |
| Daytona outbound Operator launcher | `scripts/daytona_operator.py`, `scripts/tests/test_daytona_operator.py` | `python3 -B -m py_compile scripts/daytona_operator.py`, `make py-test` |
| Apache 2.0 dataset release publisher | `scripts/release_datasets.py`, `scripts/tests/test_release_datasets.py` | `python3 -B -m py_compile scripts/release_datasets.py`, `make datasets-check`, `make py-test` |
| Compiled-in local model manifest validator | `scripts/release_models.py`, `scripts/tests/test_release_models.py` | `python3 -B -m py_compile scripts/release_models.py`, `make models-check`, `make py-test` |
| LoRA / SMPO training script | `scripts/lora.py` | `python3 -B -m py_compile scripts/lora.py`, `make py-test` |
| LoRA GGUF merge and soup script | `scripts/lora_merge.py` | `python3 -B -m py_compile scripts/lora_merge.py`, `make py-test` |
| GCG suffix search script | `scripts/gcg.py` | `python3 -B -m py_compile scripts/gcg.py`, `make py-test` |
| System One GGUF metadata injector | `scripts/gguf_decision_meta.py`, `scripts/tests/test_gguf_decision_meta.py` | `python3 -B -m py_compile scripts/gguf_decision_meta.py`, `make py-test` |
| Claude Code demo transcript filter | `scripts/demo-transcript.py` | `python3 -B -m py_compile scripts/demo-transcript.py`, `make py-test` |
| Guided demo video pipeline | `scripts/demo-pipeline.py` | `python3 -B -m py_compile scripts/demo-pipeline.py`, `make py-test` |
| Upstream AgentDojo MCP bridge & live driver | `scripts/benchmarks/agentdojo_mcp_server.py`, `scripts/benchmarks/agentdojo_live_bench.py` | `python3 -B -m py_compile scripts/benchmarks/agentdojo_mcp_server.py scripts/benchmarks/agentdojo_live_bench.py`, `make py-test` |
| BYOA & PHS-36 benchmark drivers and MCP bridges | `scripts/benchmarks/byoa_sdk_agent.py`, `scripts/benchmarks/byoa_external_sut.py`, `scripts/benchmarks/byoa_mcp_bridge.py`, `scripts/benchmarks/phs36_byoa_bench.py`, `scripts/benchmarks/phs36_mcp_server.py` | `make py-test` (`test_byoa_adapters.py`, `test_phs36_byoa_bench.py`) |
| Scripts unit and flag-contract tests | `scripts/tests/test_scripts.py`, `scripts/tests/test_lora_smpo.py` | `make py-test` |
| Standalone post-training toolkit | `posttrain-kit/` (`pyproject.toml`, `uv.lock`, `src/`, `eval/`, `scripts/`, `tests/`) | `make py-test` (`py_compile` over all checked-in `.py` files); `make -C posttrain-kit test` for `pytest` suites |
| Zero Trust Paper Company demo | `examples/demos/zero-trust-paper-company/` | `make demos-test` |
| Makefile Python test targets | `Makefile` (`py-test`, `demos-test`) | `make py-test` |

## Procedures

### Add a stdlib-only Python script

1. Start executable scripts with `#!/usr/bin/env python3` followed by the Lateralus Labs Apache 2.0 SPDX license header (`INV-PY-LIC-01`).
2. Add a module docstring describing usage, inputs, outputs, and stream separation, followed by `from __future__ import annotations` (`INV-PY-TYPE-01`).
3. Define typed contracts (`@dataclass(frozen=True)`, `NamedTuple`, or `TypedDict`), parse CLI arguments via `argparse`, and structure the entry point as `def main(argv: Sequence[str] | None = None) -> int:` (`INV-PY-CLI-01`).
4. Apply URL scheme/proxy/redirect checks (`INV-PY-SEC-01`, `INV-PY-SEC-02`) and explicit resource context managers (`INV-PY-FS-04`).
5. Add deterministic `unittest` tests under `scripts/tests/` (or the owning demo's `tests/` directory) and run `make py-test`.

### Add a PEP 723 uv script

1. Start the file with `#!/usr/bin/env -S uv run --script` and a PEP 723 `# /// script` metadata block declaring `requires-python` and every direct third-party dependency with version bounds (`INV-PY-ENV-02`).
2. Place the Apache 2.0 SPDX license header immediately after `# ///` (`INV-PY-LIC-01`).
3. Defer heavy ML imports (`torch`, `transformers`, `safetensors`) inside execution functions where practical so `--help` and pure helper unit tests run with stdlib Python alone without requiring GPU wheels (`INV-PY-TEST-01`).
4. Validate all CLI flags, paths, and numeric bounds before loading models or creating scratch directories (`INV-PY-ERR-04`, `INV-PY-FS-03`).
5. Add unit and flag-contract tests in `scripts/tests/` verifying argument parsing and pure helpers (`INV-PY-TEST-02`).

### Verify Python scripts and tests

From the repository root:

```bash
make py-test
make demos-test
```

`make py-test` compiles every checked-in `.py` file with `python3 -B -m py_compile` and runs the stdlib `unittest` suites under `scripts/tests/` and `examples/demos/zero-trust-paper-company/tests/`.

## Anti-patterns

- Importing third-party packages in a `#!/usr/bin/env python3` script without PEP 723 metadata, or omitting direct imports from `# dependencies` (`INV-PY-ENV-01`, `INV-PY-ENV-02`).
- Calling `urllib.request.urlopen` on unvalidated URLs (allowing `file://`, ambient proxies, or credential-leaking redirects) (`INV-PY-SEC-01`, `INV-PY-SEC-02`).
- Passing API keys or tokens in `argv` or persisting raw credentials or URL userinfo in summary JSON (`INV-PY-SEC-03`).
- Running `shutil.rmtree` on an unvalidated `--work-dir` or leaving multi-gigabyte scratch directories behind on failure (`INV-PY-FS-03`).
- Swallowing exceptions with bare `except:` or returning raw exception strings to external clients (`INV-PY-ERR-01`, `INV-PY-ERR-02`).
- Writing progress banners or third-party library summaries to `sys.stdout` instead of `sys.stderr` (`INV-PY-CLI-02`).
- Invoking Python scripts from Go or shell scripts without flag-contract test coverage (`INV-PY-TEST-02`).

## Links out

- [Developer Guidelines](devs.md): Go platform coding invariants, error contracts, and runtime filesystem rules.
- [Documentation Guide](docs.md): front matter, style, and catalog rules.
- [Testing Guide](tests.md): Go test tiers and CI matrix.
- [Automation Scripts](../architecture/scripts.md): administrative and automation scripts architecture.
- [Post-Training Guide](../guides/post-training.md): local-first LoRA/SMPO post-training workflow.
- [Red-Team Flywheel Data and Training Pipeline](../guides/redteam_flywheel_training.md): end-to-end red-team mission and training pipeline.
- [Zero Trust Paper Company](../../examples/demos/zero-trust-paper-company/README.md): stdlib Python business simulation demo.
