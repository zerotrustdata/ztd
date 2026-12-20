# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Round trips, BOS/EOS duplication, stop tokens and padding."""

from __future__ import annotations

import torch
from transformers import GenerationConfig
from trl.trainer.sft_trainer import DataCollatorForLanguageModeling

from src.render import IGNORE
from tests.tokenization.conversations import CONVERSATIONS

TEXTS = (
    "Be brief.",
    "two  spaces, a\ttab and\n\n\nnewlines",
    "na\u00efve caf\u00e9 \u65e5\u672c\u8a9e \u0645\u0631\u062d\u0628\u0627 \U0001f680",
    "def f(x):\n    return {'a': x[0], \"b\": 1e-5}\n",
)


def test_plain_text_round_trips(tokenizer) -> None:
    for text in TEXTS:
        assert tokenizer.decode(tokenizer.encode(text, add_special_tokens=False)) == text


def test_special_tokens_round_trip(tokenizer) -> None:
    for token_id, token in tokenizer.added_tokens_decoder.items():
        if token.special:
            assert tokenizer.encode(str(token), add_special_tokens=False) == [token_id], token
            assert tokenizer.decode([token_id]) == str(token)


def test_bos_is_not_doubled(spec, tokenizer, renderer) -> None:
    bos = tokenizer.bos_token_id
    if bos is None:
        return
    for conversation in CONVERSATIONS.values():
        if conversation.needs <= spec.supports:
            for example in renderer.examples(conversation.messages, conversation.tools, conversation.template_kwargs):
                assert example.input_ids[:2] != [bos, bos]


def test_server_stops_on_every_end_of_turn_token(spec, tokenizer, renderer) -> None:
    stops = {tokenizer.eos_token_id}
    try:
        configured = GenerationConfig.from_pretrained(spec.repo, revision=spec.revision).eos_token_id
    except OSError:  # The repo ships no generation_config.json; the server then uses the tokenizer's EOS.
        configured = None
    if configured is not None:
        stops |= set(configured if isinstance(configured, list) else [configured])
    assert renderer.stop_ids <= stops


def test_padding_is_on_the_right_and_carries_no_loss(tokenizer, renderer) -> None:
    # The last sequence: templates that rewrite history split a conversation into several.
    short, long = (renderer.examples(CONVERSATIONS[name].messages)[-1] for name in ("single", "multi_turn"))
    collate = DataCollatorForLanguageModeling(pad_token_id=tokenizer.pad_token_id)
    batch = collate([{"input_ids": e.input_ids, "labels": e.labels} for e in (short, long)])
    n, width = len(short.input_ids), len(long.input_ids)
    assert n < width
    assert batch["input_ids"][0, :n].tolist() == short.input_ids
    assert batch["labels"][0].tolist() == short.labels + [IGNORE] * (width - n)
    assert batch["attention_mask"][0].tolist() == [1] * n + [0] * (width - n)
    # The real end-of-turn token keeps its loss even when the pad token is the same token.
    assert batch["labels"][0, n - 1].item() in renderer.stop_ids
    assert torch.equal(batch["labels"][1], torch.tensor(long.labels))


def test_generation_batches_pad_on_the_left(tokenizer, renderer) -> None:
    prompts = [renderer.prompt(CONVERSATIONS[name].messages[:-1]) for name in ("single", "whitespace_unicode")]
    batch = tokenizer.pad({"input_ids": prompts}, padding_side="left")
    for ids, mask, prompt in zip(batch["input_ids"], batch["attention_mask"], prompts, strict=True):
        assert ids[-len(prompt):] == prompt
        assert mask == [0] * (len(ids) - len(prompt)) + [1] * len(prompt)
