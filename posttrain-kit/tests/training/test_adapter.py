# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""LoRA lands on every language-model layer and nowhere else. Uses each model's config, not its weights."""

from __future__ import annotations

import re

import pytest
import torch
from peft import get_peft_model
from transformers import AutoConfig

from src.adapter import AUTO_CLASSES, load_specs, lora_config
from src.config import LoraSettings

SPECS = {name: spec for name, spec in load_specs().items() if spec.weights}
OUTSIDE = re.compile(r"vision|audio|projector|embed|lm_head")


@pytest.mark.parametrize("name", SPECS)
def test_lora_targets(name: str) -> None:
    spec = SPECS[name]
    config = AutoConfig.from_pretrained(spec.repo, revision=spec.revision)
    layers = config.get_text_config().num_hidden_layers
    with torch.device("meta"):
        model = get_peft_model(AUTO_CLASSES[spec.auto_class].from_config(config), lora_config(spec, LoraSettings()))
    targeted = {re.sub(r"\.lora_[AB]\.default\.weight$", "", n) for n, p in model.named_parameters() if p.requires_grad}
    assert targeted and not [n for n in targeted if OUTSIDE.search(n)]
    per_layer = {i: {n.split(f".{i}.", 1)[1] for n in targeted if f"layers.{i}." in n} for i in range(layers)}
    assert sum(map(len, per_layer.values())) == len(targeted)
    assert all({"mlp.down_proj", "mlp.up_proj", "mlp.gate_proj"} <= found for found in per_layer.values())
    assert len({len(found) for found in per_layer.values()}) <= 2  # Qwen3.5 mixes two kinds of layer
