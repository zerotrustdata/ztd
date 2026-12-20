# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Golden token IDs. Any change in a template, tokenizer or the renderer shows up here.

Update on purpose only, with `make golden`, and read the diff before committing it.
"""

from __future__ import annotations

import hashlib
import json
from pathlib import Path
from typing import Any

import pytest
from transformers import PreTrainedTokenizerBase

from tests.tokenization.conversations import CONVERSATIONS

GOLDEN_DIR = Path(__file__).parent / "golden"


def _snapshot(spec, tokenizer: PreTrainedTokenizerBase, renderer) -> dict[str, Any]:
    template = tokenizer.chat_template
    text = template if isinstance(template, str) else json.dumps(template, sort_keys=True)
    rendered = {
        name: [{"input_ids": e.input_ids, "spans": [list(span) for span in e.spans]}
               for e in renderer.examples(c.messages, c.tools, c.template_kwargs)]
        for name, c in CONVERSATIONS.items() if c.needs <= spec.supports
    }
    return {"repo": spec.repo, "revision": spec.revision,
            "template_sha256": hashlib.sha256(text.encode("utf-8")).hexdigest(), "conversations": rendered}


def _first_difference(tokenizer: PreTrainedTokenizerBase, name: str, old: list[dict], new: list[dict]) -> str:
    if len(old) != len(new):
        return f"{name}: {len(old)} sequences before, {len(new)} now"
    for n, (a, b) in enumerate(zip(old, new, strict=True)):
        ids_a, ids_b = a["input_ids"], b["input_ids"]
        if ids_a != ids_b:
            at = next((i for i, (x, y) in enumerate(zip(ids_a, ids_b)) if x != y), min(len(ids_a), len(ids_b)))
            return (f"{name}[{n}]: token IDs differ from position {at}\n"
                    f"  before: {tokenizer.decode(ids_a[max(0, at - 8):at + 8])!r}\n"
                    f"  now:    {tokenizer.decode(ids_b[max(0, at - 8):at + 8])!r}")
        if a["spans"] != b["spans"]:
            return f"{name}[{n}]: same tokens, different loss spans: {a['spans']} before, {b['spans']} now"
    return f"{name}: changed"


def test_token_ids_match_the_golden_file(spec, tokenizer, renderer, request: pytest.FixtureRequest) -> None:
    path = GOLDEN_DIR / f"{spec.name}.json"
    current = _snapshot(spec, tokenizer, renderer)
    if request.config.getoption("--update-golden"):
        GOLDEN_DIR.mkdir(exist_ok=True)
        path.write_text(json.dumps(current, separators=(",", ":")).replace('"conversations":', '\n"conversations":')
                        .replace('],"', '],\n"') + "\n", encoding="utf-8")
        return
    assert path.exists(), f"no golden file for {spec.name}; run `make golden` and review the result"
    golden = json.loads(path.read_text(encoding="utf-8"))
    problems = [_first_difference(tokenizer, name, golden["conversations"].get(name, []), now)
                for name, now in current["conversations"].items() if golden["conversations"].get(name) != now]
    gone = golden["conversations"].keys() - current["conversations"].keys()
    problems += [f"{name}: no longer rendered" for name in gone]
    assert not problems, "\n".join(problems)
    for key in ("repo", "revision", "template_sha256"):
        assert golden[key] == current[key], f"{key} changed but the test conversations render the same"
