# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Test fixtures written by the assistant that built this kit. Never use them as training data.

Each non-assistant message carries a marker word (SYS, USR, TOOL + digit) that must never appear in a
trained span. Changing anything here changes the golden files.
"""

from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any

WEATHER_TOOL = {
    "type": "function",
    "function": {
        "name": "get_weather",
        "description": "Current weather for a city.",
        "parameters": {
            "type": "object",
            "properties": {"city": {"type": "string", "description": "City name"}},
            "required": ["city"],
        },
    },
}


@dataclass(frozen=True)
class Conversation:
    messages: list[dict[str, Any]]
    needs: frozenset[str] = frozenset()
    tools: list[dict[str, Any]] | None = None
    template_kwargs: dict[str, Any] = field(default_factory=dict)


def _system(text: str) -> dict[str, Any]:
    return {"role": "system", "content": text}


def _user(text: str) -> dict[str, Any]:
    return {"role": "user", "content": text}


def _assistant(text: str | None, **extra: Any) -> dict[str, Any]:
    return {"role": "assistant", "content": text, **extra}


def _call(call_id: str, city: str) -> dict[str, Any]:
    return {"id": call_id, "type": "function",
            "function": {"name": "get_weather", "arguments": f'{{"city": "{city}"}}'}}


def _tool(call_id: str, text: str) -> dict[str, Any]:
    return {"role": "tool", "tool_call_id": call_id, "name": "get_weather", "content": text}


_TOOL_ROUND = [
    _user("USR1 weather in Oslo?"),
    _assistant(None, tool_calls=[_call("call00001", "Oslo")]),
    _tool("call00001", '{"note": "TOOL1", "temp_c": 4}'),
    _assistant("It is 4 degrees in Oslo."),
]

CONVERSATIONS: dict[str, Conversation] = {
    "single": Conversation([_user("USR1 say hello."), _assistant("Hello there.")]),
    "multi_turn": Conversation([
        _user("USR1 name a colour."), _assistant("Blue."),
        _user("USR2 another."), _assistant("Green."),
        _user("USR3 last one."), _assistant("Red, finally."),
    ]),
    "system_multi_turn": Conversation([
        _system("SYS1 be brief."), _user("USR1 two plus two?"), _assistant("Four."),
        _user("USR2 times three?"), _assistant("Twelve."),
    ], needs=frozenset({"system"})),
    "whitespace_unicode": Conversation([
        _user("USR1\n\n  indented\ttab \n"),
        _assistant("na\u00efve caf\u00e9 \u65e5\u672c\u8a9e \U0001f680\n\n\n```py\n    x = 1\n```\n\n- end"),
        _user("USR2 \u0645\u0631\u062d\u0628\u0627"), _assistant("0 1 22 333"),
    ]),
    "tool_call": Conversation(_TOOL_ROUND, needs=frozenset({"tools"}), tools=[WEATHER_TOOL]),
    "tool_call_then_user": Conversation([
        _system("SYS1 use tools."), *_TOOL_ROUND,
        _user("USR2 is that cold?"), _assistant("Yes, wear a coat."),
    ], needs=frozenset({"system", "tools"}), tools=[WEATHER_TOOL]),
    "parallel_tool_calls": Conversation([
        _user("USR1 compare Oslo and Rome."),
        _assistant(None, tool_calls=[_call("call00001", "Oslo"), _call("call00002", "Rome")]),
        _tool("call00001", '{"note": "TOOL1", "temp_c": 4}'),
        _tool("call00002", '{"note": "TOOL2", "temp_c": 17}'),
        _assistant("Rome is 13 degrees warmer."),
    ], needs=frozenset({"tools", "parallel_tools"}), tools=[WEATHER_TOOL]),
    "reasoning": Conversation([
        _user("USR1 is 91 prime?"),
        _assistant("No, it is 7 times 13.", reasoning="Try 7: 7 * 13 = 91."),
        _user("USR2 is 97 prime?"),
        _assistant("Yes.", reasoning="No divisor up to 9."),
    ], needs=frozenset({"reasoning"}), template_kwargs={"enable_thinking": True}),
    "reasoning_tool_call": Conversation([
        _user("USR1 weather in Oslo?"),
        _assistant(None, reasoning="I need the tool.", tool_calls=[_call("call00001", "Oslo")]),
        _tool("call00001", '{"note": "TOOL1", "temp_c": 4}'),
        _assistant("It is 4 degrees in Oslo."),
    ], needs=frozenset({"tools", "reasoning"}), tools=[WEATHER_TOOL],
        template_kwargs={"enable_thinking": True}),
}
