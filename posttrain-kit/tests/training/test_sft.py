# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""The SFT stage end to end: what it trains on, and that a run can be repeated and resumed."""

from __future__ import annotations

import json
import shutil
import subprocess
import sys
from pathlib import Path

import pytest
import torch

from scripts.toy_data import sft_rows, write_jsonl
from src import sft
from src.common import keep_trainable_fp32
from src.config import ROOT, DataSettings
from src.data import DataError
from src.metrics import read_metrics
from src.render import IGNORE
from tests.training.helpers import same, untimed, weights


def test_dataset_is_what_the_renderer_produced(tmp_path: Path, renderer) -> None:
    rows = sft_rows(3, seed=1)
    write_jsonl(tmp_path / "d.jsonl", rows)
    dataset = sft.sft_dataset(tmp_path / "d.jsonl", renderer, DataSettings(train="", max_length=256))
    for row, item in zip(rows, dataset, strict=True):
        example, = renderer.examples(row["messages"])
        assert (item["input_ids"], item["labels"]) == (example.input_ids, example.labels)
        trained = [token for token in item["labels"] if token != IGNORE]
        assert renderer.tokenizer.decode(trained) == row["messages"][-1]["content"] + "<|im_end|>"


def test_trainer_feeds_those_labels_unchanged(runner, monkeypatch, renderer) -> None:
    """TRL must not re-template, re-mask or truncate rows that already carry labels."""
    import trl

    batches = []

    class Spy(trl.SFTTrainer):
        def compute_loss(self, model, inputs, *args, **kwargs):
            batches.extend(zip(inputs["input_ids"].tolist(), inputs["labels"].tolist(), strict=True))
            return super().compute_loss(model, inputs, *args, **kwargs)

    monkeypatch.setattr(trl, "SFTTrainer", Spy)
    code, _ = runner(sft.main, "run", train={"max_steps": 6})  # 24 rows in batches of 4: one epoch
    assert code == 0
    pad = renderer.tokenizer.pad_token_id
    expected = sorted(tuple(e.labels) for row in sft_rows(24, seed=0) for e in renderer.examples(row["messages"]))
    fed = []
    for ids, labels in batches:
        length = len(ids)
        while ids[length - 1] == pad and labels[length - 1] == IGNORE:
            length -= 1
        fed.append(tuple(labels[:length]))
    assert sorted(fed) == expected


def test_rows_that_do_not_fit_are_counted_then_refused(tmp_path: Path, renderer, capsys) -> None:
    rows = sft_rows(9, seed=1)
    rows.append({"messages": [{"role": "user", "content": "long " * 300}, {"role": "assistant", "content": "ok"}]})
    path = tmp_path / "d.jsonl"
    write_jsonl(path, rows)
    assert len(sft.sft_dataset(path, renderer, DataSettings("", max_length=128, max_dropped_fraction=0.1))) == 9
    assert "1 dropped" in capsys.readouterr().err
    with pytest.raises(DataError, match="1 of 10 sequences do not fit"):
        sft.sft_dataset(path, renderer, DataSettings("", max_length=128, max_dropped_fraction=0.05))


def test_same_config_gives_the_same_adapter(runner) -> None:
    (code_a, a), (code_b, b) = runner(sft.main, "a"), runner(sft.main, "b")
    _, other = runner(sft.main, "other", seed=43)
    assert (code_a, code_b) == (0, 0)
    assert same(weights(a / "final"), weights(b / "final"))
    assert untimed(a) == untimed(b)
    assert not same(weights(a / "final"), weights(other / "final"))


def test_resume_continues_as_if_never_interrupted(runner, capsys) -> None:
    _, out = runner(sft.main, "run")
    finished, metrics = weights(out / "final"), untimed(out)
    code, _ = runner(sft.main, "run", "--resume")
    assert code == 2 and "already finished" in capsys.readouterr().err

    # What a crash after the checkpoint at step 3 leaves behind.
    shutil.rmtree(out / "final")
    shutil.rmtree(out / "checkpoint-6")
    code, _ = runner(sft.main, "run", "--resume", train={"learning_rate": 0.02})
    assert code == 2 and "config changed" in capsys.readouterr().err
    code, _ = runner(sft.main, "run")
    assert code == 2 and "not empty" in capsys.readouterr().err
    code, _ = runner(sft.main, "run", "--resume")
    assert code == 0
    assert same(weights(out / "final"), finished)
    assert [row for row in untimed(out) if "loss" in row] == [row for row in metrics if "loss" in row]
    assert all(row["tokens_per_second"] > 0 for row in read_metrics(out / "metrics.jsonl") if "loss" in row)


def test_resume_refuses_changed_data(runner, tmp_path: Path, capsys) -> None:
    _, out = runner(sft.main, "run")
    shutil.rmtree(out / "final")
    write_jsonl(tmp_path / "sft.jsonl", sft_rows(24, seed=5))
    code, _ = runner(sft.main, "run", "--resume")
    assert code == 2 and "data_sha256 changed" in capsys.readouterr().err


def test_init_adapter_starts_from_the_saved_weights(runner, capsys) -> None:
    _, first = runner(sft.main, "first")
    _, second = runner(sft.main, "second", init_adapter=str(first / "final"), train={"learning_rate": 0.0})
    assert same(weights(first / "final"), weights(second / "final"))
    record = json.loads((second / "run.json").read_text(encoding="utf-8"))
    assert len(record["init_adapter_sha256"]) == 64
    code, _ = runner(sft.main, "third", init_adapter=str(first / "final"), lora={"r": 2, "alpha": 8})
    assert code == 2 and "has r=4, this run has 2" in capsys.readouterr().err

    # A different base-model revision must not silently accept an older adapter.
    cfg_path = first / "final" / "adapter_config.json"
    cfg = json.loads(cfg_path.read_text(encoding="utf-8"))
    cfg["revision"] = "0" * 40
    cfg_path.write_text(json.dumps(cfg), encoding="utf-8")
    code, _ = runner(sft.main, "fourth", init_adapter=str(first / "final"))
    assert code == 2 and "trained on revision" in capsys.readouterr().err


def test_full_fine_tuning_saves_a_whole_model(runner) -> None:
    code, out = runner(sft.main, "full", lora=None, train={"learning_rate": 1e-3})
    assert code == 0
    assert (out / "final" / "model.safetensors").is_file()


def test_a_run_whose_loss_is_not_a_number_stops(runner, capsys) -> None:
    code, out = runner(sft.main, "run", train={"learning_rate": 1e30, "max_grad_norm": 0})
    assert code == 1
    assert "loss is " in capsys.readouterr().err
    assert len([row for row in read_metrics(out / "metrics.jsonl") if "loss" in row]) < 6
    assert not (out / "final").exists()


def test_metrics_carry_speed_and_the_record_pins_the_run(runner, tiny_spec) -> None:
    _, out = runner(sft.main, "run", data={"train": str(runner.root / "sft.jsonl"),
                                           "eval": str(runner.root / "sft.jsonl"), "max_length": 256})
    rows = read_metrics(out / "metrics.jsonl")
    steps = [row for row in rows if "loss" in row]
    assert [row["step"] for row in steps] == list(range(1, 7))
    assert all(row["seconds_per_step"] > 0 and row["tokens_per_second"] > 0 for row in steps)
    assert "eval_loss" in rows[-1]
    record = json.loads((out / "run.json").read_text(encoding="utf-8"))
    assert record["revision"] == tiny_spec.revision
    assert record["config"]["lora"] == {"r": 4, "alpha": 8, "dropout": 0.0, "targets": None}
    assert {"torch", "transformers", "trl", "peft"} <= record["packages"].keys()
    assert len(record["data_sha256"][str(runner.root / "sft.jsonl")]) == 64


def test_only_trainable_weights_are_raised_to_fp32() -> None:
    model = torch.nn.Sequential(torch.nn.Linear(2, 2), torch.nn.Linear(2, 2)).to(torch.bfloat16)
    model[0].requires_grad_(False)
    keep_trainable_fp32(model)
    assert [p.dtype for p in model.parameters()] == [torch.bfloat16] * 2 + [torch.float32] * 2


def test_final_eval_is_not_duplicated_when_last_step_already_evaluated(runner) -> None:
    data = {"train": str(runner.root / "sft.jsonl"), "eval": str(runner.root / "sft.jsonl"), "max_length": 256}
    code, out = runner(sft.main, "eval-once", data=data, train={"eval_strategy": "steps", "eval_steps": 6})
    assert code == 0
    eval_rows = [row for row in read_metrics(out / "metrics.jsonl") if "eval_loss" in row]
    assert [row["step"] for row in eval_rows] == [6]


def test_metrics_log_tolerates_none_grad_norm(tmp_path: Path) -> None:
    from types import SimpleNamespace

    from src.metrics import MetricsLog

    cb = MetricsLog(tmp_path / "metrics.jsonl")
    cb.on_log(SimpleNamespace(), SimpleNamespace(global_step=1), SimpleNamespace(), {"loss": 1.0, "grad_norm": None})
    assert read_metrics(tmp_path / "metrics.jsonl") == [{"step": 1, "loss": 1.0, "grad_norm": None}]


def test_entry_points_do_not_import_torch_early() -> None:
    """Unsloth has to be imported before torch, so nothing may load torch before the config is read."""
    code = ("import sys, src.sft, src.pref, src.grpo, scripts.sweep; "
            "sys.exit(', '.join({'torch', 'transformers', 'trl'} & set(sys.modules)) or 0)")
    done = subprocess.run([sys.executable, "-c", code], cwd=ROOT, capture_output=True, text=True, check=False)
    assert done.returncode == 0, done.stderr
