# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Every test here runs once per model in configs/models.yaml."""

from __future__ import annotations

import pytest
from transformers import PreTrainedTokenizerBase

from src.adapter import ModelSpec, load_specs, load_tokenizer
from src.render import Renderer

SPECS = load_specs()


@pytest.fixture(scope="session", params=list(SPECS))
def spec(request: pytest.FixtureRequest) -> ModelSpec:
    return SPECS[request.param]


@pytest.fixture(scope="session")
def tokenizer(spec: ModelSpec) -> PreTrainedTokenizerBase:
    return load_tokenizer(spec)


@pytest.fixture(scope="session")
def renderer(spec: ModelSpec, tokenizer: PreTrainedTokenizerBase) -> Renderer:
    return Renderer(spec, tokenizer)
