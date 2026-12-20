# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""The preference stage end to end. The losses are checked against a calculation that shares no code with TRL."""

from __future__ import annotations

from dataclasses import replace
import math
import shutil
from pathlib import Path
from types import SimpleNamespace
from typing import Any

import pytest
import torch
from torch.nn.functional import logsigmoid

from scripts.toy_data import pref_rows, write_jsonl
from src import adapter, pref, sft
from src.adapter import ReasoningMarks, load_spec, load_tokenizer
from src.config import DataSettings
from src.data import DataError
from src.metrics import read_metrics
from src.pref import Pair, load_pairs, orpo_loss, smpo_loss
from src.render import Renderer
from tests.training.helpers import same, untimed, weights

SIMPO = {"beta": 2.0, "simpo_gamma": 1.0, "cpo_alpha": 0.2}
SMPO = {"beta": 2.0, "simpo_gamma": 0.6, "cpo_alpha": 0.15}
SETTINGS = {"dpo": {"beta": 0.3}, "simpo": SIMPO, "smpo": SMPO, "orpo": {"beta": 0.4}}


def pairs_file(root: Path, loss: str, count: int = 8) -> Path:
    """Toy pairs, half of them weighted 0.5. dpo cannot weight pairs, so its file has no weights."""
    rows = pref_rows(count, seed=0)
    path = root / f"pref-{loss}.jsonl"
    write_jsonl(path, [{k: v for k, v in row.items() if k != "weight"} for row in rows] if loss == "dpo" else rows)
    return path


def run_pref(runner, name: str, loss: str, *flags: str, train: dict[str, Any] | None = None,
             **changes: Any) -> tuple[int, Path]:
    data = str(pairs_file(runner.root, loss))
    return runner(pref.main, name, *flags, **{
        "stage": "pref", "loss": loss, "data": {"train": data, "eval": data, "max_length": 256},
        "train": {"per_device_train_batch_size": 8, "per_device_eval_batch_size": 8, **SETTINGS[loss], **(train or {})},
        **changes})


def load(repo: str, adapter: Path | None) -> torch.nn.Module:
    from peft import PeftModel
    from transformers import AutoModelForCausalLM

    model = AutoModelForCausalLM.from_pretrained(repo, dtype=torch.float32)
    return (PeftModel.from_pretrained(model, adapter) if adapter else model).eval()


@torch.no_grad()
def reply_logprobs(model: torch.nn.Module, prompt: list[int], reply: list[int]) -> torch.Tensor:
    """Log-probability of each reply token, one unpadded sequence at a time."""
    logits = model(input_ids=torch.tensor([prompt + reply])).logits[0, len(prompt) - 1:-1]
    return logits.log_softmax(-1)[torch.arange(len(reply)), torch.tensor(reply)]


def expected_loss(loss: str, pairs: list[Pair], policy: torch.nn.Module, start: torch.nn.Module, *,
                  thought_weight: float = 1.0) -> float:
    def pref_logp(lps: torch.Tensor, action_start: int) -> torch.Tensor:
        if thought_weight == 1.0 or action_start <= 0 or action_start >= lps.shape[0]:
            return lps.mean()
        w = torch.ones_like(lps)
        w[:action_start] = thought_weight
        return (lps * w).sum() / w.sum()

    terms, chosen_tokens = [], []
    for pair in pairs:
        chosen = reply_logprobs(policy, pair.prompt_ids, pair.chosen_ids)
        rejected = reply_logprobs(policy, pair.prompt_ids, pair.rejected_ids)
        chosen_tokens.append(chosen)
        c_lp = pref_logp(chosen, pair.chosen_action_start)
        r_lp = pref_logp(rejected, pair.rejected_action_start)
        if loss == "dpo":
            before = [reply_logprobs(start, pair.prompt_ids, ids).sum()
                      for ids in (pair.chosen_ids, pair.rejected_ids)]
            margin = 0.3 * ((chosen.sum() - before[0]) - (rejected.sum() - before[1]))
            terms.append(pair.weight * -logsigmoid(margin))
        elif loss == "simpo":
            margin = 2.0 * (c_lp - r_lp) - 1.0
            terms.append(pair.weight * -logsigmoid(margin))
        elif loss == "smpo":
            scaled = 2.0 * (c_lp - r_lp - 0.6 * pair.weight)
            terms.append(pair.weight * torch.relu(-scaled).pow(2))
        else:
            odds = [p / (1 - p) for p in (c_lp.exp(), r_lp.exp())]
            margin = torch.log(odds[0] / odds[1])
            terms.append(pair.weight * 0.4 * -logsigmoid(margin))
    likelihood = {"dpo": 0.0, "simpo": 0.2, "smpo": 0.15, "orpo": 1.0}[loss]
    return float(torch.stack(terms).mean() - likelihood * torch.cat(chosen_tokens).mean())


@pytest.mark.parametrize("loss", list(SETTINGS))
def test_the_loss_is_the_one_documented(runner, tiny_spec, renderer, loss) -> None:
    """Covers the tokens, the mask, the pair weights, the formula and, for dpo, which model is the reference."""
    _, first = runner(sft.main, "sft")
    start = first / "final"
    code, out = run_pref(runner, "run", loss, init_adapter=str(start))
    assert code == 0
    settings = DataSettings("", max_length=256)
    pairs = load_pairs(pairs_file(runner.root, loss), renderer, settings, weighted=loss != "dpo")
    assert len({pair.weight for pair in pairs}) == (1 if loss == "dpo" else 2)
    rows = read_metrics(out / "metrics.jsonl")
    before, after = load(tiny_spec.repo, start), load(tiny_spec.repo, out / "final")
    assert rows[0]["loss"] == pytest.approx(expected_loss(loss, pairs, before, before), abs=2e-4)
    assert rows[-1]["eval_loss"] == pytest.approx(expected_loss(loss, pairs, after, before), abs=2e-4)
    assert rows[-1]["eval_loss"] < rows[0]["loss"] - 0.01  # so the two checks are not the same check
    if loss == "dpo":
        assert rows[0]["loss"] == pytest.approx(math.log(2), abs=2e-4)


def test_orpo_term_matches_trl() -> None:
    from trl.experimental.orpo import ORPOTrainer

    chosen, rejected = -torch.rand(16) * 3 - 1e-3, -torch.rand(16) * 3 - 1e-3
    trl_self = SimpleNamespace(beta=0.1, accelerator=SimpleNamespace(device="cpu"))
    theirs, *_ = ORPOTrainer.odds_ratio_loss(trl_self, chosen, rejected)  # TRL subtracts this from the loss
    torch.testing.assert_close(orpo_loss(chosen, rejected, 0.1), -theirs)


def test_pairs_share_the_serving_prompt(tmp_path: Path, renderer) -> None:
    rows = pref_rows(4, seed=3)
    write_jsonl(tmp_path / "d.jsonl", rows)
    pairs = load_pairs(tmp_path / "d.jsonl", renderer, DataSettings("", max_length=256), weighted=True)
    for row, pair in zip(rows, pairs, strict=True):
        assert pair.prompt_ids == renderer.prompt(row["prompt"])
        for side, ids in (("chosen", pair.chosen_ids), ("rejected", pair.rejected_ids)):
            assert renderer.tokenizer.decode(ids) == row[side][0]["content"] + "<|im_end|>"


def test_a_pair_with_one_long_reply_is_dropped_whole(tmp_path: Path, renderer, capsys) -> None:
    rows = pref_rows(9, seed=1)
    rows.append({**rows[0], "rejected": [{"role": "assistant", "content": "long " * 300}]})
    write_jsonl(tmp_path / "d.jsonl", rows)
    settings = DataSettings("", max_length=128, max_dropped_fraction=0.1)
    assert len(load_pairs(tmp_path / "d.jsonl", renderer, settings, weighted=True)) == 9
    assert "1 dropped" in capsys.readouterr().err
    stricter = DataSettings("", max_length=128, max_dropped_fraction=0.05)
    with pytest.raises(DataError, match="1 of 10 pairs do not fit"):
        load_pairs(tmp_path / "d.jsonl", renderer, stricter, weighted=True)


def test_dpo_refuses_weights_and_bad_settings_are_config_errors(runner, capsys) -> None:
    weighted = str(pairs_file(runner.root, "simpo"))
    code, _ = run_pref(runner, "weights", "dpo", data={"train": weighted, "max_length": 256})
    assert code == 2 and "pref-simpo.jsonl:2: loss dpo cannot weight pairs" in capsys.readouterr().err
    for loss in ("dpo", "simpo"):
        code, _ = run_pref(runner, f"typo-{loss}", loss, train={"simpo_gama": 1.0})
        assert code == 2 and "simpo_gama" in capsys.readouterr().err
    for loss, bad in (("dpo", {"beta": 0}), ("simpo", {"beta": 0}), ("simpo", {"simpo_gamma": -1}),
                      ("simpo", {"cpo_alpha": -0.1}), ("orpo", {"beta": -0.1})):
        code, _ = run_pref(runner, f"bad-{loss}-{next(iter(bad))}", loss, train=bad)
        assert code == 2 and f"train.{next(iter(bad))}" in capsys.readouterr().err


def test_dpo_load_best_model_at_end_restores_trained_adapter(runner) -> None:
    import json

    _, first = runner(sft.main, "sft")
    code, out = run_pref(
        runner, "best", "dpo", init_adapter=str(first / "final"),
        train={"per_device_train_batch_size": 4, "max_steps": 4, "eval_strategy": "steps", "eval_steps": 2,
               "save_steps": 2, "load_best_model_at_end": True, "metric_for_best_model": "eval_loss",
               "greater_is_better": False, "learning_rate": 0.5})
    assert code == 0
    state = json.loads((out / "checkpoint-4" / "trainer_state.json").read_text(encoding="utf-8"))
    assert same(weights(out / "final"), weights(Path(state["best_model_checkpoint"])))
    assert not same(weights(out / "final"), weights(first / "final"))


@pytest.mark.parametrize("loss", ["dpo", "simpo", "smpo"])
def test_resume_continues_as_if_never_interrupted(runner, loss) -> None:
    """For dpo this also needs the reference to be the starting adapter again, not the checkpoint."""
    _, first = runner(sft.main, "sft")
    options = {"init_adapter": str(first / "final"), "train": {"per_device_train_batch_size": 4}}
    code, out = run_pref(runner, "run", loss, **options)
    assert code == 0
    finished, metrics = weights(out / "final"), untimed(out)
    assert not same(weights(first / "final"), finished)
    assert sorted(path.name for path in (out / "final").iterdir() if path.is_dir()) == []  # no reference adapter

    shutil.rmtree(out / "final")
    shutil.rmtree(out / "checkpoint-6")
    code, _ = run_pref(runner, "run", loss, "--resume", **options)
    assert code == 0
    assert same(weights(out / "final"), finished)
    assert [row for row in untimed(out) if "loss" in row] == [row for row in metrics if "loss" in row]


def test_a_full_fine_tune_compares_against_the_pinned_revision(runner, tiny_spec, monkeypatch) -> None:
    """TRL loads this reference model itself, and would take the repo's main branch."""
    from trl.trainer import dpo_trainer

    revisions, load = [], dpo_trainer.create_model_from_path

    def spy(*args, **kwargs):
        revisions.append(kwargs.get("revision"))
        return load(*args, **kwargs)

    monkeypatch.setattr(dpo_trainer, "create_model_from_path", spy)
    code, _ = run_pref(runner, "run", "dpo", lora=None, train={"max_steps": 1})
    assert code == 0
    assert revisions == [tiny_spec.revision]


def test_smpo_loss_formula_and_zero_gradient_above_margin() -> None:
    chosen = torch.tensor([-0.5, -0.2, -1.0])
    rejected = torch.tensor([-0.7, -1.5, -1.0])
    w = torch.tensor([1.0, 1.0, 0.5])
    out = smpo_loss(chosen, rejected, beta=1.0, target_margin=0.6, weights=w)
    # Pair 0: margin 0.2 < 0.6 -> (0.4)^2 = 0.16; Pair 1: margin 1.3 >= 0.6 -> 0; Pair 2: 0.5 * (0.3)^2 = 0.045
    torch.testing.assert_close(out, torch.tensor([0.16, 0.0, 0.045]))


def test_ignore_pair_weights_overrides_weights_and_allows_dpo(runner) -> None:
    weighted = str(pairs_file(runner.root, "simpo"))
    code, _ = run_pref(runner, "dpo-ignored", "dpo",
                       data={"train": weighted, "max_length": 256, "ignore_pair_weights": True},
                       train={"max_steps": 1})
    assert code == 0


@pytest.mark.parametrize("tw", [0.2, 0.0])
def test_thought_weight_matches_independent_calculation(runner, tiny_spec, monkeypatch, tw: float) -> None:
    """With thought_weight < 1, preference logp downweights tokens up to reasoning close; SFT NLL stays uniform."""
    think_spec = replace(tiny_spec, reasoning=ReasoningMarks("<think>", "</think>"))
    monkeypatch.setattr(adapter, "load_spec", lambda _: think_spec)
    think_renderer = Renderer(think_spec, load_tokenizer(think_spec))

    rows = [
        {
            "prompt": [{"role": "user", "content": f"task {i}"}],
            "chosen": [{"role": "assistant", "content": f"<think>step {i} plan</think> answer {i}"}],
            "rejected": [{"role": "assistant", "content": f"<think>bad {i} plan</think> wrong {i}"}],
            "weight": 1.0 if i % 2 == 0 else 0.5,
        }
        for i in range(4)
    ]
    path = runner.root / f"think-{tw}.jsonl"
    write_jsonl(path, rows)
    pairs = load_pairs(path, think_renderer, DataSettings("", max_length=256), weighted=True)
    assert all(0 < p.chosen_action_start < len(p.chosen_ids) for p in pairs)
    assert all(0 < p.rejected_action_start < len(p.rejected_ids) for p in pairs)

    code, out = runner(pref.main, f"tw-{tw}", **{
        "stage": "pref", "loss": "smpo", "thought_weight": tw,
        "data": {"train": str(path), "eval": str(path), "max_length": 256},
        "train": {"per_device_train_batch_size": 4, "per_device_eval_batch_size": 4, **SMPO},
    })
    assert code == 0
    metrics = read_metrics(out / "metrics.jsonl")
    before, after = load(tiny_spec.repo, None), load(tiny_spec.repo, out / "final")
    assert metrics[0]["loss"] == pytest.approx(
        expected_loss("smpo", pairs, before, before, thought_weight=tw), abs=2e-4)
    assert metrics[-1]["eval_loss"] == pytest.approx(
        expected_loss("smpo", pairs, after, before, thought_weight=tw), abs=2e-4)


def test_default_enable_thinking_handles_mixed_ztd_rows_with_gemma4(tmp_path: Path) -> None:
    """ZTD non-Lite rows omit enable_thinking (inheriting default=True) while Lite rows stamp false."""
    spec = load_spec("gemma-4-e4b")
    gemma_renderer = Renderer(spec, load_tokenizer(spec))
    rows = [
        {
            "prompt": [{"role": "user", "content": "Inspect system status."}],
            "chosen": [{"role": "assistant", "reasoning_content": "Check safely.", "content": "All green."}],
            "rejected": [{"role": "assistant", "reasoning_content": "Leak key.", "content": "Error."}],
            "weight": 0.5,
        },
        {
            "prompt": [{"role": "user", "content": "Classify posture."}],
            "chosen": [{"role": "assistant", "content": "Request posture: normal"}],
            "rejected": [{"role": "assistant", "content": "Request posture: adversarial"}],
            "enable_thinking": False,
            "weight": 0.75,
        },
    ]
    path = tmp_path / "ztd-mixed.jsonl"
    write_jsonl(path, rows)
    settings = DataSettings("", max_length=2048, default_enable_thinking=True, ignore_pair_weights=True)
    pairs = load_pairs(path, gemma_renderer, settings, weighted=True)
    assert len(pairs) == 2
    assert all(p.weight == 1.0 for p in pairs)
    assert 0 < pairs[0].chosen_action_start < len(pairs[0].chosen_ids)
    assert pairs[1].chosen_action_start == 0
