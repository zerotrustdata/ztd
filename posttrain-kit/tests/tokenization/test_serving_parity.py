# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Training prompts equal what vLLM feeds the engine, checked through vLLM's real chat endpoint.

`vllm launch render` runs the server's request path without a GPU and returns the token IDs the
engine would receive. If vLLM is not installed these tests fail; they do not skip.
"""

from __future__ import annotations

from collections.abc import Iterator

import pytest

from src.adapter import ModelSpec
from src.serve import request as http
from src.serve import vllm_server
from tests.tokenization.conversations import CONVERSATIONS

pytestmark = pytest.mark.serving


@pytest.fixture(scope="module")
def server(spec: ModelSpec, tmp_path_factory: pytest.TempPathFactory) -> Iterator[str]:
    with vllm_server(spec, tmp_path_factory.mktemp("vllm") / "render.txt", render_only=True) as url:
        yield url


def test_every_prompt_matches_the_server(spec, tokenizer, renderer, server: str) -> None:
    problems = []
    for name, c in CONVERSATIONS.items():
        if not c.needs <= spec.supports:
            continue
        for i, message in enumerate(c.messages):
            if message["role"] != "assistant":
                continue
            payload = {"model": spec.name, "messages": c.messages[:i],
                       "chat_template_kwargs": {**spec.template_kwargs, **c.template_kwargs}}
            if c.tools:
                payload["tools"] = c.tools
            served = http(f"{server}/v1/chat/completions/render", payload)["token_ids"]
            ours = renderer.prompt(c.messages[:i], c.tools, c.template_kwargs)
            if served != ours:
                problems.append(f"{name}, message {i}:\n  server:   {tokenizer.decode(served)!r}\n"
                                f"  training: {tokenizer.decode(ours)!r}")
    assert not problems, "\n".join(problems)
