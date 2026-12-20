# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""What the three training stages share: arguments, seeds, resume, metrics and the final save.

Heavy imports happen inside run_stage. Unsloth patches torch, transformers and TRL, so it has to be
imported before them, and whether it is used is only known once the run config is read.
"""

from __future__ import annotations

import argparse
import gc
import hashlib
import json
import shutil
import subprocess
import sys
from collections.abc import Callable, Mapping, Sequence
from dataclasses import asdict, dataclass
from importlib import metadata
from pathlib import Path
from typing import TYPE_CHECKING, Any

from src.config import ROOT, ConfigError, RunConfig, load_run
from src.data import DataError

if TYPE_CHECKING:
    import torch
    from transformers import Trainer

    from src.render import Renderer

PACKAGES = ("torch", "transformers", "trl", "peft", "accelerate", "datasets", "bitsandbytes", "unsloth", "vllm")


class TrainingStopped(RuntimeError):
    """The run cannot produce a usable model any more."""


@dataclass(frozen=True)
class Stage:
    """What a stage needs to build its trainer."""

    run: RunConfig
    renderer: Renderer
    model: torch.nn.Module
    args: dict[str, Any]  # keyword arguments for the stage's TRL config class


def log(message: str) -> None:
    print(message, file=sys.stderr, flush=True)


def run_stage(name: str, build: Callable[[Stage], Trainer], argv: Sequence[str] | None = None) -> int:
    """Train one stage from a config file. Returns the process exit code."""
    parser = argparse.ArgumentParser(prog=f"python -m src.{name}", description=f"Run the {name} stage.")
    parser.add_argument("--config", type=Path, required=True, help="a file in configs/train/")
    parser.add_argument("--set", action="append", default=[], metavar="KEY=VALUE", dest="overrides",
                        help="override one config value, e.g. --set train.learning_rate=2e-4")
    parser.add_argument("--resume", action="store_true", help="continue from the last checkpoint in output_dir")
    args = parser.parse_args(argv)
    try:
        run = load_run(args.config, args.overrides, stage=name)
        gate_path: Path | None = None
        if run.gate is not None:
            from eval.gate import load_gate_config

            gate_path = Path(run.gate) if Path(run.gate).is_absolute() else (ROOT / run.gate)
            load_gate_config(gate_path)
        _train(run, build, resume=args.resume)
    except (ConfigError, DataError, OSError) as err:
        log(f"error: {err}")
        return 2
    except TrainingStopped as err:
        log(f"error: {err}")
        return 1
    if gate_path is not None:
        return _run_gate(gate_path, run.output_path)
    return 0


def _run_gate(gate_path: Path, run_dir: Path) -> int:
    """Run eval.gate in a fresh process after freeing training memory."""
    gc.collect()
    try:
        import torch

        if torch.cuda.is_available():
            torch.cuda.empty_cache()
    except ImportError:
        pass
    command = [sys.executable, "-m", "eval.gate", "--config", str(gate_path), "--run", str(run_dir)]
    return subprocess.run(command, cwd=ROOT, check=False).returncode


def _train(run: RunConfig, build: Callable[[Stage], Trainer], *, resume: bool) -> None:
    if run.backend == "unsloth":
        import unsloth  # noqa: F401 - must come before torch, transformers and TRL
    from transformers import set_seed

    from src.adapter import load_adapter_weights, load_model, load_tokenizer, resolve_spec
    from src.metrics import MetricsLog
    from src.optim import attach, load_optim
    from src.render import Renderer

    spec, optim = resolve_spec(run.model, run.model_path), load_optim(run.optim)
    out = run.output_path
    record: dict[str, Any] = {
        "config": asdict(run), "optimizer": asdict(optim), "repo": spec.source, "revision": spec.effective_revision,
        "data_sha256": {path: file_sha256(ROOT / path) for path in (run.data.train, run.data.eval) if path},
        "packages": {p.metadata["Name"]: p.version for p in map(_distribution, PACKAGES) if p},
    }
    if run.init_adapter:
        record["init_adapter_sha256"] = _adapter_sha256(ROOT / run.init_adapter)
    checkpoint = open_output(out, record, resume=resume)

    set_seed(run.seed)
    configure_cuda(run.cuda_mem_fraction)
    stage = Stage(run, Renderer(spec, load_tokenizer(spec)), load_model(spec, run),
                  trainer_args(run, optim.trainer_args()))
    trainer = build(stage)
    if checkpoint and run.lora:
        # If the checkpoint also holds a reference adapter, transformers restores that one and skips the
        # trained one. This has to come after build, which copies the starting adapter as the reference.
        load_adapter_weights(trainer.model, checkpoint)
    keep_trainable_fp32(trainer.model)
    attach(trainer, optim)
    trainer.add_callback(MetricsLog(out / "metrics.jsonl"))
    trainer.train(resume_from_checkpoint=str(checkpoint) if checkpoint else None)
    if run.lora and trainer.args.load_best_model_at_end and trainer.state.best_model_checkpoint:
        # Same transformers bug as on resume: _load_best_model skips the trained adapter when ref/ exists.
        load_adapter_weights(trainer.model, Path(trainer.state.best_model_checkpoint))
    already_evaluated = (not (trainer.args.load_best_model_at_end and trainer.state.best_model_checkpoint)
                         and _evaluated_at(trainer.state.log_history, trainer.state.global_step))
    if trainer.eval_dataset is not None and not already_evaluated:
        trainer.evaluate()
    save_final(trainer, stage.renderer, out / "final")
    log(f"saved {out / 'final'}")


def _distribution(name: str) -> metadata.Distribution | None:
    try:
        return metadata.distribution(name)
    except metadata.PackageNotFoundError:
        return None


def file_sha256(path: Path) -> str:
    with path.open("rb") as handle:
        return hashlib.file_digest(handle, "sha256").hexdigest()


def _adapter_sha256(path: Path) -> str:
    if not (path / "adapter_config.json").is_file():
        raise ConfigError(f"no adapter in {path}")
    for filename in ("adapter_model.safetensors", "adapter_model.bin"):
        weights = path / filename
        if weights.is_file():
            return file_sha256(weights)
    raise ConfigError(f"no adapter weights in {path}")


def _evaluated_at(log_history: Sequence[Mapping[str, Any]], step: int) -> bool:
    return any(row.get("step") == step and any(k.startswith("eval_") for k in row) for row in log_history)


def configure_cuda(mem_fraction: float | None) -> None:
    """Enable TF32 and apply any per-process CUDA memory ceiling before model weights allocate."""
    import torch

    if not torch.cuda.is_available():
        return
    torch.backends.cuda.matmul.allow_tf32 = True
    torch.set_float32_matmul_precision("high")
    if mem_fraction is not None:
        torch.cuda.set_per_process_memory_fraction(mem_fraction, 0)
        log(f"CUDA memory capped at {mem_fraction:.2f} of device 0")


def trainer_args(run: RunConfig, optimizer: Mapping[str, Any]) -> dict[str, Any]:
    import torch

    cuda = torch.cuda.is_available()
    return {"output_dir": str(run.output_path), "seed": run.seed, "data_seed": run.seed,
            "report_to": run.report_to, "max_length": run.data.max_length,
            # TRL would turn bf16 on even without a GPU.
            "bf16": cuda, "fp16": False,
            # The default logs a NaN loss as the average of earlier ones. MetricsLog stops the run instead.
            "logging_nan_inf_filter": False, **optimizer, **run.train}


def reference_args(stage: Stage) -> dict[str, Any]:
    """Pin the reference model of a full fine-tune. TRL loads it itself, from the main branch unless told."""
    return {} if stage.run.lora else {"model_init_kwargs": dict(stage.renderer.spec.pretrained_kwargs)}


def trl_config(cls: type, args: Mapping[str, Any]) -> Any:
    """Build a TRL config. TRL's own complaint about an argument becomes a config error."""
    try:
        return cls(**args)
    except (TypeError, ValueError) as err:
        raise ConfigError(f"train: {err}") from err


def open_output(out: Path, record: Mapping[str, Any], *, resume: bool) -> Path | None:
    """Claim the output directory. Returns the checkpoint to resume from, or None for a new run."""
    from transformers.trainer_utils import get_last_checkpoint

    record = json.loads(json.dumps(record))
    record_file = out / "run.json"
    if not resume:
        # A run that failed before its first log line leaves only run.json, which is safe to replace.
        if out.exists() and any(entry.name != "run.json" for entry in out.iterdir()):
            raise ConfigError(f"{out} is not empty. Use --resume, or another output_dir.")
        out.mkdir(parents=True, exist_ok=True)
        record_file.write_text(json.dumps(record, indent=2) + "\n", encoding="utf-8")
        return None
    if not record_file.is_file():
        raise ConfigError(f"--resume: no run in {out}")
    if (out / "final").exists():
        raise ConfigError(f"--resume: the run in {out} already finished")
    before = json.loads(record_file.read_text(encoding="utf-8"))
    changed = [key for key in record if before.get(key) != record[key]]
    if changed:
        raise ConfigError(f"--resume: {', '.join(changed)} changed since {record_file} was written")
    last = get_last_checkpoint(str(out))
    if last is None:
        raise ConfigError(f"--resume: no checkpoint in {out}; delete it and start again")
    return Path(last)


def keep_trainable_fp32(model: torch.nn.Module) -> None:
    """Undo TRL's cast of QLoRA adapter weights to bf16.

    bf16 near 0.01 has steps of about 6e-5, so updates at the learning rates DPO and GRPO use would round
    to nothing.
    """
    import torch

    for parameter in model.parameters():
        if parameter.requires_grad and parameter.dtype != torch.float32:
            parameter.data = parameter.data.to(torch.float32)


def save_final(trainer: Trainer, renderer: Renderer, path: Path) -> None:
    from peft import PeftModel

    model = trainer.accelerator.unwrap_model(trainer.model)
    # A preference run also holds a frozen copy of the starting adapter; only the trained one is saved.
    options = {"selected_adapters": ["default"], "save_embedding_layers": False} if isinstance(model, PeftModel) else {}
    staging = path.with_name(f".{path.name}.tmp")
    shutil.rmtree(staging, ignore_errors=True)
    try:
        model.save_pretrained(staging, **options)
        renderer.tokenizer.save_pretrained(staging)
        staging.rename(path)
    except BaseException:
        shutil.rmtree(staging, ignore_errors=True)
        raise
