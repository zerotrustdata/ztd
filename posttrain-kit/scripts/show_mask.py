# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Print one SFT row as the model sees it, with the trained tokens highlighted.

    python -m scripts.show_mask --model qwen3-4b --data rows.jsonl --row 0

Trained tokens are green (or wrapped in [[ ]] with --plain); everything else carries no loss.
"""

from __future__ import annotations

import argparse
import sys
from collections.abc import Sequence
from pathlib import Path

from src.adapter import load_spec, load_tokenizer
from src.config import ConfigError
from src.data import DataError, load_sft
from src.render import Example, Renderer, RenderError

GREEN, DIM, RESET = "\033[1;32m", "\033[2m", "\033[0m"


def show(example: Example, renderer: Renderer, *, plain: bool, token_ids: bool) -> str:
    def text(start: int, end: int) -> str:
        ids = example.input_ids[start:end]
        if token_ids:
            return "".join(f"{renderer.tokenizer.decode([token])!r}:{token} " for token in ids)
        return renderer.tokenizer.decode(ids)

    parts, position = [], 0
    for start, end in example.spans:
        before, trained = text(position, start), text(start, end)
        parts.append(f"{before}[[{trained}]]" if plain else f"{DIM}{before}{RESET}{GREEN}{trained}{RESET}")
        position = end
    return "".join(parts)


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--model", required=True, help="a name from configs/models.yaml")
    parser.add_argument("--data", required=True, type=Path, help="SFT JSONL file")
    parser.add_argument("--row", type=int, default=0, help="row number, from 0")
    parser.add_argument("--ids", action="store_true", help="print each token with its ID")
    parser.add_argument("--plain", action="store_true", help="no colour; mark trained text with [[ ]]")
    args = parser.parse_args(argv)
    try:
        spec = load_spec(args.model)
        rows = load_sft(args.data)
        if not 0 <= args.row < len(rows):
            parser.error(f"--row must be between 0 and {len(rows) - 1}")
        row = rows[args.row]
        renderer = Renderer(spec, load_tokenizer(spec))
        examples = renderer.examples(row.messages, row.tools, spec.thinking_kwargs(row.enable_thinking))
    except (ConfigError, DataError, RenderError, OSError) as err:
        print(f"error: {err}", file=sys.stderr)
        return 1
    for n, example in enumerate(examples, 1):
        trained = sum(end - start for start, end in example.spans)
        print(f"--- sequence {n} of {len(examples)}: {len(example.input_ids)} tokens, {trained} trained",
              file=sys.stderr)
        print(show(example, renderer, plain=args.plain, token_ids=args.ids))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
