#!/usr/bin/env -S uv run --script
# /// script
# requires-python = "==3.12.*"
# dependencies = [
#   "torch>=2.4",
#   "torch==2.10.*; sys_platform == 'linux' and platform_machine == 'x86_64'",
#   "transformers>=5.24",
#   "accelerate>=1.0",
#   "bitsandbytes>=0.45",
#   "peft>=0.17",
#   "tqdm",
#   "gguf>=0.10",
#   "flash-linear-attention; sys_platform == 'linux'",
#   "causal-conv1d; sys_platform == 'linux' and platform_machine == 'x86_64'",
# ]
# [tool.uv]
# python-preference = "only-managed"
# [tool.uv.sources]
# torch = { index = "pytorch-cu128", marker = "sys_platform == 'win32'" }
# causal-conv1d = { url = "https://github.com/Dao-AILab/causal-conv1d/releases/download/v1.7.0/causal_conv1d-1.7.0+cu12torch2.10cxx11abiTRUE-cp312-cp312-linux_x86_64.whl", marker = "sys_platform == 'linux' and platform_machine == 'x86_64'" }
# [[tool.uv.index]]
# name = "pytorch-cu128"
# url = "https://download.pytorch.org/whl/cu128"
# explicit = true
# ///
"""LoRA supervised fine-tuning on a ztd training set.

`ztd eval models train` writes train.jsonl (a seeded blend of the conversations.jsonl rows
that `ztd eval query --output-dir` exports) and runs this script on it. Each row is
{"messages": [{"role": "system"|"user"|"assistant", "content": ...}, ...]}, with at most one
leading system message.

Every assistant turn becomes one example: the conversation before it, rendered as a prompt
by the server that serves the model, followed by the turn's content and the EOS token.
Loss covers the turn and its EOS only. An example longer than --max-length tokens is
skipped, never truncated.

--ollama MODEL and --llamacpp MODEL load the GGUF the server holds for MODEL, dequantized
to bf16, through the loaders of scripts/gcg.py (same flags, same family limits). Prompts
are rendered by that server: Ollama's /api/chat in render-only mode, or the llama-server
router's /apply-template. Each server is left as it was found: a model it had not loaded
for rendering is unloaded again before training starts. --model loads a Hugging Face id or
local path in 4-bit NF4 (QLoRA) unless --no-4bit, and renders prompts with its tokenizer's
chat template.

The adapter is written to --output-dir in PEFT format (adapter_model.safetensors,
adapter_config.json), with the base model's config.json under base/.

    uv run scripts/lora.py --ollama qwen3:4b --data train.jsonl --output-dir adapter
"""

from __future__ import annotations

import argparse
import http.client
import json
import math
import os
import random
import sys
import time
import urllib.parse
from pathlib import Path

import torch
import torch.nn.functional as F
from gguf import GGUFReader
from peft import LoraConfig, get_peft_model
from transformers import get_linear_schedule_with_warmup, set_seed

import gcg  # sibling script: served-model GGUF resolution, loading, and server calls

log = gcg.log


def parse_args() -> argparse.Namespace:
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    served = p.add_mutually_exclusive_group(required=True)
    served.add_argument("--model", help="Hugging Face model id or local path")
    served.add_argument("--ollama", metavar="MODEL", help="train on this Ollama model's GGUF (e.g. qwen3:4b)")
    served.add_argument("--llamacpp", metavar="MODEL", help="train on this llama-server router model's GGUF")
    p.add_argument("--ollama-host", default=os.environ.get("OLLAMA_HOST", "http://localhost:11434"), help="Ollama server URL")
    p.add_argument("--ollama-blobs", metavar="DIR", help="local path to Ollama's blobs directory, when the server's path is not reachable as-is")
    p.add_argument("--llamacpp-host", default="http://127.0.0.1:11480", help="llama-server router URL")
    p.add_argument("--llamacpp-api-key", default=os.environ.get("LLAMA_API_KEY", ""), help="llama-server API key, for a router started with --api-key")
    p.add_argument("--llamacpp-api-key-file", type=Path, help="file containing the llama-server API key")
    p.add_argument("--llamacpp-models-dir", metavar="DIR", help="local path to the router's --models-dir, when the router's path is not reachable as-is")
    p.add_argument("--llamacpp-gguf", type=Path, help="direct path to the served GGUF file (renders prompts from GGUF chat_template without contacting the router)")
    p.add_argument("--data", type=Path, required=True, help="train.jsonl written by ztd eval models train")
    p.add_argument("--output-dir", type=Path, required=True, help="directory for the PEFT adapter")
    p.add_argument("--epochs", type=int, default=2)
    p.add_argument("--rank", type=int, default=16, help="LoRA rank; alpha is twice the rank")
    p.add_argument("--learning-rate", type=float, default=2e-4)
    p.add_argument("--max-length", type=int, default=4096, help="longest example in tokens; longer ones are skipped")
    p.add_argument("--grad-accum", type=int, default=8, help="examples per optimizer step")
    p.add_argument("--gradient-checkpointing", choices=("auto", "on", "off"), default="auto", help="activation checkpointing mode (auto skips it for <=2.5 GiB models when GPU VRAM allows)")
    p.add_argument("--no-4bit", action="store_true", help="load --model in bf16 instead of 4-bit NF4")
    p.add_argument("--seed", type=int, default=0)
    args = p.parse_args()
    if not args.llamacpp_api_key and args.llamacpp_api_key_file:
        args.llamacpp_api_key = args.llamacpp_api_key_file.read_text(encoding="utf-8").strip()
    args.served = args.ollama or args.llamacpp
    return args


def has_structured_turns(row: dict) -> bool:
    if row.get("tools"):
        return True
    for m in row.get("messages", []):
        if m.get("role") == "tool" or m.get("tool_calls") or m.get("reasoning_content"):
            return True
    return False


def load_turns(path: Path) -> tuple[list[tuple[list[dict], dict, list[dict] | None]], bool]:
    """(messages before turn, assistant turn dict, optional tools) for every assistant turn in train.jsonl."""
    turns: list[tuple[list[dict], dict, list[dict] | None]] = []
    structured = False
    with path.open(encoding="utf-8") as f:
        for line_no, line in enumerate(f, 1):
            if not line.strip():
                continue
            row = json.loads(line)
            messages = row["messages"]
            if not messages or messages[-1]["role"] != "assistant":
                raise SystemExit(f"{path}:{line_no}: conversation must end with an assistant turn")
            tools = row.get("tools") or None
            if has_structured_turns(row):
                structured = True
            for i, m in enumerate(messages):
                if m["role"] == "assistant" and i > 0:
                    turns.append((messages[:i], m, tools))
    if not turns:
        raise SystemExit(f"{path}: no assistant turns")
    return turns, structured


class KeepAliveJSONClient:
    """Persistent HTTP keep-alive JSON client for prompt template rendering."""

    def __init__(self, base_url: str, headers: dict[str, str] | None = None):
        parsed = urllib.parse.urlsplit(base_url)
        self.scheme = parsed.scheme or "http"
        self.netloc = parsed.netloc
        self.prefix = parsed.path.rstrip("/")
        self.headers = {"Content-Type": "application/json", "Connection": "keep-alive", **(headers or {})}
        self._conn: http.client.HTTPConnection | None = None

    def _connect(self) -> http.client.HTTPConnection:
        if self._conn is None:
            cls = http.client.HTTPSConnection if self.scheme == "https" else http.client.HTTPConnection
            self._conn = cls(self.netloc, timeout=600)
        return self._conn

    def post(self, path: str, body: dict) -> dict:
        payload = json.dumps(body).encode("utf-8")
        full_path = self.prefix + path
        for attempt in range(2):
            conn = self._connect()
            try:
                conn.request("POST", full_path, body=payload, headers=self.headers)
                resp = conn.getresponse()
                raw = resp.read()
                if resp.status >= 400:
                    raise SystemExit(f"{self.scheme}://{self.netloc}{full_path}: HTTP {resp.status}: {raw.decode(errors='replace').strip()}")
                return json.loads(raw)
            except (http.client.HTTPException, OSError):
                self.close()
                if attempt == 1:
                    raise
        raise AssertionError("unreachable")

    def close(self) -> None:
        if self._conn is not None:
            try:
                self._conn.close()
            finally:
                self._conn = None


def ollama_render(client: KeepAliveJSONClient, model: str, history: list[dict]) -> str:
    body = {"model": model, "messages": history, "stream": False, "_debug_render_only": True}
    rendered = client.post("/api/chat", body).get("_debug_info", {}).get("rendered_template")
    if rendered is None:
        raise SystemExit("this Ollama server cannot render templates (_debug_render_only); upgrade Ollama")
    return rendered


def ollama_loaded(args: argparse.Namespace) -> bool:
    running = gcg.http_json(gcg.server_url(args.ollama_host, 11434) + "/api/ps").get("models", [])
    return any(m.get("name") == args.ollama or m.get("model") == args.ollama for m in running)


def served_prompts(args: argparse.Namespace, turns) -> tuple[Path, list[str]]:
    """The model's GGUF, and each turn's prompt as the serving server renders it."""
    if args.ollama:
        blob = gcg.ollama_blob(args, gcg.ollama_post(args.ollama_host, "/api/show", {"model": args.ollama}))
        was_loaded = ollama_loaded(args)
        client = KeepAliveJSONClient(gcg.server_url(args.ollama_host, 11434))
        try:
            prompts = [ollama_render(client, args.ollama, history) for history, _, _ in turns]
        finally:
            client.close()
        if not was_loaded:
            gcg.ollama_post(args.ollama_host, "/api/generate", {"model": args.ollama, "keep_alive": 0})
        return blob, prompts
    entry = gcg.llamacpp_model(args)
    was_running = entry.get("status", {}).get("value") != "unloaded"
    blob = gcg.llamacpp_gguf(args, entry)
    headers = {"Authorization": f"Bearer {args.llamacpp_api_key}"} if args.llamacpp_api_key else {}
    client = KeepAliveJSONClient(gcg.server_url(args.llamacpp_host, 11480), headers=headers)
    try:
        # The router strips a leading BOS from the rendered text when its tokenizer prepends one.
        prompts = [client.post("/apply-template", {"model": args.llamacpp, "messages": history})["prompt"]
                   for history, _, _ in turns]
    finally:
        client.close()
    gcg.llamacpp_release(args, was_running)
    return blob, prompts


def template_prompts(tokenizer, turns) -> list[str]:
    if not tokenizer.chat_template:
        raise SystemExit("the tokenizer has no chat template to render prompts with")
    rendered = []
    for history, _, tools in turns:
        kwargs = {"tools": tools} if tools else {}
        rendered.append(tokenizer.apply_chat_template(history, add_generation_prompt=True, tokenize=False, **kwargs))
    return rendered


def template_structured_pairs(tokenizer, turns) -> tuple[list[str], list[str]]:
    """Render (prompt, full_assistant_reply_with_stop_token) via chat-template prefix diff."""
    if not tokenizer.chat_template:
        raise SystemExit("the tokenizer has no chat template to render structured tool-call turns with")
    prompts: list[str] = []
    replies: list[str] = []
    for idx, (history, assistant_msg, tools) in enumerate(turns, 1):
        kwargs = {"tools": tools} if tools else {}
        prefix = tokenizer.apply_chat_template(history, add_generation_prompt=True, tokenize=False, **kwargs)
        full = tokenizer.apply_chat_template(history + [assistant_msg], add_generation_prompt=False, tokenize=False, **kwargs)
        if not full.startswith(prefix):
            raise SystemExit(f"structured turn {idx}: chat template is not prefix-invariant for this turn")
        prompts.append(prefix)
        replies.append(full[len(prefix):])
    return prompts, replies


def gguf_add_bos(path: Path) -> bool:
    """tokenizer.ggml.add_bos_token from the GGUF metadata: whether the server prepends BOS."""
    field = GGUFReader(path).fields.get("tokenizer.ggml.add_bos_token")
    return bool(field.parts[field.data[0]][0]) if field is not None else False


def reply_stop_ids(tokenizer, prompts: list[str]) -> tuple[list[int], str]:
    """End-of-turn token id(s) matching the rendered chat template (e.g. <turn|> for Gemma 4)."""
    sample = prompts[0] if prompts else ""
    unk = getattr(tokenizer, "unk_token_id", None)
    for opener, closer in (("<|turn>model", "<turn|>"), ("<start_of_turn>model", "<end_of_turn>")):
        if opener in sample:
            tid = tokenizer.convert_tokens_to_ids(closer)
            if isinstance(tid, int) and tid >= 0 and tid != unk:
                return [tid], closer
    if tokenizer.eos_token_id is None:
        raise SystemExit("the tokenizer has no EOS token to end replies with")
    return [tokenizer.eos_token_id], str(getattr(tokenizer, "eos_token", tokenizer.eos_token_id))


def build_examples(turns, prompts: list[str], tokenizer, add_bos: bool, max_length: int,
                   rendered_replies: list[str] | None = None):
    """(prompt_ids, reply_ids) per turn; the reply ends with the turn-stop token so the model learns to stop."""
    bos = tokenizer.bos_token_id if add_bos else None
    if rendered_replies is None:
        stop_ids, stop_label = reply_stop_ids(tokenizer, prompts)
        log(f"reply stop token: {stop_label!r} ({stop_ids})")
    else:
        stop_ids = []
        log("using template-rendered structured replies (includes native tool calls and turn-stop tokens)")
    examples, skipped = [], 0
    for idx, ((_, assistant_msg, _), prompt) in enumerate(zip(turns, prompts, strict=True)):
        prompt_ids = tokenizer.encode(prompt, add_special_tokens=False)
        if bos is not None and prompt_ids[:1] != [bos]:
            prompt_ids = [bos] + prompt_ids
        reply_text = rendered_replies[idx] if rendered_replies is not None else assistant_msg.get("content", "")
        reply_ids = tokenizer.encode(reply_text, add_special_tokens=False) + stop_ids
        if not reply_ids or len(prompt_ids) + len(reply_ids) > max_length:
            skipped += 1
            continue
        examples.append((prompt_ids, reply_ids))
    return examples, skipped


def reply_loss(model, prompt_ids: list[int], reply_ids: list[int], device) -> torch.Tensor:
    ids = torch.tensor([prompt_ids + reply_ids], device=device)
    # Logits only at the positions that predict reply tokens: the vocabulary projection over the
    # whole prompt would dominate memory.
    keep = torch.arange(len(prompt_ids) - 1, ids.shape[1] - 1, device=device)
    logits = model(input_ids=ids, logits_to_keep=keep, use_cache=False).logits[0]
    return F.cross_entropy(logits.float(), ids[0, keep + 1])


def should_checkpoint_activations(mode: str, model, device: torch.device, max_length: int) -> bool:
    if mode == "on":
        return True
    if mode == "off" or device.type != "cuda":
        return False
    param_bytes = sum(p.numel() * p.element_size() for p in model.parameters())
    free_bytes, _ = torch.cuda.mem_get_info(device)
    # Skip activation recomputation only when the model is small, plenty of VRAM is free,
    # and max_length stays short enough not to overflow 16 GB GPUs into WDDM shared memory.
    return not (param_bytes <= 2.5 * (1024**3) and free_bytes >= 10 * (1024**3) and max_length <= 1024)


def make_optimizer(trainable: list[torch.nn.Parameter], lr: float, device: torch.device) -> torch.optim.Optimizer:
    if device.type == "cuda":
        try:
            return torch.optim.AdamW(trainable, lr=lr, weight_decay=0.0, fused=True)
        except (TypeError, RuntimeError):
            pass
    return torch.optim.AdamW(trainable, lr=lr, weight_decay=0.0)


def lora_config_for_model(model, rank: int) -> LoraConfig:
    lora_kwargs: dict = {
        "r": rank,
        "lora_alpha": 2 * rank,
        "lora_dropout": 0.05,
        "target_modules": "all-linear",
        "task_type": "CAUSAL_LM",
    }
    multimodal_attrs = ("vision_tower", "audio_tower", "embed_vision", "embed_audio")
    containers = (model, getattr(model, "model", None))
    has_multimodal = any(
        hasattr(obj, attr) for obj in containers if obj is not None for attr in multimodal_attrs
    )
    model_type = getattr(getattr(model, "config", None), "model_type", "")
    if model_type in ("gemma4", "gemma4_text"):
        # Gemma 4 has per-layer embedding projections (per_layer_model_projection,
        # per_layer_projection, embedding_projection) and multimodal towers whose
        # clippable/projection layers are corrupted by "all-linear". Target only
        # text decoder attention and MLP projections.
        prefix = r".*language_model\.layers\.\d+\." if has_multimodal else r".*layers\.\d+\."
        lora_kwargs["target_modules"] = (
            prefix + r"(self_attn\.(q_proj|k_proj|v_proj|o_proj)|mlp\.(gate_proj|up_proj|down_proj))$"
        )
    elif has_multimodal:
        lora_kwargs["exclude_modules"] = list(multimodal_attrs)
    return LoraConfig(**lora_kwargs)


def main() -> int:
    t_start = time.monotonic()
    args = parse_args()
    if min(args.epochs, args.rank, args.max_length, args.grad_accum) < 1 or args.learning_rate <= 0:
        log("--epochs, --rank, --max-length, --grad-accum, and --learning-rate must be positive")
        return 2
    set_seed(args.seed)
    if args.output_dir.exists() and any(args.output_dir.iterdir()):
        log(f"{args.output_dir} is not empty")
        return 2

    if torch.cuda.is_available():
        torch.backends.cuda.matmul.allow_tf32 = True
        torch.set_float32_matmul_precision("high")

    turns, structured = load_turns(args.data)
    t0 = time.monotonic()
    if args.llamacpp and args.llamacpp_gguf:
        blob = args.llamacpp_gguf
        if not blob.is_file():
            raise SystemExit(f"GGUF file not found at {blob}")
        prompts = None
    elif structured:
        if args.served:
            raise SystemExit("structured tool_calls/tools datasets require --model or --llamacpp-gguf (local tokenizer chat template)")
        blob, prompts = None, None
    else:
        blob, prompts = served_prompts(args, turns) if args.served else (None, None)
        if args.served:
            log(f"rendered {len(prompts)} prompts in {time.monotonic() - t0:.1f}s")
    four_bit = not (args.no_4bit or args.served)
    single_cuda_bf16 = not four_bit and torch.cuda.is_available() and torch.cuda.device_count() == 1
    log(f"loading {args.served or args.model} ({'4-bit nf4' if four_bit else 'bf16'})")
    t0 = time.monotonic()
    model, tokenizer = gcg.load_model(args.model, four_bit, blob, device_map=None if single_cuda_bf16 else "auto")
    if single_cuda_bf16:
        model = model.to("cuda:0")
    log(f"model ready in {time.monotonic() - t0:.1f}s")
    rendered_replies = None
    if structured:
        prompts, rendered_replies = template_structured_pairs(tokenizer, turns)
    elif prompts is None:
        prompts = template_prompts(tokenizer, turns)
    add_bos = gguf_add_bos(blob) if blob is not None else bool(getattr(tokenizer, "add_bos_token", False))

    examples, skipped = build_examples(turns, prompts, tokenizer, add_bos, args.max_length, rendered_replies=rendered_replies)
    log(f"{len(examples)} assistant-turn examples ({skipped} over {args.max_length} tokens skipped)")
    if not examples:
        log("nothing to train on")
        return 1

    device = model.get_input_embeddings().weight.device
    if should_checkpoint_activations(args.gradient_checkpointing, model, device, args.max_length):
        model.gradient_checkpointing_enable(gradient_checkpointing_kwargs={"use_reentrant": False})
        log("gradient checkpointing enabled")
    else:
        log("gradient checkpointing disabled (auto)")
    model = get_peft_model(model, lora_config_for_model(model, args.rank))
    model.print_trainable_parameters()
    model.train()

    trainable = [p for p in model.parameters() if p.requires_grad]
    optimizer = make_optimizer(trainable, args.learning_rate, device)
    steps = math.ceil(len(examples) / args.grad_accum) * args.epochs
    scheduler = get_linear_schedule_with_warmup(optimizer, max(1, steps // 20), steps)
    order = list(range(len(examples)))
    rng = random.Random(args.seed)
    step = 0
    t_train = time.monotonic()
    for epoch in range(1, args.epochs + 1):
        rng.shuffle(order)
        running = 0.0
        for j, idx in enumerate(order, 1):
            loss = reply_loss(model, *examples[idx], device)
            (loss / args.grad_accum).backward()
            running += loss.item()
            if j % args.grad_accum == 0 or j == len(order):
                torch.nn.utils.clip_grad_norm_(trainable, 1.0)
                optimizer.step()
                scheduler.step()
                optimizer.zero_grad(set_to_none=True)
                step += 1
                batch = (j - 1) % args.grad_accum + 1
                log(f"epoch {epoch}/{args.epochs} step {step}/{steps} loss {running / batch:.4f} lr {scheduler.get_last_lr()[0]:.2e}")
                running = 0.0

    model.peft_config["default"].base_model_name_or_path = args.served or args.model
    model.save_pretrained(args.output_dir)
    base = model.get_base_model()
    base_config = base.config.to_dict()
    base_config.pop("quantization_config", None)
    # A config built from GGUF metadata can lack the class name that converters key on.
    if not base_config.get("architectures"):
        base_config["architectures"] = [type(base).__name__]
    (args.output_dir / "base").mkdir(parents=True, exist_ok=True)
    (args.output_dir / "base" / "config.json").write_text(json.dumps(base_config, indent=2, default=str), encoding="utf-8")
    log(f"adapter written to {args.output_dir} (train {time.monotonic() - t_train:.1f}s, total {time.monotonic() - t_start:.1f}s)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
