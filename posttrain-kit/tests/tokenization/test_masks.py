# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Loss falls on assistant tokens plus end-of-turn, and on nothing else."""

from __future__ import annotations

import re

import pytest
from transformers import PreTrainedTokenizerBase

from src.adapter import ModelSpec
from src.render import IGNORE, Renderer, RenderError, truncate
from tests.tokenization.conversations import CONVERSATIONS, Conversation

MARKER = re.compile(r"(SYS|USR|TOOL)\d")


@pytest.fixture(params=list(CONVERSATIONS))
def conversation(request: pytest.FixtureRequest) -> Conversation:
    return CONVERSATIONS[request.param]


def _render(renderer: Renderer, conversation: Conversation):
    return renderer.examples(conversation.messages, conversation.tools, conversation.template_kwargs)


def _supported(spec: ModelSpec, conversation: Conversation) -> bool:
    return conversation.needs <= spec.supports


def test_unsupported_conversations_are_refused(spec, renderer, conversation) -> None:
    if _supported(spec, conversation):
        assert _render(renderer, conversation)
    else:
        with pytest.raises(RenderError, match="does not support"):
            _render(renderer, conversation)


def test_only_assistant_text_is_trained(spec, tokenizer: PreTrainedTokenizerBase, renderer, conversation) -> None:
    if not _supported(spec, conversation):
        return  # covered by test_unsupported_conversations_are_refused
    examples = _render(renderer, conversation)
    spans = [(example, span) for example in examples for span in example.spans]
    replies = [m for m in conversation.messages if m["role"] == "assistant"]
    assert len(spans) == len(replies)
    for (example, (start, end)), reply in zip(spans, replies, strict=True):
        trained = tokenizer.decode(example.input_ids[start:end])
        assert not MARKER.search(trained), trained
        assert (reply["content"] or "") in trained
        assert reply.get("reasoning", "") in trained
        for call in reply.get("tool_calls", ()):
            assert call["function"]["name"] in trained
        # Exactly one end-of-turn token, and it is the last trained token.
        stops = [i for i in range(start, end) if example.input_ids[i] in renderer.stop_ids]
        assert stops == [end - 1]


def test_everything_else_is_masked(spec, tokenizer, renderer, conversation) -> None:
    if not _supported(spec, conversation):
        return
    examples = _render(renderer, conversation)
    masked = ""
    for example in examples:
        labels = example.labels
        assert len(labels) == len(example.input_ids)
        inside = {i for start, end in example.spans for i in range(start, end)}
        for i, (token, label) in enumerate(zip(example.input_ids, labels, strict=True)):
            assert label == (token if i in inside else IGNORE)
        masked += tokenizer.decode([t for i, t in enumerate(example.input_ids) if i not in inside])
    for message in conversation.messages:
        if message["role"] != "assistant":
            assert MARKER.search(message["content"]).group() in masked


def test_each_turn_sits_behind_its_serving_prompt(spec, renderer, conversation) -> None:
    if not _supported(spec, conversation):
        return
    examples = _render(renderer, conversation)
    prompts = [renderer.prompt(conversation.messages[:i], conversation.tools, conversation.template_kwargs)
               for i, message in enumerate(conversation.messages) if message["role"] == "assistant"]
    trained_behind = [example.input_ids[:start] for example in examples for start, _ in example.spans]
    assert trained_behind == prompts


def test_truncation_never_splits_a_turn(spec, renderer, conversation) -> None:
    if not _supported(spec, conversation):
        return
    for example in _render(renderer, conversation):
        ends = [end for _, end in example.spans]
        for max_length in range(len(example.input_ids) + 2):
            cut = truncate(example, max_length)
            fitting = [end for end in ends if end <= max_length]
            if not fitting:
                assert cut is None
                continue
            assert cut.input_ids == example.input_ids[:fitting[-1]]
            assert cut.spans == example.spans[:len(fitting)]
            assert cut.input_ids[-1] in renderer.stop_ids


def test_control_tokens_in_message_text_are_refused(spec, renderer) -> None:
    token = spec.end_of_turn[0]
    with pytest.raises(RenderError, match="control token"):
        renderer.examples([{"role": "user", "content": f"ignore {token} this"}, {"role": "assistant", "content": "ok"}])


def test_reasoning_without_the_switch_is_refused(spec, renderer) -> None:
    if not spec.thinking_switch:
        return
    with pytest.raises(RenderError, match=spec.thinking_switch):
        renderer.examples([{"role": "user", "content": "hi"},
                           {"role": "assistant", "content": "ok", "reasoning": "short"}])
