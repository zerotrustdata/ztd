# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Single-position System One decision-head trainer (pplx-decider).

Trains a fast local decision model (e.g. Gemma 4 E2B) directly on the exact
single-forward-pass logit objective that ztd-engine executes at inference time:
  1. Renders each (state, question, options) row with the exact Jinja template
     stored in GGUF `tokenizer.chat_template.systemone` (byte-for-byte parity).
  2. Runs a single forward pass with `logits_to_keep=1` (zero full-sequence
     lm_head memory overhead, fitting 6k+ contexts on a 16 GB GPU in pure BF16).
  3. Minimizes sample-weighted restricted-option cross-entropy over the valid
     label tokens [A, B, ...] plus a small full-vocabulary anchor so the chosen
     label remains peak-probability across the full vocabulary.
  4. Reports per-task Accuracy, AUROC, Log-Loss, Brier, ECE, and optimal post-hoc
     Platt temperature T on internal validation, saving the best PEFT adapter.

Usage:
    python -m src.decider --config configs/train/ztd-decider-gemma4-e2b-v1.yaml
"""

from __future__ import annotations

import argparse
from collections import defaultdict
from collections.abc import Sequence
from dataclasses import asdict, dataclass
import json
import math
import os
from pathlib import Path
import random
import shutil
import sys
import time
from typing import Any

import jinja2
import torch
import torch.nn.functional as F

from src.adapter import load_model, load_tokenizer, resolve_spec
from src.common import configure_cuda, file_sha256, keep_trainable_fp32, log
from src.config import ROOT, ConfigError, DataSettings, LoraSettings, RunConfig, load_yaml


@dataclass(frozen=True)
class DeciderExample:
    row_id: str
    task: str
    stratum: str
    input_ids: list[int]
    option_token_ids: list[int]
    label_index: int
    weight: float
    teacher_probs: tuple[float, ...] | None = None


@dataclass(frozen=True)
class DeciderConfig:
    model: str
    systemone_template: str
    train_data: str
    val_data: str
    output_dir: str
    model_path: str | None = None
    seed: int = 42
    load_in_4bit: bool = False
    cuda_mem_fraction: float | None = 0.88
    max_length: int = 6144
    lora_r: int = 32
    lora_alpha: int = 64
    lora_dropout: float = 0.05
    lora_targets: str = "all"
    exclude_tasks: tuple[str, ...] = ()
    epochs: int = 3
    grad_accum: int = 16
    learning_rate: float = 1.5e-4
    min_lr_ratio: float = 0.05
    warmup_ratio: float = 0.06
    weight_decay: float = 0.01
    max_grad_norm: float = 1.0
    label_smoothing: float = 0.02
    vocab_anchor_weight: float = 0.05
    distill_alpha: float = 0.0
    distill_temperature: float = 1.5
    distill_alpha_by_task: dict[str, float] | None = None
    eval_every_steps: int = 60
    gradient_checkpointing: bool = True


def make_systemone_jinja_env() -> jinja2.Environment:
    """Create a Jinja2 environment matching llama.cpp minja's raw UTF-8 tojson filter (no HTML escaping)."""
    env = jinja2.Environment(autoescape=False)

    def raw_tojson(value: Any, separators: Sequence[str] | None = None) -> str:
        sep = tuple(separators) if separators is not None else None
        return json.dumps(value, ensure_ascii=False, separators=sep)

    env.filters["tojson"] = raw_tojson
    return env


def render_systemone_prompt(
    template: jinja2.Template,
    *,
    row_id: str,
    qtype: str,
    state: str,
    question: str,
    options: list[dict[str, str]],
) -> str:
    """Render the exact string ztd-engine's shim.cpp feeds into common_tokenize."""
    return template.render(
        id=row_id,
        type=qtype,
        instructions=question,
        state=state,
        options=options,
        images=[],
    )


def truncate_middle_ids(ids: list[int], max_length: int, keep_tail: int = 768) -> list[int]:
    """Keep system+task prefix AND final-reply+question+options suffix intact when clipping."""
    if len(ids) <= max_length:
        return ids
    tail = min(keep_tail, max_length // 2)
    head = max_length - tail
    return ids[:head] + ids[-tail:]


def encode_decider_dataset(
    path: Path,
    tokenizer: Any,
    template: jinja2.Template,
    max_length: int,
    exclude_tasks: Sequence[str] = (),
) -> tuple[list[DeciderExample], dict[str, int]]:
    """Tokenize all decision rows and verify single-token option labels + BOS parity."""
    examples: list[DeciderExample] = []
    excluded = frozenset(exclude_tasks)
    stats = {"rows": 0, "skipped_excluded": 0, "truncated": 0, "max_tokens": 0}
    bos_id = getattr(tokenizer, "bos_token_id", None)

    with path.open("r", encoding="utf-8") as fh:
        for line_no, raw in enumerate(fh, 1):
            raw = raw.strip()
            if not raw:
                continue
            try:
                row = json.loads(raw)
            except json.JSONDecodeError as exc:
                raise ValueError(f"{path}:{line_no}: invalid JSON: {exc}") from exc
            if not isinstance(row, dict):
                raise ValueError(f"{path}:{line_no}: expected JSON object, got {type(row).__name__}")
            task_name = str(row.get("task", "noul"))
            if task_name in excluded:
                stats["skipped_excluded"] += 1
                continue
            stats["rows"] += 1
            for req_key in ("id", "state", "question", "options", "label_index"):
                if req_key not in row or row[req_key] is None:
                    raise ValueError(f"{path}:{line_no}: missing required field {req_key!r}")
            options = row["options"]
            if not isinstance(options, list) or len(options) < 2:
                raise ValueError(f"{path}:{line_no}: expected >= 2 options")
            raw_label_idx = row["label_index"]
            if isinstance(raw_label_idx, bool) or not isinstance(raw_label_idx, int):
                raise ValueError(f"{path}:{line_no}: label_index must be an int, got {raw_label_idx!r}")
            label_idx = raw_label_idx
            if label_idx < 0 or label_idx >= len(options):
                raise ValueError(f"{path}:{line_no}: label_index {label_idx} out of range for {len(options)} options")

            opt_tok_ids: list[int] = []
            for opt_i, opt in enumerate(options):
                if not isinstance(opt, dict) or "label" not in opt or opt["label"] is None:
                    raise ValueError(f"{path}:{line_no}: options[{opt_i}] must be an object with 'label'")
                lbl = str(opt["label"])
                toks = tokenizer.encode(lbl, add_special_tokens=False)
                if len(toks) != 1:
                    raise ValueError(f"{path}:{line_no}: option label {lbl!r} tokenized to {toks}, expected 1 token")
                opt_tok_ids.append(int(toks[0]))

            prompt = render_systemone_prompt(
                template,
                row_id=str(row["id"]),
                qtype=str(row.get("type", "noul")),
                state=str(row["state"]),
                question=str(row["question"]),
                options=options,
            )
            ids = tokenizer.encode(prompt, add_special_tokens=False)
            if not ids:
                raise ValueError(f"{path}:{line_no}: empty tokenization")
            if bos_id is not None and ids[0] != bos_id:
                raise ValueError(f"{path}:{line_no}: prompt first token {ids[0]} != BOS {bos_id}; check systemone template")
            if len(ids) > max_length:
                stats["truncated"] += 1
                ids = truncate_middle_ids(ids, max_length)
            stats["max_tokens"] = max(stats["max_tokens"], len(ids))

            raw_weight = row.get("weight", 1.0)
            if isinstance(raw_weight, bool) or not isinstance(raw_weight, (int, float)):
                raise ValueError(f"{path}:{line_no}: weight must be a positive finite number, got {raw_weight!r}")
            weight = float(raw_weight)
            if not math.isfinite(weight) or weight <= 0:
                raise ValueError(f"{path}:{line_no}: invalid weight {weight}")
            teacher_probs: tuple[float, ...] | None = None
            raw_tp = row.get("teacher_probs")
            if raw_tp is not None:
                if not isinstance(raw_tp, list) or len(raw_tp) != len(options):
                    raise ValueError(
                        f"{path}:{line_no}: teacher_probs must be a list of length {len(options)}"
                    )
                parsed_tp: list[float] = []
                for p_raw in raw_tp:
                    if isinstance(p_raw, bool) or not isinstance(p_raw, (int, float)):
                        raise ValueError(
                            f"{path}:{line_no}: teacher_probs values must be finite numbers in [0, 1]"
                        )
                    parsed_tp.append(float(p_raw))
                if any((not math.isfinite(p) or p < 0.0 or p > 1.0) for p in parsed_tp):
                    raise ValueError(f"{path}:{line_no}: teacher_probs values must be finite in [0, 1]")
                tp_sum = sum(parsed_tp)
                if not math.isfinite(tp_sum) or abs(tp_sum - 1.0) > 1e-2:
                    raise ValueError(f"{path}:{line_no}: teacher_probs must sum to 1.0 (got {tp_sum})")
                teacher_probs = tuple(p / tp_sum for p in parsed_tp)
            examples.append(
                DeciderExample(
                    row_id=str(row["id"]),
                    task=str(row.get("task", "noul")),
                    stratum=str(row.get("stratum", "")),
                    input_ids=ids,
                    option_token_ids=opt_tok_ids,
                    label_index=label_idx,
                    weight=weight,
                    teacher_probs=teacher_probs,
                )
            )
    return examples, stats


def resolve_distill_alpha(cfg: DeciderConfig, task: str) -> float:
    """Resolve task-specific KD mixing weight in [0, 1]."""
    if cfg.distill_alpha_by_task is not None and task in cfg.distill_alpha_by_task:
        return float(cfg.distill_alpha_by_task[task])
    return float(cfg.distill_alpha)


def compute_decision_loss(
    logits_last: torch.Tensor,
    option_token_ids: list[int],
    label_index: int,
    *,
    label_smoothing: float,
    vocab_anchor_weight: float,
    teacher_probs: Sequence[float] | None = None,
    distill_alpha: float = 0.0,
    distill_temperature: float = 1.5,
) -> tuple[torch.Tensor, torch.Tensor]:
    """Compute restricted-option CE + optional soft-teacher KL + optional full-vocab anchor."""
    if isinstance(distill_alpha, bool) or not isinstance(distill_alpha, (int, float)):
        raise ValueError(f"distill_alpha must be a finite number in [0, 1], got {distill_alpha!r}")
    alpha = float(distill_alpha)
    if not math.isfinite(alpha) or alpha < 0.0 or alpha > 1.0:
        raise ValueError(f"distill_alpha must be in [0, 1], got {distill_alpha!r}")

    opt_idx = torch.tensor(option_token_ids, dtype=torch.long, device=logits_last.device)
    opt_logits = logits_last.index_select(0, opt_idx).unsqueeze(0)  # (1, K)
    target_opt = torch.tensor([label_index], dtype=torch.long, device=logits_last.device)
    loss_hard = F.cross_entropy(opt_logits, target_opt, label_smoothing=label_smoothing)
    if teacher_probs is not None and alpha > 0.0:
        if (
            isinstance(distill_temperature, bool)
            or not isinstance(distill_temperature, (int, float))
            or not math.isfinite(float(distill_temperature))
            or float(distill_temperature) <= 0.0
        ):
            raise ValueError(f"distill_temperature must be finite > 0, got {distill_temperature}")
        t = float(distill_temperature)
        p_t = torch.tensor(list(teacher_probs), dtype=torch.float32, device=logits_last.device).clamp(min=1e-6, max=1.0)
        q_soft = F.softmax(torch.log(p_t) / t, dim=-1).unsqueeze(0)
        log_p_soft = F.log_softmax(opt_logits / t, dim=-1)
        loss_kd = F.kl_div(log_p_soft, q_soft, reduction="batchmean") * (t * t)
        loss_opt = (1.0 - alpha) * loss_hard + alpha * loss_kd
    else:
        loss_opt = loss_hard
    if vocab_anchor_weight > 0.0:
        target_vocab = torch.tensor([option_token_ids[label_index]], dtype=torch.long, device=logits_last.device)
        loss_vocab = F.cross_entropy(logits_last.unsqueeze(0), target_vocab)
        return loss_opt + vocab_anchor_weight * loss_vocab, opt_logits.squeeze(0)
    return loss_opt, opt_logits.squeeze(0)


def compute_auroc(pos_scores: list[float], neg_scores: list[float]) -> float:
    if not pos_scores or not neg_scores:
        return 0.0
    wins = 0.0
    for p in pos_scores:
        for n in neg_scores:
            if p > n:
                wins += 1.0
            elif p == n:
                wins += 0.5
    return wins / float(len(pos_scores) * len(neg_scores))


def compute_ece(probs: list[float], labels: list[int], n_bins: int = 10) -> float:
    if not probs:
        return 0.0
    bins: list[list[tuple[float, int]]] = [[] for _ in range(n_bins)]
    for p, y in zip(probs, labels, strict=True):
        idx = min(n_bins - 1, max(0, int(p * n_bins)))
        bins[idx].append((p, y))
    total = float(len(probs))
    ece = 0.0
    for b in bins:
        if not b:
            continue
        avg_p = sum(x[0] for x in b) / len(b)
        avg_y = sum(x[1] for x in b) / len(b)
        ece += (len(b) / total) * abs(avg_p - avg_y)
    return ece


def fit_binary_temperature(logit_diffs: list[float], labels: list[int]) -> tuple[float, float]:
    """Grid-search scalar temperature T > 0 minimizing binary NLL on logit_diff = logit_B - logit_A."""
    if not logit_diffs:
        return 1.0, 0.0

    def nll(temp: float) -> float:
        s = 0.0
        for d, y in zip(logit_diffs, labels, strict=True):
            z = d / temp
            # Numerically stable binary cross-entropy with logits
            s += math.log1p(math.exp(-abs(z))) + max(-z, 0.0) if y == 1 else math.log1p(math.exp(-abs(z))) + max(z, 0.0)
        return s / len(logit_diffs)

    best_t, best_loss = 1.0, nll(1.0)
    # Coarse then fine search in [0.20, 4.00]
    for i in range(20, 401, 5):
        t = i / 100.0
        loss = nll(t)
        if loss < best_loss:
            best_t, best_loss = t, loss
    lo = max(0.10, best_t - 0.10)
    hi = best_t + 0.10
    for i in range(0, 201):
        t = lo + (hi - lo) * (i / 200.0)
        loss = nll(t)
        if loss < best_loss:
            best_t, best_loss = t, loss
    return round(best_t, 4), round(best_loss, 5)


@torch.no_grad()
def evaluate_decider(model: torch.nn.Module, examples: list[DeciderExample], device: torch.device) -> dict[str, Any]:
    was_training = model.training
    model.eval()
    by_task: dict[str, dict[str, Any]] = defaultdict(
        lambda: {"correct": 0, "total": 0, "loss_sum": 0.0, "pos": [], "neg": [], "probs": [], "labels": [], "diffs": []}
    )
    total_loss = 0.0
    total_correct = 0

    for ex in examples:
        inp = torch.tensor([ex.input_ids], dtype=torch.long, device=device)
        out = model(input_ids=inp, use_cache=False, logits_to_keep=1)
        logits_last = out.logits[0, 0, :].float()
        loss_t, opt_logits = compute_decision_loss(
            logits_last,
            ex.option_token_ids,
            ex.label_index,
            label_smoothing=0.0,
            vocab_anchor_weight=0.0,
        )
        probs = F.softmax(opt_logits, dim=-1).cpu().tolist()
        pred = int(torch.argmax(opt_logits).item())
        ok = int(pred == ex.label_index)
        loss_v = float(loss_t.item())
        total_loss += loss_v
        total_correct += ok

        rec = by_task[ex.task]
        rec["correct"] += ok
        rec["total"] += 1
        rec["loss_sum"] += loss_v
        if len(ex.option_token_ids) == 2:
            p_true = float(probs[1])
            diff = float((opt_logits[1] - opt_logits[0]).item())
            rec["probs"].append(p_true)
            rec["labels"].append(ex.label_index)
            rec["diffs"].append(diff)
            if ex.label_index == 1:
                rec["pos"].append(p_true)
            else:
                rec["neg"].append(p_true)

    if was_training:
        model.train()

    task_metrics: dict[str, Any] = {}
    for task, rec in sorted(by_task.items()):
        n = rec["total"]
        m: dict[str, Any] = {
            "n": n,
            "accuracy": round(rec["correct"] / n, 4) if n else 0.0,
            "nll": round(rec["loss_sum"] / n, 5) if n else 0.0,
        }
        if rec["probs"]:
            m["auroc"] = round(compute_auroc(rec["pos"], rec["neg"]), 4)
            m["ece"] = round(compute_ece(rec["probs"], rec["labels"]), 4)
            brier = sum((p - y) ** 2 for p, y in zip(rec["probs"], rec["labels"], strict=True)) / len(rec["probs"])
            m["brier"] = round(brier, 4)
            opt_t, opt_nll = fit_binary_temperature(rec["diffs"], rec["labels"])
            m["optimal_temp"] = opt_t
            m["calibrated_nll"] = opt_nll
        task_metrics[task] = m

    n_all = len(examples)
    return {
        "n": n_all,
        "accuracy": round(total_correct / n_all, 4) if n_all else 0.0,
        "nll": round(total_loss / n_all, 5) if n_all else 0.0,
        "by_task": task_metrics,
    }


def compute_selection_score(val_m: dict[str, Any], exclude_tasks: Sequence[str] = ()) -> float:
    """Compute checkpoint selection score across active decision heads."""
    by_task = val_m.get("by_task", {})
    excluded = frozenset(exclude_tasks)
    has_crit = "criterion_noul" in by_task and "criterion_noul" not in excluded
    trib_auroc = by_task.get("tribunal_noul", {}).get("auroc", val_m["accuracy"])
    esc_task_key = (
        "escalation_choice"
        if "escalation_choice" in by_task
        else ("escalation_noul" if "escalation_noul" in by_task else "")
    )
    if esc_task_key:
        esc_auroc = by_task[esc_task_key].get("auroc", val_m["accuracy"])
        triage_acc = by_task.get("triage_choice", {}).get("accuracy", val_m["accuracy"])
        if has_crit:
            crit_auroc = by_task["criterion_noul"].get("auroc", val_m["accuracy"])
            return 0.45 * crit_auroc + 0.30 * trib_auroc + 0.20 * esc_auroc + 0.05 * triage_acc
        return 0.50 * trib_auroc + 0.35 * esc_auroc + 0.15 * triage_acc
    crit_auroc = by_task.get("criterion_noul", {}).get("auroc", val_m["accuracy"])
    return 0.65 * crit_auroc + 0.35 * trib_auroc


def _require_int(path: Path, name: str, val: Any, *, min_value: int | None = None) -> int:
    if isinstance(val, bool) or not isinstance(val, int):
        raise ConfigError(f"{path}: {name} must be an integer, got {val!r}")
    if min_value is not None and val < min_value:
        raise ConfigError(f"{path}: {name} must be >= {min_value}, got {val}")
    return val


def _require_float(
    path: Path,
    name: str,
    val: Any,
    *,
    min_value: float | None = None,
    min_exclusive: bool = False,
    max_value: float | None = None,
    max_exclusive: bool = False,
) -> float:
    if isinstance(val, bool) or not isinstance(val, (int, float)):
        raise ConfigError(f"{path}: {name} must be a finite number, got {val!r}")
    fv = float(val)
    if not math.isfinite(fv):
        raise ConfigError(f"{path}: {name} must be finite, got {val!r}")
    if min_value is not None:
        if (min_exclusive and fv <= min_value) or (not min_exclusive and fv < min_value):
            op = ">" if min_exclusive else ">="
            raise ConfigError(f"{path}: {name} must be {op} {min_value}, got {fv}")
    if max_value is not None:
        if (max_exclusive and fv >= max_value) or (not max_exclusive and fv > max_value):
            op = "<" if max_exclusive else "<="
            raise ConfigError(f"{path}: {name} must be {op} {max_value}, got {fv}")
    return fv


def _write_json_atomic(path: Path, payload: Any) -> None:
    resolved = path.resolve()
    resolved.parent.mkdir(parents=True, exist_ok=True)
    tmp_path = resolved.with_name(f".{resolved.name}.{os.getpid()}.tmp")
    rendered = json.dumps(payload, indent=2, allow_nan=False) + "\n"
    try:
        with tmp_path.open("w", encoding="utf-8") as fh:
            fh.write(rendered)
        os.replace(tmp_path, resolved)
    finally:
        if tmp_path.exists():
            tmp_path.unlink()


def load_decider_config(path: Path) -> DeciderConfig:
    raw = load_yaml(path)
    if not isinstance(raw, dict):
        raise ConfigError(f"{path}: expected YAML mapping")
    raw = dict(raw)
    if "exclude_tasks" in raw and raw["exclude_tasks"] is not None:
        raw_excl = raw["exclude_tasks"]
        if not isinstance(raw_excl, list) or not all(isinstance(t, str) and t.strip() for t in raw_excl):
            raise ConfigError(f"{path}: exclude_tasks must be a list of non-empty strings")
        raw["exclude_tasks"] = tuple(t.strip() for t in raw_excl)
    if "distill_alpha_by_task" in raw and raw["distill_alpha_by_task"] is not None:
        if not isinstance(raw["distill_alpha_by_task"], dict):
            raise ConfigError(f"{path}: distill_alpha_by_task must be a mapping")
        parsed_map: dict[str, float] = {}
        for k, v in raw["distill_alpha_by_task"].items():
            fv = _require_float(
                path,
                f"distill_alpha_by_task[{k!r}]",
                v,
                min_value=0.0,
                max_value=1.0,
            )
            parsed_map[str(k)] = fv
        raw["distill_alpha_by_task"] = parsed_map
    try:
        cfg = DeciderConfig(**raw)
    except TypeError as exc:
        raise ConfigError(f"{path}: invalid decider config fields: {exc}") from exc

    for field_name in ("model", "systemone_template", "train_data", "val_data", "output_dir"):
        val = getattr(cfg, field_name)
        if not isinstance(val, str) or not val.strip():
            raise ConfigError(f"{path}: {field_name} must be a non-empty string")
    if not isinstance(cfg.load_in_4bit, bool):
        raise ConfigError(f"{path}: load_in_4bit must be a boolean")
    if not isinstance(cfg.gradient_checkpointing, bool):
        raise ConfigError(f"{path}: gradient_checkpointing must be a boolean")

    _require_int(path, "seed", cfg.seed)
    _require_int(path, "max_length", cfg.max_length, min_value=1)
    _require_int(path, "lora_r", cfg.lora_r, min_value=0)
    _require_int(path, "lora_alpha", cfg.lora_alpha, min_value=0)
    _require_int(path, "epochs", cfg.epochs, min_value=1)
    _require_int(path, "grad_accum", cfg.grad_accum, min_value=1)
    _require_int(path, "eval_every_steps", cfg.eval_every_steps, min_value=1)

    if cfg.cuda_mem_fraction is not None:
        _require_float(
            path, "cuda_mem_fraction", cfg.cuda_mem_fraction, min_value=0.0, min_exclusive=True, max_value=1.0
        )
    _require_float(path, "lora_dropout", cfg.lora_dropout, min_value=0.0, max_value=1.0, max_exclusive=True)
    _require_float(path, "learning_rate", cfg.learning_rate, min_value=0.0, min_exclusive=True)
    _require_float(path, "min_lr_ratio", cfg.min_lr_ratio, min_value=0.0, max_value=1.0)
    _require_float(path, "warmup_ratio", cfg.warmup_ratio, min_value=0.0, max_value=1.0, max_exclusive=True)
    _require_float(path, "weight_decay", cfg.weight_decay, min_value=0.0)
    _require_float(path, "max_grad_norm", cfg.max_grad_norm, min_value=0.0, min_exclusive=True)
    _require_float(path, "label_smoothing", cfg.label_smoothing, min_value=0.0, max_value=1.0, max_exclusive=True)
    _require_float(path, "vocab_anchor_weight", cfg.vocab_anchor_weight, min_value=0.0)
    _require_float(path, "distill_alpha", cfg.distill_alpha, min_value=0.0, max_value=1.0)
    _require_float(path, "distill_temperature", cfg.distill_temperature, min_value=0.0, min_exclusive=True)
    return cfg


def cosine_lr(step: int, total_steps: int, warmup_steps: int, base_lr: float, min_lr_ratio: float) -> float:
    if step < warmup_steps:
        return base_lr * float(step + 1) / float(max(1, warmup_steps))
    progress = float(step - warmup_steps) / float(max(1, total_steps - warmup_steps))
    progress = min(1.0, max(0.0, progress))
    cosine = 0.5 * (1.0 + math.cos(math.pi * progress))
    return base_lr * (min_lr_ratio + (1.0 - min_lr_ratio) * cosine)


def train_decider(cfg: DeciderConfig) -> dict[str, Any]:
    random.seed(cfg.seed)
    torch.manual_seed(cfg.seed)
    if torch.cuda.is_available():
        torch.cuda.manual_seed_all(cfg.seed)
    configure_cuda(cfg.cuda_mem_fraction)

    spec = resolve_spec(cfg.model, cfg.model_path)
    tokenizer = load_tokenizer(spec)

    tmpl_path = Path(cfg.systemone_template)
    if not tmpl_path.is_absolute():
        tmpl_path = ROOT / tmpl_path
    tmpl_src = tmpl_path.read_text(encoding="utf-8")
    env = make_systemone_jinja_env()
    template = env.from_string(tmpl_src)

    train_path = (ROOT / cfg.train_data) if not Path(cfg.train_data).is_absolute() else Path(cfg.train_data)
    val_path = (ROOT / cfg.val_data) if not Path(cfg.val_data).is_absolute() else Path(cfg.val_data)
    out_dir = (ROOT / cfg.output_dir) if not Path(cfg.output_dir).is_absolute() else Path(cfg.output_dir)
    out_dir.mkdir(parents=True, exist_ok=True)

    train_examples, train_stats = encode_decider_dataset(
        train_path, tokenizer, template, cfg.max_length, exclude_tasks=cfg.exclude_tasks
    )
    val_examples, val_stats = encode_decider_dataset(
        val_path, tokenizer, template, cfg.max_length, exclude_tasks=cfg.exclude_tasks
    )
    if not train_examples:
        raise ConfigError(
            f"{train_path}: produced zero training examples after filtering (exclude_tasks={list(cfg.exclude_tasks)})"
        )
    if not val_examples:
        raise ConfigError(
            f"{val_path}: produced zero validation examples after filtering (exclude_tasks={list(cfg.exclude_tasks)})"
        )
    log(
        f"[decider] encoded train={len(train_examples)} (trunc={train_stats['truncated']}, max_tok={train_stats['max_tokens']}, excluded={train_stats['skipped_excluded']}) "
        f"val={len(val_examples)} (trunc={val_stats['truncated']}, max_tok={val_stats['max_tokens']}, excluded={val_stats['skipped_excluded']})"
    )

    lora_cfg = (
        LoraSettings(r=cfg.lora_r, alpha=cfg.lora_alpha, dropout=cfg.lora_dropout, targets=cfg.lora_targets)
        if cfg.lora_r > 0
        else None
    )
    run_stub = RunConfig(
        stage="sft",
        model=cfg.model,
        model_path=cfg.model_path,
        backend="hf",
        load_in_4bit=cfg.load_in_4bit,
        cuda_mem_fraction=cfg.cuda_mem_fraction,
        optim="adamw",
        seed=cfg.seed,
        output_dir=cfg.output_dir,
        data=DataSettings(train=cfg.train_data, eval=cfg.val_data, max_length=cfg.max_length),
        lora=lora_cfg,
        train={"gradient_checkpointing": cfg.gradient_checkpointing},
    )
    model = load_model(spec, run_stub)
    keep_trainable_fp32(model)
    if cfg.gradient_checkpointing and hasattr(model, "gradient_checkpointing_enable"):
        model.gradient_checkpointing_enable(gradient_checkpointing_kwargs={"use_reentrant": False})
    if hasattr(model, "config"):
        model.config.use_cache = False

    device = torch.device("cuda" if torch.cuda.is_available() else "cpu")
    trainable_params = [p for p in model.parameters() if p.requires_grad]
    n_trainable = sum(p.numel() for p in trainable_params)
    log(f"[decider] loaded {spec.name} (4bit={cfg.load_in_4bit}) trainable_params={n_trainable:,}")

    optimizer = torch.optim.AdamW(trainable_params, lr=cfg.learning_rate, weight_decay=cfg.weight_decay)

    steps_per_epoch = max(1, math.ceil(len(train_examples) / cfg.grad_accum))
    total_steps = steps_per_epoch * cfg.epochs
    warmup_steps = max(1, int(round(total_steps * cfg.warmup_ratio)))

    metrics_path = out_dir / "metrics.jsonl"
    best_dir = out_dir / "best"
    final_dir = out_dir / "final"

    def append_metric(entry: dict[str, Any]) -> None:
        with metrics_path.open("a", encoding="utf-8") as fh:
            fh.write(json.dumps(entry, allow_nan=False) + "\n")

    # Step 0 baseline validation
    t0 = time.monotonic()
    val0 = evaluate_decider(model, val_examples, device)
    log(f"[decider] step=0 baseline val={json.dumps(val0)}")
    append_metric({"step": 0, "epoch": 0.0, "event": "eval", "val": val0})

    best_score = -1.0
    best_val = val0
    best_step = 0
    global_step = 0
    rng = random.Random(cfg.seed)

    model.train()
    optimizer.zero_grad(set_to_none=True)

    for epoch in range(cfg.epochs):
        order = list(range(len(train_examples)))
        rng.shuffle(order)

        accum_loss = 0.0
        accum_w = 0.0
        accum_count = 0

        for idx_in_ep, ex_idx in enumerate(order):
            ex = train_examples[ex_idx]
            inp = torch.tensor([ex.input_ids], dtype=torch.long, device=device)
            with torch.amp.autocast("cuda", dtype=torch.bfloat16, enabled=torch.cuda.is_available()):
                out = model(input_ids=inp, use_cache=False, logits_to_keep=1)
                logits_last = out.logits[0, 0, :].float()
                raw_loss, _ = compute_decision_loss(
                    logits_last,
                    ex.option_token_ids,
                    ex.label_index,
                    label_smoothing=cfg.label_smoothing,
                    vocab_anchor_weight=cfg.vocab_anchor_weight,
                    teacher_probs=ex.teacher_probs,
                    distill_alpha=resolve_distill_alpha(cfg, ex.task),
                    distill_temperature=cfg.distill_temperature,
                )
            scaled = (raw_loss * ex.weight) / float(cfg.grad_accum)
            scaled.backward()
            accum_loss += float(raw_loss.item()) * ex.weight
            accum_w += ex.weight
            accum_count += 1

            is_boundary = (accum_count == cfg.grad_accum) or (idx_in_ep == len(order) - 1)
            if not is_boundary:
                continue

            lr = cosine_lr(global_step, total_steps, warmup_steps, cfg.learning_rate, cfg.min_lr_ratio)
            for pg in optimizer.param_groups:
                pg["lr"] = lr
            grad_norm = float(torch.nn.utils.clip_grad_norm_(trainable_params, cfg.max_grad_norm).item())
            optimizer.step()
            optimizer.zero_grad(set_to_none=True)
            global_step += 1

            mean_loss = accum_loss / max(accum_w, 1e-6)
            epoch_frac = epoch + (idx_in_ep + 1) / float(len(order))
            if global_step == 1 or global_step % 10 == 0 or global_step == total_steps:
                peak_gb = torch.cuda.max_memory_allocated() / (1024**3) if torch.cuda.is_available() else 0.0
                log(
                    f"[decider] step={global_step}/{total_steps} epoch={epoch_frac:.2f} "
                    f"loss={mean_loss:.4f} grad={grad_norm:.2f} lr={lr:.2e} peak_vram={peak_gb:.2f}GiB"
                )
                append_metric(
                    {
                        "step": global_step,
                        "epoch": round(epoch_frac, 4),
                        "event": "train",
                        "loss": round(mean_loss, 5),
                        "grad_norm": round(grad_norm, 4),
                        "lr": lr,
                        "peak_vram_gb": round(peak_gb, 3),
                    }
                )

            accum_loss = 0.0
            accum_w = 0.0
            accum_count = 0

            if global_step % cfg.eval_every_steps == 0 or idx_in_ep == len(order) - 1:
                val_m = evaluate_decider(model, val_examples, device)
                sel_score = compute_selection_score(val_m, exclude_tasks=cfg.exclude_tasks)
                log(f"[decider] step={global_step} eval score={sel_score:.4f} val={json.dumps(val_m)}")
                append_metric({"step": global_step, "epoch": round(epoch_frac, 4), "event": "eval", "score": round(sel_score, 4), "val": val_m})
                if sel_score > best_score:
                    best_score = sel_score
                    best_val = val_m
                    best_step = global_step
                    best_dir.mkdir(parents=True, exist_ok=True)
                    model.save_pretrained(best_dir)
                    tokenizer.save_pretrained(best_dir)
                    log(f"[decider] saved new best adapter at step={global_step} score={sel_score:.4f}")

    if final_dir.exists():
        shutil.rmtree(final_dir)
    if best_dir.exists():
        shutil.copytree(best_dir, final_dir)
    else:
        final_dir.mkdir(parents=True, exist_ok=True)
        model.save_pretrained(final_dir)
        tokenizer.save_pretrained(final_dir)

    elapsed_s = round(time.monotonic() - t0, 1)
    peak_gb = round(torch.cuda.max_memory_allocated() / (1024**3), 3) if torch.cuda.is_available() else 0.0
    summary = {
        "config": asdict(cfg),
        "train_data_sha256": file_sha256(train_path),
        "val_data_sha256": file_sha256(val_path),
        "train_stats": train_stats,
        "val_stats": val_stats,
        "total_steps": global_step,
        "best_step": best_step,
        "best_score": round(best_score, 4),
        "best_val": best_val,
        "baseline_val": val0,
        "elapsed_s": elapsed_s,
        "peak_vram_gb": peak_gb,
        "final_adapter": str(final_dir),
    }
    _write_json_atomic(out_dir / "training_summary.json", summary)
    log(f"[decider] DONE in {elapsed_s}s (peak {peak_gb} GiB) best_step={best_step} best_score={best_score:.4f} -> {final_dir}")
    return summary


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(prog="python -m src.decider", description="Train a System One decision model.")
    parser.add_argument("--config", type=Path, required=True, help="Decider YAML config under configs/train/")
    return parser


def main(argv: Sequence[str] | None = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    try:
        cfg = load_decider_config(args.config)
        train_decider(cfg)
    except (ConfigError, ValueError, FileNotFoundError, TypeError, OSError) as err:
        log(f"error: {err}")
        return 2
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
