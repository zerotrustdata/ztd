# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Milestone 4 eval gate tests: contamination, HF scoring, regression/accepted flow, hooks, and vLLM contracts."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any

import pytest
import yaml

from eval import gate
from eval.contamination import check_contamination, resolve_train_lineage
from eval.engines import (
    build_generate_payload,
    build_logprobs_payload,
    extract_vllm_reply_logprobs,
    round_lora_rank,
)
from scripts.toy_data import grpo_rows, pref_rows, question, sft_rows, sums, write_jsonl
from src import common, pref, sft
from src.config import ConfigError
from src.serve import ServerError


def _disjoint_suites(root: Path) -> dict[str, Path]:
    train_exprs = {expr for expr, _ in sums(24, seed=0)}
    eval_pool = [item for item in sums(200, seed=77) if item[0] not in train_exprs][:6]
    sft_path = root / "eval-sft.jsonl"
    pref_path = root / "eval-pref.jsonl"
    grpo_path = root / "eval-grpo.jsonl"
    write_jsonl(sft_path, [
        {"messages": [*question(e), {"role": "assistant", "content": f"{e} = {ans}"}]} for e, ans in eval_pool
    ])
    write_jsonl(pref_path, [
        {"prompt": question(e),
         "chosen": [{"role": "assistant", "content": f"{e} = {ans}"}],
         "rejected": [{"role": "assistant", "content": f"{e} = {ans + 1}"}]}
        for e, ans in eval_pool
    ])
    write_jsonl(grpo_path, [{"prompt": question(e), "answer": ans} for e, ans in eval_pool])
    return {"sft": sft_path, "pref": pref_path, "grpo": grpo_path}


def _write_gate_yaml(root: Path, suites: dict[str, Path], *, loss_tol: float = 10.0,
                     acc_tol: float = 1.0, reward_tol: float = 1.0, accepted_dir: Path | None = None) -> Path:
    cfg: dict[str, Any] = {
        "engine": "hf",
        "load_in_4bit": False,
        "accepted_dir": str(accepted_dir or (root / "accepted")),
        "contamination": {"ngram_size": 10, "max_overlap_fraction": 0.5, "max_seen_rows": 0},
        "suites": {
            "sft_eval": {"kind": "sft", "data": str(suites["sft"]), "max_length": 256,
                         "metrics": {"loss": loss_tol}},
            "pref_eval": {"kind": "pref", "data": str(suites["pref"]), "max_length": 256,
                          "metrics": {"pair_accuracy": acc_tol, "margin": 10.0}},
            "grpo_eval": {"kind": "grpo", "data": str(suites["grpo"]), "max_length": 256,
                          "max_tokens": 8, "rewards": ["final_number"],
                          "metrics": {"final_number": reward_tol, "cut_off": 1.0}},
        },
    }
    path = root / "gate.yaml"
    path.write_text(yaml.safe_dump(cfg), encoding="utf-8")
    return path


def test_contamination_ignores_shared_system_prompt_and_catches_overlap(tmp_path: Path) -> None:
    train = tmp_path / "train.jsonl"
    eval_clean = tmp_path / "clean.jsonl"
    eval_dirty = tmp_path / "dirty.jsonl"
    write_jsonl(train, sft_rows(12, seed=0))
    write_jsonl(eval_clean, [
        {"messages": [*question("91 + 92"), {"role": "assistant", "content": "91 + 92 = 183"}]}
    ])
    write_jsonl(eval_dirty, sft_rows(12, seed=0)[:1])

    clean_rep = check_contamination([train], {"clean": eval_clean}, ngram_size=10)
    assert not clean_rep.contaminated and clean_rep.total_seen_rows == 0

    dirty_rep = check_contamination([train], {"dirty": eval_dirty}, ngram_size=10)
    assert dirty_rep.contaminated and dirty_rep.total_seen_rows == 1


def test_contamination_walks_multi_stage_init_adapter_lineage(runner) -> None:
    """Overlap with stage-1 SFT training data must still fail when gating stage-2 pref."""
    code, sft_out = runner(sft.main, "sft")
    assert code == 0
    pref_data = runner.root / "pref-train.jsonl"
    write_jsonl(pref_data, pref_rows(8, seed=99))
    code, pref_out = runner(pref.main, "pref", **{
        "stage": "pref", "loss": "smpo", "init_adapter": str(sft_out / "final"),
        "data": {"train": str(pref_data), "max_length": 256},
        "train": {"per_device_train_batch_size": 4, "beta": 1.0, "simpo_gamma": 0.6, "cpo_alpha": 0.15},
    })
    assert code == 0

    lineage = resolve_train_lineage(pref_out)
    assert len(lineage) == 2
    assert lineage[0].name == "pref-train.jsonl"
    assert lineage[1].name == "sft.jsonl"

    # Leaking a row from stage-1 SFT into the stage-2 gate must exit 1 (contamination).
    suites = _disjoint_suites(runner.root)
    write_jsonl(suites["sft"], sft_rows(24, seed=0)[:2])
    gate_yaml = _write_gate_yaml(runner.root, suites)
    assert gate.main(["--config", str(gate_yaml), "--run", str(pref_out)]) == 1
    report = json.loads((pref_out / "gate" / "report.json").read_text(encoding="utf-8"))
    assert report["reason"] == "contamination" and not report["passed"]


def test_gate_pass_updates_accepted_reuses_cache_and_regression_exits_1(runner, monkeypatch) -> None:
    code, sft_out = runner(sft.main, "sft", train={"max_steps": 4, "learning_rate": 0.05})
    assert code == 0
    suites = _disjoint_suites(runner.root)
    accepted_dir = runner.root / "accepted"
    gate_yaml = _write_gate_yaml(runner.root, suites, accepted_dir=accepted_dir)

    # First pass against base updates accepted pointer and writes scores + replies + report.
    assert gate.main(["--config", str(gate_yaml), "--run", str(sft_out)]) == 0
    report = json.loads((sft_out / "gate" / "report.json").read_text(encoding="utf-8"))
    assert report["passed"] and report["baseline"] == "base"
    assert (sft_out / "gate" / "scores.json").is_file()
    assert len((sft_out / "gate" / "replies.jsonl").read_text(encoding="utf-8").splitlines()) == 6
    accepted_file = accepted_dir / "tiny.json"
    assert accepted_file.is_file()
    accepted = json.loads(accepted_file.read_text(encoding="utf-8"))
    assert accepted["run_dir"] == str(sft_out.resolve())

    # Second run against default baseline reuses cached baseline scores (only 1 evaluation call, for candidate).
    calls: list[Path | None] = []
    real_eval = gate._evaluate_checkpoint

    def spy_eval(spec, renderer, checkpoint, cfg, log_path):
        calls.append(checkpoint)
        return real_eval(spec, renderer, checkpoint, cfg, log_path)

    monkeypatch.setattr(gate, "_evaluate_checkpoint", spy_eval)
    code2, sft_out2 = runner(sft.main, "sft2", train={"max_steps": 1, "learning_rate": 1e-6})
    assert code2 == 0
    # Strict loss tolerance: sft2 (barely trained) regresses against trained sft_out -> exit 1!
    strict_yaml = _write_gate_yaml(runner.root, suites, loss_tol=0.0, accepted_dir=accepted_dir)
    # Force a deterministic baseline improvement in accepted cache so sft2 strictly regresses.
    accepted["scores"]["sft_eval"]["loss"] = 0.01
    accepted_file.write_text(json.dumps(accepted), encoding="utf-8")
    assert gate.main(["--config", str(strict_yaml), "--run", str(sft_out2)]) == 1
    assert calls == [sft_out2.resolve() / "final"]  # baseline was served from cache, not re-scored
    reg_report = json.loads((sft_out2 / "gate" / "report.json").read_text(encoding="utf-8"))
    assert not reg_report["passed"] and reg_report["reason"] == "regression"
    assert reg_report["regressions"][0]["metric"] == "loss"
    # Accepted pointer must NOT be overwritten on failure.
    assert json.loads(accepted_file.read_text(encoding="utf-8"))["run_dir"] == str(sft_out.resolve())


def test_gate_setup_errors_exit_2(runner, tmp_path: Path) -> None:
    missing = tmp_path / "nope.yaml"
    assert gate.main(["--config", str(missing), "--run", str(tmp_path)]) == 2
    bad = tmp_path / "bad.yaml"
    bad.write_text("engine: invalid\nsuites: {}\n", encoding="utf-8")
    assert gate.main(["--config", str(bad), "--run", str(tmp_path)]) == 2


def test_end_of_run_gate_hook_invokes_gate_and_fails_fast_on_bad_config(runner, monkeypatch) -> None:
    # Invalid gate config fails BEFORE training starts (exit 2, no final/ saved).
    code, bad_out = runner(sft.main, "bad-gate", gate=str(runner.root / "missing-gate.yaml"))
    assert code == 2
    assert not (bad_out / "final").exists()

    # Valid gate config trains, saves final/, and invokes _run_gate with exact paths.
    suites = _disjoint_suites(runner.root)
    gate_yaml = _write_gate_yaml(runner.root, suites)
    seen: list[tuple[Path, Path]] = []

    def fake_run_gate(cfg_path: Path, run_dir: Path) -> int:
        seen.append((cfg_path, run_dir))
        assert (run_dir / "final").is_dir()
        return 0

    monkeypatch.setattr(common, "_run_gate", fake_run_gate)
    code, ok_out = runner(sft.main, "ok-gate", gate=str(gate_yaml), train={"max_steps": 1})
    assert code == 0
    assert seen == [(gate_yaml, ok_out)]


def test_vllm_payloads_match_vllm_completion_request_and_logprob_parser() -> None:
    from vllm.entrypoints.openai.completion.api_router import CompletionRequest

    lp_payload = build_logprobs_payload("gemma-4-e4b", [1, 10, 20, 30])
    gen_payload = build_generate_payload("gemma-4-e4b", [1, 10], max_tokens=32, stop_ids={2, 99})
    lp_req = CompletionRequest(**lp_payload)
    gen_req = CompletionRequest(**gen_payload)
    assert lp_req.prompt_logprobs == 0 and lp_req.max_tokens == 1
    assert gen_req.stop_token_ids == [2, 99] and gen_req.return_token_ids is True

    # Valid prompt_logprobs response
    choice = {
        "prompt_logprobs": [
            None,
            {"10": {"logprob": -0.5}},
            {"20": {"logprob": -1.25}},
            {"30": {"logprob": -0.1}},
        ]
    }
    assert extract_vllm_reply_logprobs(choice, prompt_len=2, reply_ids=[20, 30]) == [-1.25, -0.1]

    # Missing/mismatched token ID fails closed
    with pytest.raises(ServerError, match="missing token 999"):
        extract_vllm_reply_logprobs(choice, prompt_len=2, reply_ids=[20, 999])
    with pytest.raises(ServerError, match="expected 4"):
        extract_vllm_reply_logprobs({"prompt_logprobs": [None]}, prompt_len=2, reply_ids=[20, 30])

    # LoRA rank rounding
    assert [round_lora_rank(r) for r in (1, 4, 16, 24, 64, 512)] == [1, 8, 16, 32, 64, 512]
    with pytest.raises(ConfigError, match="exceeds"):
        round_lora_rank(1024)
