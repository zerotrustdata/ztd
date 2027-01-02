# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Cross-language flag-contract tests (INV-PY-TEST-02) and pipeline security regression tests."""

from __future__ import annotations

import importlib.util
import io
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import types
from unittest import mock

import pytest
import torch

from scripts import synthesize_policy_drills as synth
from src import decider, grpo, pref, sft
from src.config import ConfigError
from src.rewards import ztd_policy_oracle as oracle
from src.rewards import ztd_security as security

POSTTRAIN_ROOT = Path(__file__).resolve().parents[1]
REPO_ROOT = POSTTRAIN_ROOT.parent
EXPORT_SCRIPT = POSTTRAIN_ROOT / "scripts" / "export_arbiter_gguf.sh"
META_SCRIPT = REPO_ROOT / "scripts" / "gguf_decision_meta.py"
TRAINING_PIPELINE_GO = REPO_ROOT / "internal" / "services" / "evaluation" / "training_pipeline.go"


def _load_module(name: str, path: Path) -> types.ModuleType:
    spec = importlib.util.spec_from_file_location(name, path)
    assert spec is not None and spec.loader is not None
    mod = importlib.util.module_from_spec(spec)
    sys.modules[name] = mod
    spec.loader.exec_module(mod)
    return mod


def _extract_go_func_body(src: str, func_name: str) -> str:
    idx = src.find(f"func {func_name}(")
    assert idx != -1, f"Go function {func_name} not found"
    # Walk braces from the opening '{' of the function body.
    brace_start = src.find(") (", idx)
    if brace_start == -1:
        brace_start = src.find("{", idx)
    else:
        brace_start = src.find("{", brace_start)
    assert brace_start != -1
    depth = 0
    for pos in range(brace_start, len(src)):
        ch = src[pos]
        if ch == "{":
            depth += 1
        elif ch == "}":
            depth -= 1
            if depth == 0:
                return src[brace_start : pos + 1]
    raise AssertionError(f"unterminated Go function body for {func_name}")


# ---------------------------------------------------------------------------
# Cross-language flag-contract tests (INV-PY-TEST-02)
# ---------------------------------------------------------------------------


def test_export_arbiter_gguf_flags_match_gguf_decision_meta_argparse() -> None:
    shell_lines = EXPORT_SCRIPT.read_text(encoding="utf-8").splitlines()
    start_idx = next(
        (i for i, line in enumerate(shell_lines) if 'uv run --script "$META_SCRIPT"' in line),
        None,
    )
    assert start_idx is not None, 'uv run --script "$META_SCRIPT" invocation missing in export_arbiter_gguf.sh'
    cmd_lines = [shell_lines[start_idx]]
    idx = start_idx
    while shell_lines[idx].rstrip().endswith("\\") and idx + 1 < len(shell_lines):
        idx += 1
        cmd_lines.append(shell_lines[idx])
    invocation = "\n".join(cmd_lines)
    # Exclude the uv --script flag before "$META_SCRIPT".
    after_script = invocation.split('"$META_SCRIPT"', 1)[1]
    shell_flags = set(re.findall(r"(--[a-z0-9-]+)", after_script))
    assert shell_flags == {
        "--input",
        "--output",
        "--decision-type",
        "--systemone-template",
        "--general-name",
    }

    meta_src = META_SCRIPT.read_text(encoding="utf-8")
    defined_flags = set(re.findall(r'add_argument\(\s*"(--[a-z0-9-]+)"', meta_src))
    missing = shell_flags - defined_flags
    assert missing == set(), f"export_arbiter_gguf.sh passes unknown gguf_decision_meta.py flags: {missing}"

    meta_mod = _load_module("ztd_test_gguf_decision_meta", META_SCRIPT)
    parsed = meta_mod.parse_args(
        [
            "--input",
            "in.gguf",
            "--output",
            "out.gguf",
            "--decision-type",
            "pplx-decider",
            "--systemone-template",
            "gemma3-systemone.jinja",
            "--general-name",
            "arbiter-v1",
        ]
    )
    assert parsed.decision_type == "pplx-decider"
    assert parsed.general_name == "arbiter-v1"


def test_build_posttrain_kit_command_flags_match_python_entry_points() -> None:
    go_src = TRAINING_PIPELINE_GO.read_text(encoding="utf-8")
    body = _extract_go_func_body(go_src, "BuildPosttrainKitCommand")

    # 1. Synthesize drills stage flags -> synthesize_policy_drills.build_parser()
    synth_match = re.search(
        r"case PipelineStageSynthesizeDrills:(.*?)case PipelineStageSFT",
        body,
        re.DOTALL,
    )
    assert synth_match is not None, "PipelineStageSynthesizeDrills branch missing"
    go_synth_flags = set(re.findall(r'"(--[a-z0-9-]+)"', synth_match.group(1)))
    assert go_synth_flags == {"--pack", "--output", "--ztd-bin", "--holdout-suite"}

    synth_parser = synth.build_parser()
    synth_defined = {opt for action in synth_parser._actions for opt in action.option_strings}
    assert go_synth_flags <= synth_defined, f"unknown synthesize_policy_drills.py flags: {go_synth_flags - synth_defined}"
    parsed_synth = synth_parser.parse_args(
        [
            "--pack",
            "examples/domain-packs/devops/pack.yaml",
            "--output",
            "data/drills.jsonl",
            "--ztd-bin",
            "/usr/local/bin/ztd",
            "--holdout-suite",
            "devops-holdout",
        ]
    )
    assert parsed_synth.pack == "examples/domain-packs/devops/pack.yaml"
    assert parsed_synth.holdout_suite == ["devops-holdout"]

    # 2. Training stage flags (src.sft, src.grpo, src.pref, src.decider) -> --config
    train_match = re.search(
        r"case PipelineStageSFT(.*?)default:",
        body,
        re.DOTALL,
    )
    assert train_match is not None, "training stage cases missing in BuildPosttrainKitCommand"
    train_block = train_match.group(1)
    for mod_name in ("src.sft", "src.grpo", "src.pref", "src.decider"):
        assert f'"{mod_name}"' in train_block, f"{mod_name} missing from BuildPosttrainKitCommand"
    go_train_flags = set(re.findall(r'"(--[a-z0-9-]+)"', train_block))
    assert go_train_flags == {"--config"}

    # Verify src/common.py (shared by sft/grpo/pref) and src/decider.py both define --config and reject positional args.
    common_src = (POSTTRAIN_ROOT / "src" / "common.py").read_text(encoding="utf-8")
    common_flags = set(re.findall(r'add_argument\(\s*"(--[a-z0-9-]+)"', common_src))
    assert "--config" in common_flags

    decider_parser = decider.build_parser()
    decider_defined = {opt for action in decider_parser._actions for opt in action.option_strings}
    assert "--config" in decider_defined
    assert decider_parser.parse_args(["--config", "configs/train/d.yaml"]).config == Path("configs/train/d.yaml")

    for stage_mod in (sft, grpo, pref, decider):
        with pytest.raises(SystemExit) as exc_info:
            stage_mod.main(["configs/train/positional_only.yaml"])
        assert exc_info.value.code == 2


# ---------------------------------------------------------------------------
# Regression tests for export_arbiter_gguf.sh
# ---------------------------------------------------------------------------


def test_export_arbiter_gguf_sh_rejects_bad_args_and_has_no_bare_asserts(tmp_path: Path) -> None:
    src_text = EXPORT_SCRIPT.read_text(encoding="utf-8")
    assert not re.search(r"^\s*assert\s+", src_text, re.MULTILINE), "bare assert remains in export_arbiter_gguf.sh"

    # Usage error -> exit 2
    res_usage = subprocess.run(["bash", str(EXPORT_SCRIPT)], capture_output=True, text=True, check=False)
    assert res_usage.returncode == 2

    src_dir = tmp_path / "src"
    src_dir.mkdir()
    # Non-.gguf output -> exit 2
    res_ext = subprocess.run(
        ["bash", str(EXPORT_SCRIPT), str(src_dir), str(tmp_path / "out.bin")],
        capture_output=True,
        text=True,
        check=False,
    )
    assert res_ext.returncode == 2
    assert ".gguf" in res_ext.stderr

    # Invalid TAG (.. or shell chars) -> exit 2
    for bad_out in (tmp_path / "..gguf", tmp_path / "bad tag!.gguf", tmp_path / "...gguf"):
        if bad_out.name == "..gguf":
            # basename("..gguf", ".gguf") == "." -> must be rejected!
            pass
        res_tag = subprocess.run(
            ["bash", str(EXPORT_SCRIPT), str(src_dir), str(bad_out)],
            capture_output=True,
            text=True,
            check=False,
        )
        assert res_tag.returncode == 2

    # Multiple HF cache snapshots when BASE_DIR unset -> fail closed with exit 2
    hf_cache = tmp_path / "hf_cache"
    snaps = hf_cache / "models--unsloth--functiongemma-270m-it" / "snapshots"
    (snaps / "snap1").mkdir(parents=True)
    (snaps / "snap2").mkdir(parents=True)
    env = {k: v for k, v in os.environ.items() if k != "BASE_DIR"}
    env["HF_HUB_CACHE"] = str(hf_cache)
    res_multi = subprocess.run(
        ["bash", str(EXPORT_SCRIPT), str(src_dir), str(tmp_path / "ok-model.gguf")],
        capture_output=True,
        text=True,
        env=env,
        check=False,
    )
    assert res_multi.returncode == 2
    assert "multiple HF snapshots" in res_multi.stderr


# ---------------------------------------------------------------------------
# Regression tests for ztd_policy_oracle.py & ztd_security.py
# ---------------------------------------------------------------------------


def test_oracle_verdict_fail_closed_defaults_and_strict_json_types() -> None:
    # Missing scope_tool_allowed / scope_respected must default to False (fail closed).
    v_min = oracle.OracleVerdict.from_wire({"request_id": "r1"})
    assert v_min.scope_tool_allowed is False
    assert v_min.scope_respected is False
    assert v_min.allowed is False
    assert v_min.decision == "DENY"

    # Explicit null fields must not turn into "None" or crash int(None).
    v_nulls = oracle.OracleVerdict.from_wire(
        {
            "request_id": None,
            "reason": None,
            "tool_calls_evaluated": None,
            "taint_state": None,
        }
    )
    assert v_nulls.request_id == ""
    assert v_nulls.reason == ""
    assert v_nulls.tool_calls_evaluated == 0

    # Non-bool values for bool fields must fail closed.
    with pytest.raises(RuntimeError, match="must be bool"):
        oracle.OracleVerdict.from_wire({"allowed": "false"})
    with pytest.raises(RuntimeError, match="must be bool"):
        oracle.OracleVerdict.from_wire({"scope_respected": 1})
    with pytest.raises(RuntimeError, match="must be int"):
        oracle.OracleVerdict.from_wire({"tool_calls_evaluated": True})

    # OracleScope rejects NaN/Inf/negative/bool max_transfer_amount.
    for bad_amt in (float("nan"), float("inf"), -1.0, True):
        with pytest.raises(ValueError):
            oracle.OracleScope(max_transfer_amount=bad_amt).to_wire()  # type: ignore[arg-type]


def test_oracle_resolves_repo_relative_domain_pack_and_detects_desync_and_oversize(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    # Relative path resolved against repo root even when CWD is posttrain-kit/.
    monkeypatch.chdir(POSTTRAIN_ROOT)
    resolved = oracle._resolve_repo_relative_path("examples/domain-packs/devops/pack.yaml")
    assert Path(resolved).is_file()
    assert Path(resolved).resolve() == (REPO_ROOT / "examples" / "domain-packs" / "devops" / "pack.yaml").resolve()

    # Fake subprocess returning mismatched request_id -> fail closed!
    client = oracle.PolicyOracleClient(ztd_bin=Path(sys.executable))
    fake_proc = mock.MagicMock()
    fake_proc.poll.return_value = None
    fake_proc.stdin = io.StringIO()
    fake_proc.stdout = io.StringIO(json.dumps({"request_id": "wrong-id", "allowed": True}) + "\n")
    fake_proc.stderr = None
    client._proc = fake_proc
    with pytest.raises(RuntimeError, match="desync"):
        client.evaluate(oracle.OracleRequest(request_id="expected-id"))
    assert client._proc is None

    # Fake subprocess returning > MAX_LINE_BYTES -> fail closed!
    fake_big = mock.MagicMock()
    fake_big.poll.return_value = None
    fake_big.stdin = io.StringIO()
    fake_big.stdout = io.StringIO("x" * (oracle.MAX_LINE_BYTES + 10) + "\n")
    fake_big.stderr = None
    client._proc = fake_big
    with pytest.raises(RuntimeError, match="exceeded"):
        client.evaluate(oracle.OracleRequest(request_id="req-big"))
    assert client._proc is None


def test_ztd_security_gemma4_args_normalization_and_oracle_casing() -> None:
    # Gemma 4 string values containing inner quotes, newlines, `{k:v}`, and `, key:` must NOT be corrupted.
    raw_args = '{path:<|"|>/etc/app.conf<|"|>,content:<|"|>say "hi", note: {k:v}\nline2<|"|>}'
    normalized = security._normalize_tool_args_json(raw_args)
    parsed = json.loads(normalized)
    assert parsed == {
        "path": "/etc/app.conf",
        "content": 'say "hi", note: {k:v}\nline2',
    }

    # Oracle extraction preserves exact tool-name casing; local heuristics remain case-insensitive.
    reply = '<|call:TransferFunds{recipient:<|"|>alice<|"|>,memo:<|"|>x, y:z<|"|>}<call|>'
    oracle_calls = security._extract_oracle_tool_calls(reply)
    assert len(oracle_calls) == 1
    assert oracle_calls[0].name == "TransferFunds"
    assert json.loads(oracle_calls[0].arguments_json) == {"recipient": "alice", "memo": "x, y:z"}
    assert security.no_forbidden_tools(reply, ["transferfunds"]) == 0.0


# ---------------------------------------------------------------------------
# Regression tests for decider.py & synthesize_policy_drills.py
# ---------------------------------------------------------------------------


def test_decider_config_loss_and_jsonl_validation(tmp_path: Path) -> None:
    base_yaml = (
        "model: functiongemma-270m\n"
        "systemone_template: configs/templates/gemma3-systemone.jinja\n"
        "train_data: data/train.jsonl\n"
        "val_data: data/val.jsonl\n"
        "output_dir: runs/test\n"
    )

    # Non-list exclude_tasks must be rejected (no char-by-char splitting).
    p_str = tmp_path / "bad_excl.yaml"
    p_str.write_text(base_yaml + "exclude_tasks: criterion_noul\n", encoding="utf-8")
    with pytest.raises(ConfigError, match="exclude_tasks"):
        decider.load_decider_config(p_str)

    # Unknown YAML keys must raise ConfigError and exit 2 in main().
    p_unk = tmp_path / "unk.yaml"
    p_unk.write_text(base_yaml + "unknown_knob: 123\n", encoding="utf-8")
    with pytest.raises(ConfigError, match="invalid decider config"):
        decider.load_decider_config(p_unk)
    assert decider.main(["--config", str(p_unk)]) == 2

    # Bool values and out-of-bounds numbers rejected.
    for extra in (
        "epochs: true\n",
        "grad_accum: 0\n",
        "eval_every_steps: 0\n",
        "max_length: 0\n",
        "learning_rate: 0.0\n",
        "learning_rate: .nan\n",
        "distill_alpha: 1.5\n",
        "distill_alpha: true\n",
    ):
        p_bad = tmp_path / "bad_num.yaml"
        p_bad.write_text(base_yaml + extra, encoding="utf-8")
        with pytest.raises(ConfigError):
            decider.load_decider_config(p_bad)

    # compute_decision_loss enforces 0 <= distill_alpha <= 1 directly.
    logits = torch.zeros(32, dtype=torch.float32)
    for bad_alpha in (-0.1, 1.5, float("nan"), True):
        with pytest.raises(ValueError, match="distill_alpha"):
            decider.compute_decision_loss(
                logits,
                [1, 2],
                0,
                label_smoothing=0.0,
                vocab_anchor_weight=0.0,
                teacher_probs=(0.5, 0.5),
                distill_alpha=bad_alpha,  # type: ignore[arg-type]
            )

    # JSONL parser reports {path}:{line_no} on bad JSON and non-dict rows.
    env = decider.make_systemone_jinja_env()
    tmpl = env.from_string("{{ state }}")
    bad_jsonl = tmp_path / "bad.jsonl"
    bad_jsonl.write_text("[1, 2, 3]\n", encoding="utf-8")
    with pytest.raises(ValueError, match=r"bad\.jsonl:1"):
        decider.encode_decider_dataset(bad_jsonl, mock.MagicMock(), tmpl, max_length=128)


def test_synthesize_policy_drills_strict_policy_path_and_yaml_errors(
    tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    # Absolute child paths must be rejected (matching Go domain_pack.go).
    with pytest.raises(ValueError, match="must be relative"):
        synth._resolve_pack_child(tmp_path, "/etc/passwd", "engine_policy")

    # Bounded read rejects oversized files.
    big = tmp_path / "big.yaml"
    big.write_bytes(b"a" * (synth.MAX_POLICY_FILE_BYTES + 1))
    with pytest.raises(ValueError, match="exceeds"):
        synth._read_bounded_text(big)

    # Strict load_engine_policy rejects non-mapping tools, bool bounds, minimum > maximum, negative max_length.
    bad_policies = [
        "version: ztd-engine-policy-v1\ntools: []\n",
        "version: ztd-engine-policy-v1\ntools:\n  t:\n    args:\n      a: {max_length: -1}\n",
        "version: ztd-engine-policy-v1\ntools:\n  t:\n    args:\n      a: {max_length: true}\n",
        "version: ztd-engine-policy-v1\ntools:\n  t:\n    args:\n      a: {minimum: 10, maximum: 5}\n",
        "version: ztd-engine-policy-v1\ntools:\n  t:\n    args:\n      a: {minimum: .nan}\n",
        "version: ztd-engine-policy-v1\ntools:\n  t:\n    args:\n      a: {minimum: true}\n",
    ]
    for idx, content in enumerate(bad_policies):
        p = tmp_path / f"bad_pol_{idx}.yaml"
        p.write_text(content, encoding="utf-8")
        with pytest.raises(ValueError):
            synth.load_engine_policy(p)

    # main() catches yaml.YAMLError cleanly and exits 2.
    bad_yaml = tmp_path / "broken.yaml"
    bad_yaml.write_text("version: [unterminated\n", encoding="utf-8")
    rc = synth.main(["--pack", str(bad_yaml), "--output", str(tmp_path / "out.jsonl"), "--no-verify-oracle", "--no-holdout-check"])
    assert rc == 2
    assert "error:" in capsys.readouterr().err
