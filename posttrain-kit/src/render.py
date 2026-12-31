# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Conversations to token IDs and loss masks. Every stage and the eval harness render through here.

The loss mask is a prefix diff. For each assistant turn:

    prompt = template(history, add_generation_prompt=True)     what the server feeds the model
    full   = template(history + [turn])
    reply  = full with prompt removed                          what the model has to generate

The prompt is never trained on. The reply is, up to and including its end-of-turn token; whitespace a
template adds after that token is dropped, because the server has already stopped there.
"""

from __future__ import annotations

import json
from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from typing import Any

from transformers import PreTrainedTokenizerBase

from src.adapter import ModelSpec

IGNORE = -100
ROLES = frozenset({"system", "user", "assistant", "tool"})
Message = Mapping[str, Any]


class RenderError(ValueError):
    """This conversation cannot be rendered faithfully by this model's template."""


@dataclass(frozen=True)
class Turn:
    """One assistant turn: the exact serving prompt and the tokens the model must produce."""

    prompt_ids: list[int]
    reply_ids: list[int]


@dataclass(frozen=True)
class Example:
    """One training sequence. `spans` are the [start, end) ranges that carry loss."""

    input_ids: list[int]
    spans: list[tuple[int, int]]

    @property
    def labels(self) -> list[int]:
        labels = [IGNORE] * len(self.input_ids)
        for start, end in self.spans:
            labels[start:end] = self.input_ids[start:end]
        return labels


class Renderer:
    def __init__(self, spec: ModelSpec, tokenizer: PreTrainedTokenizerBase) -> None:
        self.spec = spec
        self.tokenizer = tokenizer
        self.stop_ids = frozenset(self._single_id(token) for token in spec.end_of_turn)
        added = tokenizer.added_tokens_decoder.values()
        self.special_tokens = tuple(sorted({str(token) for token in added if token.special}))

    def _single_id(self, token: str) -> int:
        ids = self.tokenizer.encode(token, add_special_tokens=False)
        if len(ids) != 1:
            raise RenderError(f"{self.spec.name}: end_of_turn token {token!r} encodes to {len(ids)} tokens")
        return ids[0]

    # --- public API -----------------------------------------------------------------------------

    def prompt(self, messages: Sequence[Message], tools: Sequence[Mapping[str, Any]] | None = None,
               template_kwargs: Mapping[str, Any] | None = None) -> list[int]:
        """The token IDs the server feeds the model to get the next assistant turn."""
        return self.encode(self.prompt_text(messages, tools, template_kwargs))

    def prompt_text(self, messages: Sequence[Message], tools: Sequence[Mapping[str, Any]] | None = None,
                    template_kwargs: Mapping[str, Any] | None = None) -> str:
        """The same prompt as text. encode() gives its token IDs."""
        return self._template(self._normalize(messages, tools), tools, self._kwargs(template_kwargs), True)

    def encode(self, text: str) -> list[int]:
        # The template already wrote BOS when the model uses one.
        return self.tokenizer.encode(text, add_special_tokens=False)

    def reply(self, prompt: Sequence[Message], reply: Message, tools: Sequence[Mapping[str, Any]] | None = None,
              template_kwargs: Mapping[str, Any] | None = None) -> Turn:
        """One reply behind its prompt. Assistant turns inside the prompt are context, not targets."""
        *history, last = self._normalize([*prompt, reply], tools)
        return self._turn(history, last, tools, self._kwargs(template_kwargs), len(history))

    def raw_reply_text(self, prompt_text: str, reply_ids: Sequence[int]) -> str:
        """Generated reply up to the first stop/EOS token, preserving reasoning blocks intact.

        Used by opt-in security rewards (e.g. reasoning-confidentiality checks) that must inspect
        everything the model emitted, including reasoning channels.
        """
        stops = self.stop_ids | {self.tokenizer.eos_token_id}
        end = next((i for i, token in enumerate(reply_ids) if token in stops), len(reply_ids))
        text = self.tokenizer.decode(list(reply_ids[:end]), skip_special_tokens=False,
                                     clean_up_tokenization_spaces=False)
        marks = self.spec.reasoning
        if marks:
            # Check only the assistant generation prompt after the last end-of-turn token, never user text.
            tail_start = max((prompt_text.rfind(t) + len(t) for t in self.spec.end_of_turn if t in prompt_text),
                             default=0)
            tail = prompt_text[tail_start:]
            if tail.rfind(marks.open) > tail.rfind(marks.close):
                text = marks.open + text
        return text

    def reply_text(self, prompt_text: str, reply_ids: Sequence[int]) -> str:
        """What the user would read of a generated reply: no reasoning, nothing from the stop token on.

        A reply that was cut off while still reasoning has no answer, so it comes back empty.
        """
        text = self.raw_reply_text(prompt_text, reply_ids)
        marks = self.spec.reasoning
        if marks:
            while marks.open in text:
                before, _, rest = text.partition(marks.open)
                _, closed, after = rest.partition(marks.close)
                if not closed:
                    return ""
                text = before + after
        return text.strip()

    def action_start(self, reply_ids: Sequence[int]) -> int:
        """Index of the first reply token after the last reasoning-close marker, else 0."""
        marks = self.spec.reasoning
        if not marks:
            return 0
        close_ids = self.encode(marks.close)
        width = len(close_ids)
        if not width or len(reply_ids) < width:
            return 0
        ids = list(reply_ids)
        for index in range(len(ids) - width, -1, -1):
            if ids[index:index + width] == close_ids:
                return index + width
        return 0

    def turns(self, messages: Sequence[Message], tools: Sequence[Mapping[str, Any]] | None = None,
              template_kwargs: Mapping[str, Any] | None = None) -> list[Turn]:
        """Every assistant turn, each behind its exact serving prompt."""
        history = self._normalize(messages, tools)
        kwargs = self._kwargs(template_kwargs)
        indexes = [i for i, message in enumerate(history) if message["role"] == "assistant"]
        if not indexes:
            raise RenderError(f"{self.spec.name}: conversation has no assistant turn")
        return [self._turn(history[:i], history[i], tools, kwargs, i) for i in indexes]

    def examples(self, messages: Sequence[Message], tools: Sequence[Mapping[str, Any]] | None = None,
                 template_kwargs: Mapping[str, Any] | None = None) -> list[Example]:
        """Training sequences covering every assistant turn once.

        Turns share a sequence while each prompt continues the tokens before it. When the template
        rewrites history instead, the turn starts a new sequence.
        """
        examples: list[Example] = []
        for turn in self.turns(messages, tools, template_kwargs):
            spans: list[tuple[int, int]] = []
            if examples and turn.prompt_ids[:len(examples[-1].input_ids)] == examples[-1].input_ids:
                spans = examples.pop().spans
            start = len(turn.prompt_ids)
            ids = turn.prompt_ids + turn.reply_ids
            examples.append(Example(ids, [*spans, (start, len(ids))]))
        return examples

    # --- internals ------------------------------------------------------------------------------

    def _turn(self, history: list[dict], reply: dict, tools: Sequence[Mapping[str, Any]] | None,
              kwargs: dict[str, Any], index: int) -> Turn:
        where = f"{self.spec.name}: message {index}"
        switch = self.spec.thinking_switch
        if reply.get("reasoning") and switch and kwargs.get(switch) is not True:
            raise RenderError(f"{where}: has reasoning, so {switch} must be set to true on the row or in "
                              "template_kwargs; otherwise the prompt would not ask for reasoning")
        prompt = self._template(history, tools, kwargs, True)
        full = self._template([*history, reply], tools, kwargs, False)
        marks = self.spec.reasoning
        empty_thought = marks.open + marks.close if marks else ""
        if full.startswith(prompt):
            text = full[len(prompt):]
        elif (marks and not reply.get("reasoning") and prompt.endswith(marks.open)
              and full.startswith(prompt.removesuffix(marks.open))):
            text = marks.close + full[len(prompt) - len(marks.open):]
        elif (marks and not reply.get("reasoning") and prompt.endswith(empty_thought)
              and full.startswith(prompt.removesuffix(empty_thought))):
            text = full[len(prompt) - len(empty_thought):]
        else:
            raise RenderError(f"{where}: the template rewrites the prompt once the reply is added, so "
                              "there is no faithful way to train this turn")
        self._check_nothing_dropped(text, reply, where)
        return Turn(self.encode(prompt), self._cut_at_end_of_turn(self.encode(text), where))

    def _cut_at_end_of_turn(self, ids: list[int], where: str) -> list[int]:
        stops = [i for i, token in enumerate(ids) if token in self.stop_ids]
        if not stops:
            raise RenderError(f"{where}: reply has no end-of-turn token {self.spec.end_of_turn}")
        end = stops[0] + 1
        if self.tokenizer.decode(ids[end:]).strip():
            raise RenderError(f"{where}: text after the first end-of-turn token; the server would stop early")
        return ids[:end]

    def _check_nothing_dropped(self, text: str, reply: Message, where: str) -> None:
        for key in ("content", "reasoning"):
            if (reply.get(key) or "").strip() not in text:
                raise RenderError(f"{where}: the template dropped or changed the {key}")
        for call in reply.get("tool_calls", ()):
            if call["function"]["name"] not in text:
                raise RenderError(f"{where}: the template dropped a tool call")

    def _template(self, messages: Sequence[Message], tools: Sequence[Mapping[str, Any]] | None,
                  kwargs: Mapping[str, Any], generation_prompt: bool) -> str:
        try:
            return self.tokenizer.apply_chat_template(
                list(messages), tools=list(tools) if tools else None, tokenize=False,
                add_generation_prompt=generation_prompt, **kwargs)
        except Exception as err:  # Templates raise whatever Jinja hits; the cause is kept.
            raise RenderError(f"{self.spec.name}: chat template failed: {err}") from err

    def _kwargs(self, overrides: Mapping[str, Any] | None) -> dict[str, Any]:
        return {**self.spec.template_kwargs, **(overrides or {})}

    def _normalize(self, messages: Sequence[Message], tools: Sequence[Mapping[str, Any]] | None) -> list[dict]:
        """The message shape vLLM hands to the template: string content, object arguments, both
        spellings of the reasoning key."""
        self._require("tools", bool(tools), "tool definitions")
        normalized = []
        for index, message in enumerate(messages):
            where = f"{self.spec.name}: message {index}"
            role, content = message.get("role"), message.get("content")
            if role not in ROLES:
                raise RenderError(f"{where}: unknown role {role!r}")
            if content is not None and not isinstance(content, str):
                raise RenderError(f"{where}: content must be a string or null")
            self._require("system", role == "system", "a system message")
            out: dict[str, Any] = {"role": role, "content": content or ""}
            reasoning = message.get("reasoning") or message.get("reasoning_content")
            if reasoning:
                self._require("reasoning", True, "reasoning")
                out["reasoning"] = out["reasoning_content"] = reasoning
            elif role == "assistant" and self.spec.require_reasoning_field:
                # Matches llama.cpp/common/parsers/k2-horizon.cpp: templates that require a thinking
                # field on every assistant turn receive an empty string when no reasoning is present.
                out["reasoning"] = out["reasoning_content"] = ""
            calls = message.get("tool_calls")
            if calls:
                self._require("tools", True, "tool calls")
                self._require("parallel_tools", len(calls) > 1, "several tool calls in one turn")
                out["tool_calls"] = [self._normalize_call(call, where) for call in calls]
            for key in ("tool_call_id", "name"):
                if message.get(key):
                    out[key] = message[key]
            self._reject_special_text(out, where)
            normalized.append(out)
        return normalized

    @staticmethod
    def _normalize_call(call: Mapping[str, Any], where: str) -> dict[str, Any]:
        function = dict(call["function"])
        arguments = function.get("arguments") or {}
        if isinstance(arguments, str):
            try:
                arguments = json.loads(arguments)
            except json.JSONDecodeError as err:
                raise RenderError(f"{where}: tool call arguments are not valid JSON: {err}") from err
        if not isinstance(arguments, dict):
            raise RenderError(f"{where}: tool call arguments must be a JSON object")
        function["arguments"] = arguments
        return {**call, "type": "function", "function": function}

    def _require(self, feature: str, needed: bool, what: str) -> None:
        if needed and feature not in self.spec.supports:
            raise RenderError(f"{self.spec.name}: the template does not support {what} (supports: "
                              f"{', '.join(sorted(self.spec.supports)) or 'nothing extra'})")

    def _reject_special_text(self, message: Message, where: str) -> None:
        """Control tokens written as text inside a message would become real control tokens."""
        text = json.dumps(message, ensure_ascii=False)
        for token in self.special_tokens:
            if token in text:
                raise RenderError(f"{where}: contains the control token {token!r} as text")


def truncate(example: Example, max_length: int) -> Example | None:
    """Cut to max_length by dropping whole trailing turns. None if not even the first turn fits."""
    spans = [span for span in example.spans if span[1] <= max_length]
    if not spans:
        return None
    return Example(example.input_ids[:spans[-1][1]], spans)
