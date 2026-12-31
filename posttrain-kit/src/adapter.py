# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""The model adapter: everything that differs between base models, read from configs/models.yaml."""

from __future__ import annotations

import re
from dataclasses import dataclass, field, replace
from pathlib import Path
from typing import Any

import torch
from peft import LoraConfig, get_peft_model, set_peft_model_state_dict
from peft.utils.save_and_load import load_peft_weights
from transformers import (
    AutoModelForCausalLM,
    AutoModelForImageTextToText,
    AutoTokenizer,
    BitsAndBytesConfig,
    PreTrainedTokenizerBase,
)

from src.config import ROOT, ConfigError, LoraSettings, RunConfig, build, load_yaml

MODELS_FILE = ROOT / "configs" / "models.yaml"
FEATURES = frozenset({"system", "tools", "parallel_tools", "reasoning"})
AUTO_CLASSES = {"causal-lm": AutoModelForCausalLM, "image-text-to-text": AutoModelForImageTextToText}


@dataclass(frozen=True)
class ReasoningMarks:
    open: str
    close: str


@dataclass(frozen=True)
class ModelSpec:
    name: str
    repo: str
    revision: str
    end_of_turn: tuple[str, ...]
    supports: frozenset[str]
    template_kwargs: dict[str, Any] = field(default_factory=dict)
    thinking_switch: str | None = None
    reasoning: ReasoningMarks | None = None
    auto_class: str = "causal-lm"
    lora_targets: str = "all-linear"
    lora_targets_mlp: str | None = None
    serve_args: tuple[str, ...] = ()
    weights: bool = True
    trust_remote_code: bool = False
    require_reasoning_field: bool = False
    local_path: Path | None = None  # runtime-only override for local merged HF bases; never set in models.yaml

    @property
    def source(self) -> str:
        """Local directory path when overridden, otherwise the pinned Hugging Face repo."""
        return str(self.local_path) if self.local_path is not None else self.repo

    @property
    def effective_revision(self) -> str | None:
        """Commit SHA for Hub repos; None for local directories."""
        return None if self.local_path is not None else self.revision

    @property
    def pretrained_kwargs(self) -> dict[str, Any]:
        """Keyword arguments pinning either the Hub revision or local-only directory loading."""
        kwargs: dict[str, Any] = {"local_files_only": True} if self.local_path is not None else {"revision": self.revision}
        if self.trust_remote_code:
            kwargs["trust_remote_code"] = True
        return kwargs

    def thinking_kwargs(self, enabled: bool | None) -> dict[str, Any]:
        """Template kwargs for a row's enable_thinking. Models without the switch ignore it."""
        return {} if enabled is None or self.thinking_switch is None else {self.thinking_switch: enabled}


def load_specs(path: Path = MODELS_FILE) -> dict[str, ModelSpec]:
    specs = {}
    for name, entry in load_yaml(path)["models"].items():
        entry = dict(entry)
        where = f"{path.name}: {name}"
        if "local_path" in entry:
            raise ConfigError(f"{where}: local_path is a run-config override, not a models.yaml field")
        if not re.fullmatch(r"[0-9a-f]{40}", str(entry.get("revision", ""))):
            raise ConfigError(f"{where}: revision must be a full 40-character commit SHA")
        if not entry.get("end_of_turn"):
            raise ConfigError(f"{where}: end_of_turn is empty")
        unknown = set(entry.get("supports", ())) - FEATURES
        if unknown:
            raise ConfigError(f"{where}: unknown feature in supports: {sorted(unknown)}")
        if entry.get("auto_class", "causal-lm") not in AUTO_CLASSES:
            raise ConfigError(f"{where}: auto_class must be one of {', '.join(AUTO_CLASSES)}")
        for bool_field in ("trust_remote_code", "require_reasoning_field"):
            if bool_field in entry and not isinstance(entry[bool_field], bool):
                raise ConfigError(f"{where}: {bool_field} must be a boolean, got {entry[bool_field]!r}")
        if entry.get("reasoning"):
            entry["reasoning"] = build(ReasoningMarks, entry["reasoning"], f"{where}: reasoning")
        elif "reasoning" in entry.get("supports", ()):
            raise ConfigError(f"{where}: supports reasoning, so it needs the reasoning markers")
        entry["end_of_turn"] = tuple(entry["end_of_turn"])
        entry["supports"] = frozenset(entry.get("supports", ()))
        entry["serve_args"] = tuple(entry.get("serve_args", ()))
        specs[name] = build(ModelSpec, {**entry, "name": name}, where)
    return specs


def load_spec(name: str, path: Path = MODELS_FILE) -> ModelSpec:
    specs = load_specs(path)
    if name not in specs:
        raise ConfigError(f"{path.name}: no model {name!r}; known: {', '.join(specs)}")
    return specs[name]


def resolve_spec(name: str, model_path: str | None = None, path: Path = MODELS_FILE) -> ModelSpec:
    """Load `name`'s spec, optionally binding weights and tokenizer to a verified local HF directory."""
    spec = load_spec(name) if path == MODELS_FILE else load_spec(name, path)
    if model_path is None:
        return spec
    raw = Path(model_path)
    resolved = (raw if raw.is_absolute() else (ROOT / raw)).resolve()
    if not resolved.is_dir() or not (resolved / "config.json").is_file():
        raise ConfigError(f"model_path {resolved} is not a local Hugging Face model directory (missing config.json)")
    return replace(spec, local_path=resolved)


def load_tokenizer(spec: ModelSpec) -> PreTrainedTokenizerBase:
    """The model's own tokenizer at the pinned revision, loaded the way `--tokenizer-mode hf` does.

    Without mistral_format=False, Mistral repos switch to mistral-common whenever that package is
    installed, and the IDs would depend on the environment.
    """
    tokenizer = AutoTokenizer.from_pretrained(spec.source, **spec.pretrained_kwargs, mistral_format=False)
    if not tokenizer.chat_template:
        raise ConfigError(f"{spec.name}: {spec.repo} ships no chat template")
    if tokenizer.pad_token_id is None:
        # Padding is excluded by the attention mask and by -100 labels, so sharing EOS is harmless.
        tokenizer.pad_token = tokenizer.eos_token
    return tokenizer


DEFAULT_MLP_TARGETS = r".*\.layers\.\d+\.mlp\.(gate|up|down)_proj$"
MULTIMODAL_TOWER_ATTRS = ("vision_tower", "audio_tower", "embed_vision", "embed_audio", "vision_embedder")


def resolve_lora_targets(spec: ModelSpec, lora: LoraSettings) -> str:
    """Resolve `lora.targets` (None/'all', 'mlp', or a regex) to PEFT's target_modules."""
    targets = lora.targets
    if targets is None or targets == "all":
        return spec.lora_targets
    if targets == "mlp":
        if spec.lora_targets_mlp:
            return spec.lora_targets_mlp
        if spec.auto_class == "causal-lm" and spec.lora_targets == "all-linear":
            return DEFAULT_MLP_TARGETS
        raise ConfigError(f"{spec.name}: lora.targets 'mlp' requires lora_targets_mlp in configs/models.yaml")
    try:
        re.compile(targets)
    except re.error as err:
        raise ConfigError(f"{spec.name}: lora.targets is not a valid regex: {err}") from err
    return targets


def offload_multimodal_towers(model: torch.nn.Module) -> list[str]:
    """Move unused multimodal encoders to CPU: text-only training never runs them.

    Skips whichever submodule owns `model`'s first parameter so `PreTrainedModel.device`
    (which reads `next(model.parameters()).device`) never flips from CUDA to CPU and
    breaks `generate()` or TRL GRPO rollouts on VLMs like Gemma 4.
    """
    first_param = next(model.parameters(), None) if hasattr(model, "parameters") else None
    moved: set[str] = set()
    for container in (model, getattr(model, "model", None)):
        if container is None:
            continue
        for attr in MULTIMODAL_TOWER_ATTRS:
            sub = getattr(container, attr, None)
            if sub is not None and hasattr(sub, "to"):
                if (first_param is not None and hasattr(sub, "parameters")
                        and any(p is first_param for p in sub.parameters())):
                    continue
                sub.to("cpu")
                moved.add(attr)
    return sorted(moved)


def lora_config(spec: ModelSpec, lora: LoraSettings) -> LoraConfig:
    return LoraConfig(r=lora.r, lora_alpha=lora.alpha, lora_dropout=lora.dropout, bias="none",
                      target_modules=resolve_lora_targets(spec, lora), task_type="CAUSAL_LM",
                      revision=spec.effective_revision)


def load_model(spec: ModelSpec, run: RunConfig) -> torch.nn.Module:
    """The base model, wrapped in a trainable LoRA adapter unless run.lora is null.

    Every stage gets its adapter from here, never from a trainer's peft_config, so all stages train
    the same modules. Call set_seed first: a new adapter starts from random weights.
    """
    if not spec.weights:
        raise ConfigError(f"{spec.name} is listed for its tokenizer only (weights: false)")
    model = _load_unsloth(spec, run) if run.backend == "unsloth" else _load_hf(spec, run)
    if run.init_adapter:
        load_adapter_weights(model, ROOT / run.init_adapter)
    return model


def _load_hf(spec: ModelSpec, run: RunConfig) -> torch.nn.Module:
    cuda = torch.cuda.is_available()
    if run.load_in_4bit and not cuda:
        raise ConfigError("load_in_4bit needs a CUDA GPU")
    # A frozen base can sit in bf16. Weights that are trained stay in fp32; autocast does the rest.
    dtype = torch.bfloat16 if cuda and run.lora else torch.float32
    options: dict[str, Any] = {**spec.pretrained_kwargs, "dtype": dtype}
    if cuda:
        options["device_map"] = {"": 0}
    if run.load_in_4bit:
        options["quantization_config"] = BitsAndBytesConfig(
            load_in_4bit=True, bnb_4bit_quant_type="nf4", bnb_4bit_use_double_quant=True,
            bnb_4bit_compute_dtype=torch.bfloat16)
    model = AUTO_CLASSES[spec.auto_class].from_pretrained(spec.source, **options)
    if cuda:
        moved = offload_multimodal_towers(model)
        if moved:
            torch.cuda.empty_cache()
    return get_peft_model(model, lora_config(spec, run.lora)) if run.lora else model


def _load_unsloth(spec: ModelSpec, run: RunConfig) -> torch.nn.Module:
    from unsloth import FastModel  # the gpu extra only

    # use_exact_model_name: otherwise Unsloth may swap in its own pre-quantized repo and lose the revision.
    unsloth_kwargs: dict[str, Any] = {
        "use_exact_model_name": True,
        "max_seq_length": run.data.max_length,
        "load_in_4bit": run.load_in_4bit,
        "full_finetuning": run.lora is None,
        "random_state": run.seed,
        **spec.pretrained_kwargs,
    }
    model, _ = FastModel.from_pretrained(spec.source, **unsloth_kwargs)
    if torch.cuda.is_available():
        moved = offload_multimodal_towers(model)
        if moved:
            torch.cuda.empty_cache()
    if run.lora is None:
        return model
    grad_ckpt: str | bool = "unsloth" if run.train.get("gradient_checkpointing", True) else False
    peft_model = FastModel.get_peft_model(
        model, r=run.lora.r, lora_alpha=run.lora.alpha, lora_dropout=run.lora.dropout, bias="none",
        target_modules=resolve_lora_targets(spec, run.lora), use_gradient_checkpointing=grad_ckpt,
        random_state=run.seed)
    peft_model.peft_config["default"].revision = spec.effective_revision
    return peft_model


def _norm_targets(value: Any) -> Any:
    return sorted(value) if isinstance(value, (set, list, tuple)) else value


def load_adapter_weights(model: torch.nn.Module, path: Path) -> None:
    """Put a saved adapter's weights into the model's own adapter. They must have the same shape."""
    if not (path / "adapter_config.json").is_file():
        raise ConfigError(f"no adapter in {path}")
    saved, current = LoraConfig.from_pretrained(path), model.peft_config["default"]
    for key in ("r", "lora_alpha"):
        if getattr(saved, key) != getattr(current, key):
            raise ConfigError(f"adapter {path} has {key}={getattr(saved, key)}, "
                              f"this run has {getattr(current, key)}")
    if _norm_targets(saved.target_modules) != _norm_targets(current.target_modules):
        raise ConfigError(f"adapter {path} targets {saved.target_modules!r}, "
                          f"this run targets {current.target_modules!r}")
    if saved.base_model_name_or_path != current.base_model_name_or_path:
        raise ConfigError(f"adapter {path} was trained on {saved.base_model_name_or_path}, "
                          f"this run uses {current.base_model_name_or_path}")
    if saved.revision != current.revision:
        raise ConfigError(f"adapter {path} was trained on revision {saved.revision}, "
                          f"this run uses {current.revision}")
    result = set_peft_model_state_dict(model, load_peft_weights(str(path), device="cpu"))
    missing = [key for key in result.missing_keys if ".default." in key]
    if missing or result.unexpected_keys:
        raise ConfigError(f"adapter {path} does not fit this model: {len(missing)} missing and "
                          f"{len(result.unexpected_keys)} unexpected weights")
