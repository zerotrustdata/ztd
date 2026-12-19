# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""The GRPO stage end to end: what the model is asked, when it stops, what the rewards read, and that it learns."""

from __future__ import annotations

import json
import shutil
from dataclasses import replace
from pathlib import Path
from typing import Any

import pytest
import torch
from transformers import LlamaForCausalLM

from scripts.toy_data import grpo_rows, write_jsonl
from src import adapter, grpo, sft
from src.adapter import load_tokenizer
from src.config import DataSettings
from src.data import DataError
from src.metrics import read_metrics
from src.rewards import REWARDS
from tests.training.helpers import same, untimed, weights


def vowels(reply: str) -> float:
    """Something a random model can score on, so there is a signal to learn from."""
    return sum(letter in "aeiou" for letter in reply.lower()) / max(len(reply), 1)


@pytest.fixture
def run_grpo(runner, monkeypatch: pytest.MonkeyPatch):
    monkeypatch.setitem(REWARDS, "vowels", vowels)
    prompts = [{"prompt": row["prompt"]} for row in grpo_rows(8, seed=0)]
    write_jsonl(runner.root / "grpo.jsonl", prompts)

    def run(name: str, *flags: str, train: dict[str, Any] | None = None, **changes: Any) -> tuple[int, Path]:
        return runner(grpo.main, name, *flags, **{
            "stage": "grpo", "rewards": {"vowels": 1.0},
            "data": {"train": str(runner.root / "grpo.jsonl"), "max_length": 256},
            "train": {"num_generations": 4, "max_completion_length": 8, "per_device_train_batch_size": 8,
                      **(train or {})},
            **changes})

    return run


def test_the_model_gets_the_serving_prompt_and_the_right_stop_tokens(run_grpo, renderer, monkeypatch) -> None:
    """TRL must not add special tokens to a prompt the template has finished, or generate past the end of turn."""
    import trl

    prompts, stops = set(), []

    class Spy(trl.GRPOTrainer):
        def compute_loss(self, model, inputs, *args, **kwargs):
            stops.append(set(self.eos_token_ids))
            for ids, mask in zip(inputs["prompt_ids"], inputs["prompt_mask"], strict=True):
                prompts.add(tuple(ids[mask.bool()].tolist()))
            return super().compute_loss(model, inputs, *args, **kwargs)

    monkeypatch.setattr(trl, "GRPOTrainer", Spy)
    code, _ = run_grpo("run", train={"max_steps": 4})  # 8 prompts, 2 a step: one epoch
    assert code == 0
    assert prompts == {tuple(renderer.prompt(row["prompt"])) for row in grpo_rows(8, seed=0)}
    assert all(renderer.stop_ids <= seen for seen in stops)


def test_rewards_read_the_reply_text_and_typed_fields(renderer) -> None:
    score = grpo.reward_function("final_number", renderer)
    assert score.__name__ == "final_number"
    prompt = renderer.prompt_text(grpo_rows(1, seed=0)[0]["prompt"])
    replies = [renderer.encode(text) for text in ("21 + 21 = 42<|im_end|>", "42<|im_end|>\n7", "41<|im_end|>")]
    assert score(prompts=[prompt] * 3, completion_ids=replies, fields=['{"answer": 42}'] * 3, trainer_state=None) == \
        [1.0, 1.0, 0.0]


@pytest.fixture
def steerable_spec(tiny_spec, tmp_path: Path):
    """The tiny model, with an output layer in which one hidden direction means "more vowels".

    A pretrained output layer is full of such directions. The tiny model's is random, so an adapter below it has
    nothing to steer, and TRL refuses to put an adapter on the output layer itself.
    """
    model, tokenizer = LlamaForCausalLM.from_pretrained(tiny_spec.repo), load_tokenizer(tiny_spec)
    share = torch.tensor([vowels(tokenizer.decode([token])) for token in range(len(tokenizer))])
    with torch.no_grad():
        model.lm_head.weight[:, 0] = share - share.mean()
    model.save_pretrained(tmp_path / "steerable")
    tokenizer.save_pretrained(tmp_path / "steerable")
    return replace(tiny_spec, repo=str(tmp_path / "steerable"))


@pytest.mark.parametrize("lora", [{"r": 4, "alpha": 8}, None], ids=["lora", "full"])
def test_training_raises_the_reward(run_grpo, steerable_spec, monkeypatch, lora) -> None:
    """top_k keeps the random model on a few tokens. Over the whole vocabulary it hardly samples one twice."""
    monkeypatch.setattr(adapter, "load_spec", lambda _: steerable_spec)
    code, out = run_grpo("run", lora=lora, train={"max_steps": 20, "save_steps": 20, "top_k": 20, "learning_rate": 1e-3,
                                                  "per_device_train_batch_size": 16})
    assert code == 0
    rewards = [row["reward"] for row in read_metrics(out / "metrics.jsonl") if "loss" in row]
    assert sum(rewards[-5:]) > 1.2 * sum(rewards[:5]), rewards


@pytest.mark.parametrize("beta", [0.0, 0.04])
def test_resume_continues_as_if_never_interrupted(runner, run_grpo, beta) -> None:
    """With a KL term the checkpoint also holds the reference adapter, which must not replace the trained one."""
    _, first = runner(sft.main, "sft")
    options = {"init_adapter": str(first / "final"),
               "train": {"beta": beta, "log_completions": True, "num_completions_to_print": 0}}
    code, out = run_grpo("run", **options)
    assert code == 0
    finished, metrics = weights(out / "final"), untimed(out)
    assert not same(weights(first / "final"), finished)
    assert len(list((out / "completions").glob("*.parquet"))) == 6

    shutil.rmtree(out / "final")
    shutil.rmtree(out / "checkpoint-6")
    code, _ = run_grpo("run", "--resume", **options)
    assert code == 0
    assert same(weights(out / "final"), finished)
    assert [row for row in untimed(out) if "loss" in row] == [row for row in metrics if "loss" in row]


def test_a_full_fine_tune_compares_against_the_pinned_revision(run_grpo, tiny_spec, monkeypatch) -> None:
    """TRL loads this reference model itself, and would take the repo's main branch."""
    from trl.trainer import grpo_trainer

    revisions, load = [], grpo_trainer.create_model_from_path

    def spy(*args, **kwargs):
        revisions.append(kwargs.get("revision"))
        return load(*args, **kwargs)

    monkeypatch.setattr(grpo_trainer, "create_model_from_path", spy)
    code, _ = run_grpo("run", lora=None, train={"max_steps": 1, "beta": 0.04})
    assert code == 0
    assert revisions == [tiny_spec.revision]


def test_prompts_leave_room_for_the_reply(tmp_path: Path, renderer) -> None:
    rows = grpo_rows(3, seed=0)
    write_jsonl(tmp_path / "d.jsonl", rows)
    longest = max(len(renderer.prompt(row["prompt"])) for row in rows)
    settings = DataSettings("", max_length=longest + 10)
    dataset = grpo.grpo_dataset(tmp_path / "d.jsonl", renderer, settings, ["final_number"], 10)
    assert [json.loads(text) for text in dataset["fields"]] == [{"answer": row["answer"]} for row in rows]
    with pytest.raises(DataError, match="prompts plus max_completion_length 11 do not fit"):
        grpo.grpo_dataset(tmp_path / "d.jsonl", renderer, settings, ["final_number"], 11)


def test_mistakes_exit_with_a_message(run_grpo, capsys) -> None:
    code, _ = run_grpo("typo", train={"num_generation": 4})
    assert code == 2 and "num_generation" in capsys.readouterr().err
    code, _ = run_grpo("group", train={"num_generations": 3})
    assert code == 2 and "3" in capsys.readouterr().err
    code, _ = run_grpo("fields", rewards={"final_number": 1.0})
    assert code == 2 and "grpo.jsonl:1: missing ['answer']" in capsys.readouterr().err
    for bad in ({"beta": -0.1}, {"temperature": 0.0}, {"max_completion_length": 0}):
        key = next(iter(bad))
        code, _ = run_grpo(f"bad-{key}", train=bad)
        assert code == 2 and f"train.{key}" in capsys.readouterr().err
