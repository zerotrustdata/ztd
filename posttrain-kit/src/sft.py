# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Stage 1: supervised fine-tuning.

    python -m src.sft --config configs/train/sft.yaml [--set key=value] [--resume]
"""

from __future__ import annotations

from collections.abc import Sequence
from pathlib import Path
from typing import TYPE_CHECKING

from src.common import Stage, log, run_stage, trl_config
from src.config import ROOT, DataSettings
from src.data import DataError, check_dropped, load_sft

if TYPE_CHECKING:
    from datasets import Dataset
    from transformers import Trainer

    from src.render import Renderer


def sft_dataset(path: Path, renderer: Renderer, settings: DataSettings) -> Dataset:
    """Tokenized rows with labels. TRL leaves such rows as they are."""
    from datasets import Dataset

    from src.render import RenderError, truncate

    kept, shortened, dropped = [], 0, 0
    rows = load_sft(path)
    for row in rows:
        thinking = settings.default_enable_thinking if row.enable_thinking is None else row.enable_thinking
        try:
            examples = renderer.examples(row.messages, row.tools, renderer.spec.thinking_kwargs(thinking))
        except RenderError as err:
            raise DataError(f"{row.where}: {err}") from err
        for example in examples:
            cut = truncate(example, settings.max_length)
            if cut is None:
                dropped += 1
                continue
            shortened += len(cut.spans) < len(example.spans)
            kept.append(cut)
    check_dropped(path, "sequences", len(kept), dropped, settings.max_length, settings.max_dropped_fraction)
    trained = sum(end - start for example in kept for start, end in example.spans)
    log(f"{path.name}: {len(rows)} rows, {len(kept)} sequences ({shortened} shortened, {dropped} dropped), "
        f"{trained} of {sum(len(e.input_ids) for e in kept)} tokens trained")
    return Dataset.from_dict({"input_ids": [e.input_ids for e in kept], "labels": [e.labels for e in kept]})


def build(stage: Stage) -> Trainer:
    from trl import SFTConfig, SFTTrainer

    data = stage.run.data
    return SFTTrainer(
        model=stage.model, args=trl_config(SFTConfig, stage.args), processing_class=stage.renderer.tokenizer,
        train_dataset=sft_dataset(ROOT / data.train, stage.renderer, data),
        eval_dataset=sft_dataset(ROOT / data.eval, stage.renderer, data) if data.eval else None)


def main(argv: Sequence[str] | None = None) -> int:
    return run_stage("sft", build, argv)


if __name__ == "__main__":
    raise SystemExit(main())
