# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Config files fail loudly on anything the kit would otherwise ignore or misread."""

from __future__ import annotations

from pathlib import Path

import pytest

from src.config import ROOT, ConfigError, load_run, parse_yaml

MINIMAL = "stage: sft\nmodel: m\noutput_dir: out\ndata: {train: t.jsonl}\n"


def write(tmp_path: Path, text: str) -> Path:
    path = tmp_path / "run.yaml"
    path.write_text(text, encoding="utf-8")
    return path


@pytest.mark.parametrize("text", ["2e-4", "2E-4", "0.2e-3", "2.e-4", "+2e-4"])
def test_scientific_notation_is_a_number(text: str) -> None:
    assert parse_yaml(text) == pytest.approx(2e-4)


def test_text_that_only_looks_like_a_number_stays_text() -> None:
    assert parse_yaml("[1e, e4, 1e4x, v1.0]") == ["1e", "e4", "1e4x", "v1.0"]


@pytest.mark.parametrize("path", sorted((ROOT / "configs" / "train").glob("*.yaml")), ids=lambda p: p.stem)
def test_shipped_run_configs_load(path: Path) -> None:
    from src.adapter import load_spec
    from src.decider import load_decider_config
    from src.optim import load_optim

    raw = parse_yaml(path.read_text(encoding="utf-8"))
    assert isinstance(raw, dict)
    if "stage" not in raw:
        decider = load_decider_config(path)
        assert load_spec(decider.model).weights
        return
    run = load_run(path, stage=raw["stage"])
    assert load_spec(run.model).weights
    load_optim(run.optim)


def test_overrides_replace_and_add(tmp_path: Path) -> None:
    path = write(tmp_path, MINIMAL + "lora: null\n")
    run = load_run(path, ["data.max_length=64", "lora.r=8", "train.learning_rate=1e-3", "optim=muon"], stage="sft")
    assert (run.data.max_length, run.lora.r, run.lora.alpha, run.train, run.optim) == \
        (64, 8, 32, {"learning_rate": 1e-3}, "muon")


@pytest.mark.parametrize(("extra", "message"), [
    ("seed: 1\nseed: 2\n", "repeated key"),
    ("learning_rate: 1e-4\n", "unknown key"),
    ("lora: {rank: 8}\n", "lora: unknown key"),
    ("lora: {r: 0}\n", "lora.r"),
    ("lora: {r: 8.5}\n", "whole number"),
    ("lora: {targets: ''}\n", "lora.targets"),
    ("lora: {targets: '['}\n", "valid regex"),
    ("lora: null\nload_in_4bit: true\n", "need a lora section"),
    ("load_in_4bit: 'yes'\n", "true or false"),
    ("cuda_mem_fraction: 0\n", "cuda_mem_fraction"),
    ("cuda_mem_fraction: 1.0\n", "cuda_mem_fraction"),
    ("cuda_mem_fraction: true\n", "cuda_mem_fraction"),
    ("gate: ''\n", "gate"),
    ("thought_weight: 0.5\n", "thought_weight is only for the pref stage"),
    ("train: {optim: adamw_torch}\n", "train.optim is set by optim"),
    ("train: {seed: 1}\n", "train.seed is set by seed"),
    ("train: {logging_nan_inf_filter: true}\n", "train.logging_nan_inf_filter"),
    ("train: {remove_unused_columns: true}\n", "train.remove_unused_columns"),
    ("train: {model_init_kwargs: {}}\n", "train.model_init_kwargs"),
    ("train: {push_to_hub: true}\n", "train.push_to_hub"),
    ("train: {log_completions_hub_repo: me/repo}\n", "train.log_completions_hub_repo"),
    ("backend: jax\n", "backend"),
    ("seed: true\n", "seed"),
])
def test_mistakes_are_errors(tmp_path: Path, extra: str, message: str) -> None:
    with pytest.raises(ConfigError, match=message):
        load_run(write(tmp_path, MINIMAL + extra), stage="sft")


def test_missing_key_wrong_stage_and_bad_override(tmp_path: Path) -> None:
    with pytest.raises(ConfigError, match="output_dir"):
        load_run(write(tmp_path, "stage: sft\nmodel: m\ndata: {train: t}\n"), stage="sft")
    path = write(tmp_path, MINIMAL)
    with pytest.raises(ConfigError, match="this is the grpo command"):
        load_run(path, stage="grpo")
    with pytest.raises(ConfigError, match="key=value"):
        load_run(path, ["seed"], stage="sft")
    with pytest.raises(ConfigError, match="model is not a section"):
        load_run(path, ["model.name=x"], stage="sft")
    with pytest.raises(ConfigError, match="default_enable_thinking"):
        load_run(path, ["data.default_enable_thinking=auto"], stage="sft")
    with pytest.raises(ConfigError, match="ignore_pair_weights is only for the pref stage"):
        load_run(path, ["data.ignore_pair_weights=true"], stage="sft")


@pytest.mark.parametrize(("stage", "extra", "message"), [
    ("sft", "loss: simpo\n", "loss is only for the pref stage"),
    ("sft", "rewards: {final_number: 1}\n", "rewards is only for the grpo stage"),
    ("pref", "", "loss"),
    ("pref", "loss: kto\n", "loss"),
    ("pref", "loss: simpo\ntrain: {loss_type: hinge}\n", "train.loss_type is fixed by loss: simpo"),
    ("pref", "loss: smpo\ntrain: {loss_type: sigmoid}\n", "train.loss_type is fixed by loss: smpo"),
    ("pref", "loss: dpo\nthought_weight: 0.5\n", "thought_weight != 1.0 is not supported for loss: dpo"),
    ("pref", "loss: smpo\nthought_weight: 1.5\n", "thought_weight"),
    ("pref", "loss: orpo\ntrain: {cpo_alpha: 0.5}\n", "train.cpo_alpha is fixed by loss: orpo"),
    ("grpo", "", "rewards must map"),
    ("grpo", "rewards: {}\n", "rewards must map"),
    ("grpo", "rewards: {made_up: 1}\n", "made_up"),
    ("grpo", "rewards: {final_number: high}\n", "final_number"),
    ("grpo", "rewards: {final_number: 1}\ntrain: {reward_weights: [1]}\n", "train.reward_weights is set by rewards"),
])
def test_loss_and_rewards_belong_to_their_stage(tmp_path: Path, stage: str, extra: str, message: str) -> None:
    text = MINIMAL.replace("stage: sft", f"stage: {stage}") + extra
    with pytest.raises(ConfigError, match=message):
        load_run(write(tmp_path, text), stage=stage)
