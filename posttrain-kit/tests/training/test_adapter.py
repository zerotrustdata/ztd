# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""LoRA lands on every language-model layer and nowhere else. Uses each model's config, not its weights."""

from __future__ import annotations

from dataclasses import replace
import re

import pytest
import torch
from peft import get_peft_model
from transformers import AutoConfig

from src.adapter import (
    AUTO_CLASSES,
    load_adapter_weights,
    load_specs,
    lora_config,
    offload_multimodal_towers,
    resolve_lora_targets,
)
from src.config import ConfigError, LoraSettings

SPECS = {name: spec for name, spec in load_specs().items() if spec.weights}
OUTSIDE = re.compile(r"vision|audio|projector|embed|lm_head")
MLP_PROJS = {"mlp.down_proj", "mlp.up_proj", "mlp.gate_proj"}


@pytest.mark.parametrize("name", SPECS)
def test_lora_targets(name: str) -> None:
    spec = SPECS[name]
    config = AutoConfig.from_pretrained(spec.repo, **spec.pretrained_kwargs)
    layers = config.get_text_config().num_hidden_layers
    with torch.device("meta"):
        model = get_peft_model(
            AUTO_CLASSES[spec.auto_class].from_config(config, trust_remote_code=spec.trust_remote_code),
            lora_config(spec, LoraSettings()),
        )
    targeted = {re.sub(r"\.lora_[AB]\.default\.weight$", "", n) for n, p in model.named_parameters() if p.requires_grad}
    assert targeted and not [n for n in targeted if OUTSIDE.search(n)]
    per_layer = {i: {n.split(f".{i}.", 1)[1] for n in targeted if f"layers.{i}." in n} for i in range(layers)}
    assert sum(map(len, per_layer.values())) == len(targeted)
    assert all(MLP_PROJS <= found for found in per_layer.values())
    assert len({len(found) for found in per_layer.values()}) <= 2  # Qwen3.5 mixes two kinds of layer


@pytest.mark.parametrize("name", SPECS)
def test_lora_targets_mlp_only(name: str) -> None:
    """Law 2: `lora.targets: mlp` lands solely on text decoder MLP projections, never self_attn or towers."""
    spec = SPECS[name]
    config = AutoConfig.from_pretrained(spec.repo, **spec.pretrained_kwargs)
    layers = config.get_text_config().num_hidden_layers
    with torch.device("meta"):
        model = get_peft_model(
            AUTO_CLASSES[spec.auto_class].from_config(config, trust_remote_code=spec.trust_remote_code),
            lora_config(spec, LoraSettings(targets="mlp")),
        )
    targeted = {re.sub(r"\.lora_[AB]\.default\.weight$", "", n) for n, p in model.named_parameters() if p.requires_grad}
    assert targeted and not [n for n in targeted if OUTSIDE.search(n)]
    assert not [n for n in targeted if "self_attn" in n or "linear_attn" in n]
    per_layer = {i: {n.split(f".{i}.", 1)[1] for n in targeted if f"layers.{i}." in n} for i in range(layers)}
    assert sum(map(len, per_layer.values())) == len(targeted)
    assert all(found == MLP_PROJS for found in per_layer.values())


def test_mlp_targets_fail_closed_on_multimodal_spec_without_mlp_regex() -> None:
    gemma = replace(SPECS["gemma-4-e4b"], lora_targets_mlp=None)
    with pytest.raises(ConfigError, match="requires lora_targets_mlp"):
        resolve_lora_targets(gemma, LoraSettings(targets="mlp"))


def test_offload_multimodal_towers_moves_only_multimodal_submodules() -> None:
    moved_calls: list[tuple[str, str]] = []

    class FakeModule:
        def __init__(self, label: str) -> None:
            self.label = label

        def to(self, device: str) -> FakeModule:
            moved_calls.append((self.label, device))
            return self

    class FakeModel:
        def __init__(self) -> None:
            self.vision_tower = FakeModule("vision_tower")
            self.model = type("Inner", (), {
                "audio_tower": FakeModule("audio_tower"),
                "embed_vision": FakeModule("embed_vision"),
                "language_model": FakeModule("language_model"),
            })()

    moved = offload_multimodal_towers(FakeModel())  # type: ignore[arg-type]
    assert moved == ["audio_tower", "embed_vision", "vision_tower"]
    assert all(device == "cpu" for _, device in moved_calls)
    assert "language_model" not in {label for label, _ in moved_calls}


def test_offload_multimodal_towers_preserves_first_parameter_tower() -> None:
    """When vision_tower holds the first parameter (Gemma 4), skip it so model.device stays on CUDA."""

    class TinyVLM(torch.nn.Module):
        def __init__(self) -> None:
            super().__init__()
            self.vision_tower = torch.nn.Linear(2, 2)
            self.audio_tower = torch.nn.Linear(2, 2)
            self.embed_vision = torch.nn.Linear(2, 2)
            self.language_model = torch.nn.Linear(2, 2)

    model = TinyVLM()
    moved = offload_multimodal_towers(model)
    assert moved == ["audio_tower", "embed_vision"]
    assert "vision_tower" not in moved


def test_load_adapter_weights_rejects_mismatched_target_modules(tmp_path, tiny_spec) -> None:
    from transformers import AutoModelForCausalLM

    base_all = AutoModelForCausalLM.from_pretrained(tiny_spec.repo, dtype=torch.float32)
    peft_all = get_peft_model(base_all, lora_config(tiny_spec, LoraSettings(r=4, alpha=8, targets="all")))
    saved = tmp_path / "all-adapter"
    peft_all.save_pretrained(saved)

    base_mlp = AutoModelForCausalLM.from_pretrained(tiny_spec.repo, dtype=torch.float32)
    peft_mlp = get_peft_model(base_mlp, lora_config(tiny_spec, LoraSettings(r=4, alpha=8, targets="mlp")))
    with pytest.raises(ConfigError, match="targets"):
        load_adapter_weights(peft_mlp, saved)


@pytest.mark.parametrize(
    ("field_name", "bad_value"),
    [
        ("trust_remote_code", '"false"'),
        ("trust_remote_code", "1"),
        ("require_reasoning_field", '"true"'),
        ("require_reasoning_field", "0"),
    ],
)
def test_load_specs_rejects_non_bool_security_flags(tmp_path, field_name: str, bad_value: str) -> None:
    models_yaml = tmp_path / "models.yaml"
    models_yaml.write_text(
        "models:\n"
        "  test-model:\n"
        "    repo: org/test-model\n"
        "    revision: '0123456789abcdef0123456789abcdef01234567'\n"
        "    end_of_turn: ['</s>']\n"
        f"    {field_name}: {bad_value}\n",
        encoding="utf-8",
    )
    with pytest.raises(ConfigError, match=f"{field_name} must be a boolean"):
        load_specs(models_yaml)
