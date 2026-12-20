# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Suite scoring over flat SFT, preference, and GRPO JSONL files."""

from __future__ import annotations

import statistics
from collections.abc import Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from eval.engines import Engine
from src.data import DataError, load_grpo, load_pref, load_sft
from src.render import RenderError, Renderer, truncate
from src.rewards import REWARDS, needs_raw_reply, row_fields

# Metrics where lower is better; every other tracked metric (accuracy, margin, rewards) is higher-is-better.
LOWER_IS_BETTER = frozenset({"loss", "cut_off"})


@dataclass(frozen=True)
class SuiteResult:
    suite: str
    kind: str
    count: int
    metrics: dict[str, float]
    replies: tuple[dict[str, Any], ...] = ()


def score_sft(name: str, path: Path, renderer: Renderer, engine: Engine, *,
              max_length: int, default_enable_thinking: bool | None = None) -> SuiteResult:
    """Mean negative log-likelihood per reply token across all rendered assistant turns."""
    nlls: list[float] = []
    for row in load_sft(path):
        thinking = default_enable_thinking if row.enable_thinking is None else row.enable_thinking
        try:
            examples = renderer.examples(row.messages, row.tools, renderer.spec.thinking_kwargs(thinking))
        except RenderError as err:
            raise DataError(f"{row.where}: {err}") from err
        for example in examples:
            cut = truncate(example, max_length)
            if cut is None:
                continue
            for start, end in cut.spans:
                lps = engine.reply_logprobs(cut.input_ids[:start], cut.input_ids[start:end])
                nlls.extend(-lp for lp in lps)
    if not nlls:
        raise DataError(f"{path}: no SFT turns fit in max_length {max_length}")
    return SuiteResult(name, "sft", len(nlls), {"loss": statistics.fmean(nlls)})


def score_pref(name: str, path: Path, renderer: Renderer, engine: Engine, *,
               max_length: int, default_enable_thinking: bool | None = None) -> SuiteResult:
    """Pair accuracy (chosen mean reply logp > rejected) and mean logp margin."""
    accuracies: list[float] = []
    margins: list[float] = []
    for row in load_pref(path):
        thinking = default_enable_thinking if row.enable_thinking is None else row.enable_thinking
        kwargs = renderer.spec.thinking_kwargs(thinking)
        try:
            chosen = renderer.reply(row.prompt, row.chosen, row.tools, kwargs)
            rejected = renderer.reply(row.prompt, row.rejected, row.tools, kwargs)
        except RenderError as err:
            raise DataError(f"{row.where}: {err}") from err
        if len(chosen.prompt_ids) + max(len(chosen.reply_ids), len(rejected.reply_ids)) > max_length:
            continue
        c_lp = statistics.fmean(engine.reply_logprobs(chosen.prompt_ids, chosen.reply_ids))
        r_lp = statistics.fmean(engine.reply_logprobs(rejected.prompt_ids, rejected.reply_ids))
        margins.append(c_lp - r_lp)
        accuracies.append(1.0 if c_lp > r_lp else 0.0)
    if not accuracies:
        raise DataError(f"{path}: no preference pairs fit in max_length {max_length}")
    return SuiteResult(name, "pref", len(accuracies), {
        "pair_accuracy": statistics.fmean(accuracies),
        "margin": statistics.fmean(margins),
    })


def score_grpo(name: str, path: Path, renderer: Renderer, engine: Engine, *,
               rewards: Sequence[str], max_length: int, max_tokens: int,
               default_enable_thinking: bool | None = None) -> SuiteResult:
    """Mean score for each configured reward plus cut_off share (replies hitting max_tokens)."""
    rows = load_grpo(path, rewards)
    stops = renderer.stop_ids | {renderer.tokenizer.eos_token_id}
    buckets: dict[str, list[float]] = {r: [] for r in rewards}
    cut_offs: list[float] = []
    replies: list[dict[str, Any]] = []
    for row in rows:
        thinking = default_enable_thinking if row.enable_thinking is None else row.enable_thinking
        try:
            prompt_text = renderer.prompt_text(row.prompt, row.tools, renderer.spec.thinking_kwargs(thinking))
        except RenderError as err:
            raise DataError(f"{row.where}: {err}") from err
        prompt_ids = renderer.encode(prompt_text)
        if len(prompt_ids) + max_tokens > max_length:
            continue
        gen_ids, cut_off = engine.generate(prompt_ids, max_tokens, stops)
        visible = renderer.reply_text(prompt_text, gen_ids)
        raw = renderer.raw_reply_text(prompt_text, gen_ids)
        cut_offs.append(1.0 if cut_off else 0.0)
        row_scores: dict[str, float] = {}
        for rname in rewards:
            text = raw if needs_raw_reply(rname) else visible
            val = float(REWARDS[rname](text, **{k: row.fields[k] for k in row_fields(rname)}))
            buckets[rname].append(val)
            row_scores[rname] = val
        replies.append({
            "suite": name,
            "where": row.where,
            "reply": visible,
            "raw_reply": raw,
            "cut_off": cut_off,
            "scores": row_scores,
        })
    if not cut_offs:
        raise DataError(f"{path}: no GRPO prompts fit in max_length {max_length} with max_tokens {max_tokens}")
    metrics = {r: statistics.fmean(vals) for r, vals in buckets.items()}
    metrics["cut_off"] = statistics.fmean(cut_offs)
    return SuiteResult(name, "grpo", len(cut_offs), metrics, tuple(replies))
