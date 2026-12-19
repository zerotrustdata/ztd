# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Single replies: the targets of the preference stage, and the text GRPO rewards read."""

from __future__ import annotations

import pytest

from tests.tokenization.conversations import CONVERSATIONS

NAMES = list(CONVERSATIONS)


@pytest.mark.parametrize("name", NAMES)
def test_reply_is_the_last_turn_and_nothing_else(spec, renderer, name) -> None:
    talk = CONVERSATIONS[name]
    if talk.needs <= spec.supports:
        *prompt, last = talk.messages
        assert renderer.reply(prompt, last, talk.tools, talk.template_kwargs) == \
            renderer.turns(talk.messages, talk.tools, talk.template_kwargs)[-1]


@pytest.mark.parametrize("name", NAMES)
def test_reply_text_is_the_message_the_tokens_came_from(spec, renderer, name) -> None:
    talk = CONVERSATIONS[name]
    if not talk.needs <= spec.supports:
        return
    for index, message in enumerate(talk.messages):
        if message["role"] != "assistant" or message.get("tool_calls"):
            continue
        history = talk.messages[:index]
        prompt = renderer.prompt_text(history, talk.tools, talk.template_kwargs)
        reply = renderer.reply(history, message, talk.tools, talk.template_kwargs)
        assert renderer.encode(prompt) == reply.prompt_ids
        after_the_stop = renderer.encode(" never read")
        assert renderer.reply_text(prompt, reply.reply_ids + after_the_stop) == message["content"].strip()


def test_a_reply_cut_off_while_reasoning_is_empty(spec, renderer) -> None:
    if "reasoning" not in spec.supports:
        return
    talk = CONVERSATIONS["reasoning"]
    prompt = renderer.prompt_text(talk.messages[:1], None, talk.template_kwargs)
    ids = renderer.reply(talk.messages[:1], talk.messages[1], None, talk.template_kwargs).reply_ids
    tail = prompt[prompt.rfind("USR1"):]
    checked = 0
    for end in range(len(ids)):
        seen = tail + renderer.tokenizer.decode(ids[:end])
        if spec.reasoning.open in seen and spec.reasoning.close not in seen:
            assert renderer.reply_text(prompt, ids[:end]) == ""
            checked += 1
    assert checked > 3


def test_reasoning_marker_in_user_text_does_not_blank_the_reply(spec, renderer) -> None:
    if not spec.reasoning or any(token in spec.reasoning.open for token in renderer.special_tokens):
        return
    messages = [{"role": "user", "content": f"Explain the {spec.reasoning.open} tag."}]
    prompt = renderer.prompt_text(messages, None, spec.thinking_kwargs(True))
    tail_start = max((prompt.rfind(t) + len(t) for t in spec.end_of_turn if t in prompt), default=0)
    if spec.reasoning.open in prompt[tail_start:]:
        return  # template itself opened reasoning in the generation prompt
    reply_ids = renderer.encode(f"It marks thoughts.{spec.end_of_turn[0]}")
    assert renderer.reply_text(prompt, reply_ids) == "It marks thoughts."
