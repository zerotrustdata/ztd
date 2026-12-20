# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Evaluation inference engines: local Transformers (`hf`) and local vLLM (`vllm`)."""

from __future__ import annotations

import gc
import math
from collections.abc import Collection, Sequence
from contextlib import AbstractContextManager
from pathlib import Path
from typing import Any, Protocol

from src.adapter import AUTO_CLASSES, ModelSpec, offload_multimodal_towers
from src.common import configure_cuda
from src.config import ConfigError
from src.serve import ServerError, request, vllm_server

ALLOWED_VLLM_LORA_RANKS = (1, 8, 16, 32, 64, 128, 256, 320, 512)


class Engine(Protocol):
    def reply_logprobs(self, prompt_ids: Sequence[int], reply_ids: Sequence[int]) -> list[float]: ...
    def generate(self, prompt_ids: Sequence[int], max_tokens: int,
                 stop_ids: Collection[int]) -> tuple[list[int], bool]: ...


def round_lora_rank(rank: int) -> int:
    """Round an adapter rank up to the nearest value vLLM's `--max-lora-rank` accepts."""
    if isinstance(rank, bool) or not isinstance(rank, int) or rank < 1:
        raise ConfigError(f"invalid LoRA rank {rank!r}")
    for allowed in ALLOWED_VLLM_LORA_RANKS:
        if rank <= allowed:
            return allowed
    raise ConfigError(f"LoRA rank {rank} exceeds vLLM's maximum ({ALLOWED_VLLM_LORA_RANKS[-1]})")


def build_logprobs_payload(model_name: str, full_ids: Sequence[int]) -> dict[str, Any]:
    """Payload for vLLM `/v1/completions` that returns per-position prompt_logprobs."""
    return {
        "model": model_name,
        "prompt": list(full_ids),
        "max_tokens": 1,
        "temperature": 0.0,
        "prompt_logprobs": 0,
        "return_token_ids": True,
    }


def build_generate_payload(model_name: str, prompt_ids: Sequence[int], max_tokens: int,
                           stop_ids: Collection[int]) -> dict[str, Any]:
    """Payload for deterministic greedy generation on vLLM `/v1/completions`."""
    return {
        "model": model_name,
        "prompt": list(prompt_ids),
        "max_tokens": max_tokens,
        "temperature": 0.0,
        "top_p": 1.0,
        "stop_token_ids": sorted(stop_ids),
        "return_token_ids": True,
    }


def extract_vllm_reply_logprobs(choice: dict[str, Any], prompt_len: int,
                                reply_ids: Sequence[int]) -> list[float]:
    """Extract and verify exact reply token log-probabilities from a vLLM completion choice."""
    prompt_lps = choice.get("prompt_logprobs")
    expected_len = prompt_len + len(reply_ids)
    if not isinstance(prompt_lps, list) or len(prompt_lps) != expected_len:
        raise ServerError(f"vLLM returned {len(prompt_lps) if isinstance(prompt_lps, list) else type(prompt_lps)} "
                          f"prompt_logprobs entries, expected {expected_len}")
    out: list[float] = []
    for offset, token_id in enumerate(reply_ids):
        pos = prompt_len + offset
        entry = prompt_lps[pos]
        if not isinstance(entry, dict) or str(token_id) not in entry:
            raise ServerError(f"vLLM prompt_logprobs missing token {token_id} at position {pos}")
        raw_lp = entry[str(token_id)].get("logprob") if isinstance(entry[str(token_id)], dict) else None
        if not isinstance(raw_lp, (int, float)) or not math.isfinite(raw_lp):
            raise ServerError(f"vLLM prompt_logprobs returned non-finite logprob at position {pos}: {raw_lp!r}")
        out.append(float(raw_lp))
    return out


class HFEngine(AbstractContextManager["HFEngine"]):
    """Local Transformers engine (CPU or CUDA, optional 4-bit). Runs without vLLM."""

    def __init__(self, spec: ModelSpec, checkpoint: Path | None, *, load_in_4bit: bool = False,
                 cuda_mem_fraction: float | None = None) -> None:
        self._spec = spec
        self._checkpoint = checkpoint
        self._load_in_4bit = load_in_4bit
        self._cuda_mem_fraction = cuda_mem_fraction
        self._model: Any = None
        self._device: Any = None

    def __enter__(self) -> HFEngine:
        import torch
        from peft import PeftModel
        from transformers import BitsAndBytesConfig

        configure_cuda(self._cuda_mem_fraction)
        cuda = torch.cuda.is_available()
        if self._load_in_4bit and not cuda:
            raise ConfigError("eval engine load_in_4bit needs a CUDA GPU")
        is_adapter = self._checkpoint is not None and (self._checkpoint / "adapter_config.json").is_file()
        model_source = self._spec.source if (self._checkpoint is None or is_adapter) else str(self._checkpoint)
        dtype = torch.bfloat16 if cuda else torch.float32
        options: dict[str, Any] = {"dtype": dtype}
        if model_source == self._spec.source:
            options.update(self._spec.pretrained_kwargs)
        else:
            options["local_files_only"] = True
        if cuda:
            options["device_map"] = {"": 0}
        if self._load_in_4bit:
            options["quantization_config"] = BitsAndBytesConfig(
                load_in_4bit=True, bnb_4bit_quant_type="nf4", bnb_4bit_use_double_quant=True,
                bnb_4bit_compute_dtype=torch.bfloat16)
        base = AUTO_CLASSES[self._spec.auto_class].from_pretrained(model_source, **options)
        if cuda:
            moved = offload_multimodal_towers(base)
            if moved:
                torch.cuda.empty_cache()
        model = PeftModel.from_pretrained(base, self._checkpoint) if is_adapter else base
        self._model = model.eval()
        self._device = self._model.get_input_embeddings().weight.device
        return self

    def __exit__(self, *_: Any) -> None:
        import torch

        self._model = None
        gc.collect()
        if torch.cuda.is_available():
            torch.cuda.empty_cache()

    def reply_logprobs(self, prompt_ids: Sequence[int], reply_ids: Sequence[int]) -> list[float]:
        import torch

        if not reply_ids:
            return []
        ids = torch.tensor([[*prompt_ids, *reply_ids]], dtype=torch.long, device=self._device)
        with torch.no_grad():
            logits = self._model(input_ids=ids, use_cache=False).logits[0, len(prompt_ids) - 1:-1]
            log_probs = logits.float().log_softmax(-1)
            targets = torch.tensor(list(reply_ids), dtype=torch.long, device=self._device)
            chosen = log_probs[torch.arange(len(reply_ids), device=self._device), targets]
        return [float(value) for value in chosen.cpu().tolist()]

    def generate(self, prompt_ids: Sequence[int], max_tokens: int,
                 stop_ids: Collection[int]) -> tuple[list[int], bool]:
        import torch

        stops = set(stop_ids)
        input_ids = torch.tensor([list(prompt_ids)], dtype=torch.long, device=self._device)
        attention_mask = torch.ones_like(input_ids)
        with torch.no_grad():
            output = self._model.generate(
                input_ids=input_ids,
                attention_mask=attention_mask,
                max_new_tokens=max_tokens,
                do_sample=False,
                eos_token_id=sorted(stops),
                pad_token_id=sorted(stops)[0],
            )
        generated = [int(t) for t in output[0, len(prompt_ids):].cpu().tolist()]
        hit_stop = any(t in stops for t in generated)
        cut_off = len(generated) >= max_tokens and not hit_stop
        return generated, cut_off


class VLLMEngine(AbstractContextManager["VLLMEngine"]):
    """Local vLLM engine over `/v1/completions`, supporting base, LoRA, or merged checkpoints."""

    def __init__(self, spec: ModelSpec, checkpoint: Path | None, log_path: Path, *,
                 extra_args: Sequence[str] = ()) -> None:
        self._spec = spec
        self._checkpoint = checkpoint
        self._log_path = log_path
        self._extra_args = tuple(extra_args)
        self._ctx: AbstractContextManager[str] | None = None
        self._base_url = ""
        self._served_model = spec.name

    def __enter__(self) -> VLLMEngine:
        from peft import LoraConfig

        extra = ["--generation-config", "vllm", *self._extra_args]
        model_override: str | None = None
        if self._checkpoint is not None:
            if (self._checkpoint / "adapter_config.json").is_file():
                cfg = LoraConfig.from_pretrained(self._checkpoint)
                extra += ["--enable-lora", "--max-lora-rank", str(round_lora_rank(int(cfg.r))),
                          "--lora-modules", f"candidate={self._checkpoint}"]
                self._served_model = "candidate"
            else:
                model_override = str(self._checkpoint)
        self._ctx = vllm_server(self._spec, self._log_path, model=model_override, extra_args=extra)
        self._base_url = self._ctx.__enter__()
        return self

    def __exit__(self, *exc: Any) -> None:
        if self._ctx is not None:
            self._ctx.__exit__(*exc)
            self._ctx = None

    def reply_logprobs(self, prompt_ids: Sequence[int], reply_ids: Sequence[int]) -> list[float]:
        if not reply_ids:
            return []
        payload = build_logprobs_payload(self._served_model, [*prompt_ids, *reply_ids])
        body = request(f"{self._base_url}/v1/completions", payload)
        choices = body.get("choices") if isinstance(body, dict) else None
        if not isinstance(choices, list) or not choices:
            raise ServerError(f"vLLM returned no choices: {body!r}")
        return extract_vllm_reply_logprobs(choices[0], len(prompt_ids), reply_ids)

    def generate(self, prompt_ids: Sequence[int], max_tokens: int,
                 stop_ids: Collection[int]) -> tuple[list[int], bool]:
        payload = build_generate_payload(self._served_model, prompt_ids, max_tokens, stop_ids)
        body = request(f"{self._base_url}/v1/completions", payload)
        choices = body.get("choices") if isinstance(body, dict) else None
        if not isinstance(choices, list) or not choices:
            raise ServerError(f"vLLM returned no choices: {body!r}")
        choice = choices[0]
        token_ids = choice.get("token_ids")
        if not isinstance(token_ids, list):
            raise ServerError(f"vLLM did not return token_ids: {choice!r}")
        generated = [int(t) for t in token_ids]
        cut_off = choice.get("finish_reason") == "length" or (
            len(generated) >= max_tokens and not any(t in stop_ids for t in generated)
        )
        return generated, cut_off
