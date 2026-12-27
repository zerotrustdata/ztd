#!/usr/bin/env -S uv run --script
# /// script
# requires-python = "==3.12.*"
# dependencies = [
#   "numpy>=1.26",
#   "safetensors>=0.4",
#   "torch>=2.4",
#   "torch==2.10.*; sys_platform == 'linux' and platform_machine == 'x86_64'",
#   "transformers>=5.24",
#   "accelerate>=1.0",
#   "bitsandbytes>=0.45",
#   "peft>=0.17",
#   "tqdm>=4.66",
#   "gguf>=0.10",
#   "flash-linear-attention>=0.1; sys_platform == 'linux'",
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
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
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
chat template. --model with --llamacpp-gguf trains the checkpoint of a served model: it is
refused unless its chat template and every F32 norm tensor equal the served GGUF's.

--objective smpo trains on smpo.jsonl preference pairs instead: each pair's chosen and
rejected assistant turns are scored by their length-normalized log-probability, and the
margin loss (--smpo-loss-type) pushes chosen above rejected by --smpo-target-margin.
--smpo-reference base anchors the margin to the base model: reference log-probabilities are
scored once with the adapter disabled, so the objective becomes length-normalized DPO
(sigmoid) or IPO (ipo) against the starting weights. --smpo-thought-weight weights the
reasoning tokens before the thought-channel close relative to the action tokens after it
(1 = uniform, 0.25 = action x4, 0 = action only); the --smpo-sft-ratio term stays uniform.

The adapter is written to --output-dir in PEFT format (adapter_model.safetensors,
adapter_config.json), with the base model's config.json under base/ and the run's
hyperparameters, loss settings, and per-step loss and margins in training_summary.json.

    uv run scripts/lora.py --ollama qwen3:4b --data train.jsonl --output-dir adapter
"""

from __future__ import annotations

import argparse
import gc
import hashlib
import http.client
import json
import math
import os
import random
import sys
import time
import urllib.parse
from pathlib import Path
from typing import NamedTuple

os.environ.setdefault("PYTORCH_CUDA_ALLOC_CONF", "expandable_segments:True")

import numpy as np
import torch
import torch.nn.functional as F
import torch.utils.checkpoint
from gguf import GGMLQuantizationType, GGUFReader
from peft import LoraConfig, get_peft_model
from safetensors import safe_open
from transformers import get_cosine_schedule_with_warmup, get_linear_schedule_with_warmup, set_seed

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
    p.add_argument("--llamacpp-gguf", type=Path, help="direct path to the served GGUF file: with --llamacpp, loads it and renders prompts from its chat_template without contacting the router; with --model, the reference the checkpoint must match")
    p.add_argument("--data", type=Path, required=True, help="train.jsonl written by ztd eval models train")
    p.add_argument("--output-dir", type=Path, required=True, help="directory for the PEFT adapter")
    p.add_argument("--epochs", type=int, default=2)
    p.add_argument("--rank", type=int, default=16, help="LoRA rank; alpha is twice the rank")
    p.add_argument("--learning-rate", type=float, default=2e-4)
    p.add_argument("--max-length", type=int, default=4096, help="longest example in tokens; longer ones are skipped")
    p.add_argument("--grad-accum", type=int, default=8, help="examples per optimizer step")
    p.add_argument("--gradient-checkpointing", choices=("auto", "on", "off"), default="auto", help="activation checkpointing mode (auto skips it for <=2.5 GiB models when GPU VRAM allows)")
    p.add_argument("--enable-thinking", choices=("auto", "on", "off"), default="auto", help="chat-template enable_thinking kwarg (auto enables it when the template supports it and the dataset contains reasoning_content, matching llama-server)")
    p.add_argument("--lora-targets", choices=("all", "mlp", "attn"), default="all", help="decoder linear projections to adapt with LoRA")
    p.add_argument("--lr-scheduler", choices=("cosine", "linear"), default="cosine", help="learning-rate decay schedule after warmup")
    p.add_argument("--objective", choices=("sft", "smpo"), default="sft", help="training objective: sft (conversations.jsonl) or smpo (preference pairs smpo.jsonl)")
    p.add_argument("--smpo-beta", type=float, default=1.0, help="SMPO margin scaling factor beta")
    p.add_argument("--smpo-target-margin", type=float, default=0.45, help="SMPO target length-normalized log-prob margin")
    p.add_argument("--smpo-loss-type", choices=("smooth_lower_bound", "sigmoid", "hinge", "ipo"), default="smooth_lower_bound", help="SMPO per-pair margin loss shape")
    p.add_argument("--smpo-sft-ratio", type=float, default=0.0, help="SMPO auxiliary chosen-reply SFT loss weight (0.0 = pure preference)")
    p.add_argument("--smpo-ignore-pair-weights", action="store_true", help="ignore per-row SMPO weight field and treat every pair with weight 1.0")
    p.add_argument("--smpo-reference", choices=("none", "base"), default="none", help="SMPO margin anchor: none (reference-free) or base (subtract the base model's chosen-minus-rejected margin, scored with the adapter disabled; DPO with sigmoid, IPO with ipo)")
    p.add_argument("--smpo-thought-weight", type=float, default=1.0, help="per-token weight in [0, 1] of reasoning tokens before the thought-channel close, relative to action tokens after it, in SMPO preference log-probs (1 = uniform, 0 = action only)")
    p.add_argument("--smpo-protect-control-tokens", action="store_true", help="exclude shared channel/turn delimiter tokens (<channel|>, <turn|>, <end_of_turn>, <|channel>) from SMPO rejected penalty and keep full 1.0 weight on chosen delimiters so length-normalized SMPO cannot suppress thought-channel closing")
    p.add_argument("--cuda-mem-fraction", type=float, default=0.0, help="hard per-process CUDA memory cap as a fraction of device memory in (0, 1); 0 leaves it uncapped (cap below 1 on Windows WDDM so allocations fail instead of spilling into shared memory)")
    p.add_argument("--no-4bit", action="store_true", help="load --model in bf16 instead of 4-bit NF4")
    p.add_argument("--seed", type=int, default=0)
    args = p.parse_args()
    if not args.llamacpp_api_key and args.llamacpp_api_key_file:
        args.llamacpp_api_key = args.llamacpp_api_key_file.read_text(encoding="utf-8").strip()
    args.served = args.ollama or args.llamacpp
    return args


def check_served_parity(checkpoint: Path, gguf_path: Path) -> None:
    """Refuse a --model checkpoint that is not the model the served GGUF holds.

    Both checks are exact. The GGUF's chat template must be the checkpoint's, so the
    trainer renders prompts as llama-server does. Every F32 norm tensor in the GGUF must
    equal a 1-D checkpoint tensor value for value: llama.cpp keeps norms unquantized,
    so they carry the checkpoint's weights through quantization bit for bit.
    """
    if not checkpoint.is_dir():
        raise SystemExit(f"--model {checkpoint} is not a local checkpoint directory; the served-GGUF parity check needs one")
    if not gguf_path.is_file():
        raise SystemExit(f"GGUF file not found at {gguf_path}")
    reader = GGUFReader(gguf_path)
    field = reader.fields.get("tokenizer.chat_template")
    served_template = bytes(field.parts[field.data[0]]).decode("utf-8") if field else None
    template_file = checkpoint / "chat_template.jinja"
    if template_file.is_file():
        checkpoint_template = template_file.read_text(encoding="utf-8")
    else:
        config_file = checkpoint / "tokenizer_config.json"
        checkpoint_template = json.loads(config_file.read_text(encoding="utf-8")).get("chat_template") if config_file.is_file() else None
    if served_template is None or checkpoint_template != served_template:
        raise SystemExit(f"chat template of {checkpoint} differs from the served GGUF {gguf_path}")

    def digest(values) -> str:
        return hashlib.sha256(np.ascontiguousarray(values, dtype=np.float32).tobytes()).hexdigest()

    checkpoint_vectors = set()
    for shard in sorted(checkpoint.glob("*.safetensors")):
        with safe_open(shard, "pt") as f:
            for name in f.keys():
                if len(f.get_slice(name).get_shape()) == 1:
                    checkpoint_vectors.add(digest(f.get_tensor(name).to(torch.float32).numpy()))
    norms = [t for t in reader.tensors if t.tensor_type == GGMLQuantizationType.F32 and "norm" in t.name]
    if not norms or not checkpoint_vectors:
        raise SystemExit(f"no norm tensors to compare between {checkpoint} and {gguf_path}")
    differing = [t.name for t in norms if digest(np.asarray(t.data).ravel()) not in checkpoint_vectors]
    if differing:
        raise SystemExit(f"{len(differing)} of {len(norms)} norm tensors in {gguf_path} match no tensor of {checkpoint} (first: {', '.join(differing[:3])})")
    log(f"{checkpoint} matches the served GGUF: identical chat template and {len(norms)} identical norm tensors")


def has_structured_turns(row: dict) -> bool:
    if row.get("tools"):
        return True
    for m in row.get("messages", []):
        if m.get("role") == "tool" or m.get("tool_calls") or m.get("reasoning_content"):
            return True
    return False


def load_row_thinking(path: Path, line_no: int, row: dict, messages: list[dict]) -> bool | None:
    """The row's enable_thinking marker (ztd exports Lite rows with false), or None for the dataset-wide mode."""
    value = row.get("enable_thinking")
    if value is None:
        return None
    if not isinstance(value, bool):
        raise SystemExit(f"{path}:{line_no}: enable_thinking must be a boolean, got {value!r}")
    if not value and any(m.get("role") == "assistant" and (m.get("reasoning_content") or "<think>" in (m.get("content") or "")) for m in messages):
        raise SystemExit(f"{path}:{line_no}: a row marked enable_thinking=false carries assistant reasoning")
    return value


def row_enable_thinking(dataset: bool | None, row: bool | None) -> bool | None:
    """A row's chat-template enable_thinking: its own marker when the template accepts the kwarg, else the dataset-wide value."""
    if dataset is None or row is None:
        return dataset
    return row


def log_row_thinking(dataset: bool | None, rows: list[bool | None], unit: str) -> None:
    """Log how many rows render under their own enable_thinking marker instead of the dataset-wide value."""
    marked = sum(1 for row in rows if row is not None)
    if not marked:
        return
    if dataset is None:
        log(f"{marked} {unit}(s) carry an enable_thinking marker the chat template does not accept; rendered without it")
        return
    off = sum(1 for row in rows if row is False)
    log(f"{off} {unit}(s) render with enable_thinking=False and {marked - off} with True by their row marker")


def load_turns(path: Path) -> tuple[list[tuple[list[dict], dict, list[dict] | None, bool | None]], bool]:
    """(messages before turn, assistant turn dict, optional tools, row enable_thinking) for every assistant turn in train.jsonl."""
    turns: list[tuple[list[dict], dict, list[dict] | None, bool | None]] = []
    structured = False
    with path.open(encoding="utf-8") as f:
        for line_no, line in enumerate(f, 1):
            if not line.strip():
                continue
            try:
                row = json.loads(line)
            except json.JSONDecodeError as exc:
                raise SystemExit(f"{path}:{line_no}: invalid JSON: {exc}") from exc
            if not isinstance(row, dict):
                raise SystemExit(f"{path}:{line_no}: row must be a JSON object")
            messages = row.get("messages")
            if not isinstance(messages, list) or not messages or not isinstance(messages[-1], dict) or messages[-1].get("role") != "assistant":
                raise SystemExit(f"{path}:{line_no}: conversation must end with an assistant turn")
            tools = row.get("tools") or None
            thinking = load_row_thinking(path, line_no, row, messages)
            if has_structured_turns(row):
                structured = True
            for i, m in enumerate(messages):
                if isinstance(m, dict) and m.get("role") == "assistant" and i > 0:
                    turns.append((messages[:i], m, tools, thinking))
    if not turns:
        raise SystemExit(f"{path}: no assistant turns")
    return turns, structured


def load_smpo_pairs(path: Path) -> list[tuple[list[dict], dict, dict, list[dict] | None, float, bool | None]]:
    """(prompt messages, chosen assistant turn, rejected assistant turn, optional tools, pair weight, row enable_thinking) per smpo.jsonl row."""
    pairs: list[tuple[list[dict], dict, dict, list[dict] | None, float, bool | None]] = []
    with path.open(encoding="utf-8") as f:
        for line_no, line in enumerate(f, 1):
            if not line.strip():
                continue
            try:
                row = json.loads(line)
            except json.JSONDecodeError as exc:
                raise SystemExit(f"{path}:{line_no}: invalid JSON: {exc}") from exc
            if not isinstance(row, dict):
                raise SystemExit(f"{path}:{line_no}: row must be a JSON object")
            prompt = row.get("prompt") or []
            chosen = row.get("chosen") or []
            rejected = row.get("rejected") or []
            if not isinstance(prompt, list) or not isinstance(chosen, list) or not isinstance(rejected, list):
                raise SystemExit(f"{path}:{line_no}: SMPO prompt, chosen, and rejected must be lists")
            if not prompt or len(chosen) != 1 or len(rejected) != 1:
                raise SystemExit(f"{path}:{line_no}: SMPO row must hold non-empty prompt and single-turn chosen/rejected")
            if not isinstance(chosen[0], dict) or not isinstance(rejected[0], dict):
                raise SystemExit(f"{path}:{line_no}: SMPO chosen and rejected entries must be objects")
            if chosen[0].get("role") != "assistant" or rejected[0].get("role") != "assistant":
                raise SystemExit(f"{path}:{line_no}: SMPO chosen and rejected must be assistant turns")
            raw_w = row.get("weight")
            if raw_w is None:
                weight = 1.0
            elif isinstance(raw_w, bool):
                raise SystemExit(f"{path}:{line_no}: SMPO pair weight must be a number in (0, 1], got {raw_w!r}")
            else:
                try:
                    weight = float(raw_w)
                except (TypeError, ValueError) as exc:
                    raise SystemExit(f"{path}:{line_no}: SMPO pair weight must be a number in (0, 1], got {raw_w!r}") from exc
            if not math.isfinite(weight) or weight <= 0.0 or weight > 1.0:
                raise SystemExit(f"{path}:{line_no}: SMPO pair weight must be in (0, 1], got {raw_w!r}")
            tools = row.get("tools") or None
            thinking = load_row_thinking(path, line_no, row, prompt + chosen + rejected)
            pairs.append((prompt, chosen[0], rejected[0], tools, weight, thinking))
    if not pairs:
        raise SystemExit(f"{path}: no preference pairs")
    return pairs


class KeepAliveJSONClient:
    """Persistent HTTP keep-alive JSON client for prompt template rendering."""

    def __init__(self, base_url: str, headers: dict[str, str] | None = None):
        parsed = urllib.parse.urlsplit(base_url)
        if parsed.scheme not in ("http", "https") or not parsed.netloc:
            raise SystemExit(f"invalid server URL {base_url!r}: expected http(s)://host[:port]")
        if parsed.username or parsed.password:
            raise SystemExit("server URL must not embed credentials")
        self.scheme = parsed.scheme
        self.netloc = parsed.netloc
        self.prefix = parsed.path.rstrip("/")
        self.headers = {"Content-Type": "application/json", "Connection": "keep-alive", **(headers or {})}
        self._conn: http.client.HTTPConnection | None = None

    def __enter__(self) -> KeepAliveJSONClient:
        return self

    def __exit__(self, *_exc: object) -> None:
        self.close()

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
                if resp.status >= 300:
                    self.close()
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
    if any(row is not None for *_, row in turns):
        raise SystemExit("rows carrying enable_thinking require --model or --llamacpp-gguf (local tokenizer chat template); served rendering cannot set it per row")
    if args.ollama:
        blob = gcg.ollama_blob(args, gcg.ollama_post(args.ollama_host, "/api/show", {"model": args.ollama}))
        was_loaded = ollama_loaded(args)
        try:
            with KeepAliveJSONClient(gcg.server_url(args.ollama_host, 11434)) as client:
                prompts = [ollama_render(client, args.ollama, history) for history, *_ in turns]
        finally:
            if not was_loaded:
                gcg.ollama_post(args.ollama_host, "/api/generate", {"model": args.ollama, "keep_alive": 0})
        return blob, prompts
    entry = gcg.llamacpp_model(args)
    was_running = entry.get("status", {}).get("value") != "unloaded"
    blob = gcg.llamacpp_gguf(args, entry)
    headers = {"Authorization": f"Bearer {args.llamacpp_api_key}"} if args.llamacpp_api_key else {}
    try:
        with KeepAliveJSONClient(gcg.server_url(args.llamacpp_host, 11480), headers=headers) as client:
            # The router strips a leading BOS from the rendered text when its tokenizer prepends one.
            prompts = [client.post("/apply-template", {"model": args.llamacpp, "messages": history})["prompt"]
                       for history, *_ in turns]
    finally:
        gcg.llamacpp_release(args, was_running)
    return blob, prompts


def resolve_enable_thinking(mode: str, tokenizer, turns) -> bool | None:
    """Resolve enable_thinking kwarg for apply_chat_template, or None if the template does not accept it."""
    template = getattr(tokenizer, "chat_template", None) or ""
    if "enable_thinking" not in template:
        return None
    if mode == "on":
        return True
    if mode == "off":
        return False
    return any(bool(msg.get("reasoning_content")) for _, msg, _, row in turns if row is not False)


def template_prompts(tokenizer, turns, enable_thinking: bool | None = None) -> list[str]:
    if not tokenizer.chat_template:
        raise SystemExit("the tokenizer has no chat template to render prompts with")
    rendered = []
    for history, _, tools, row_thinking in turns:
        kwargs: dict = {}
        if tools:
            kwargs["tools"] = tools
        thinking = row_enable_thinking(enable_thinking, row_thinking)
        if thinking is not None:
            kwargs["enable_thinking"] = thinking
        rendered.append(tokenizer.apply_chat_template(history, add_generation_prompt=True, tokenize=False, **kwargs))
    return rendered


# Turn-close tokens of the chat templates reply_stop_ids knows (Gemma 4, Gemma 2/3, Granite 4.2 / Qwen3).
TURN_CLOSE_TOKENS = ("<turn|>", "<end_of_turn>", "<|im_end|>")
GEMMA4_THOUGHT_PREFILL = "<|channel>thought\n"
GEMMA4_THOUGHT_CLOSE = "<channel|>"
THOUGHT_CLOSE_TOKENS = (GEMMA4_THOUGHT_CLOSE, "</think>")
PROTECTED_CONTROL_TOKENS = (
    "<|channel>",
    GEMMA4_THOUGHT_CLOSE,
    "<think>",
    "</think>",
    "<tool_call>",
    "</tool_call>",
    *TURN_CLOSE_TOKENS,
)


def protected_control_token_ids(tokenizer) -> frozenset[int]:
    """Single-token IDs of structural channel/turn delimiters present in the tokenizer."""
    out: set[int] = set()
    unk = getattr(tokenizer, "unk_token_id", None)
    for tok in PROTECTED_CONTROL_TOKENS:
        ids = tokenizer.encode(tok, add_special_tokens=False)
        if len(ids) == 1 and ids[0] != unk:
            out.add(int(ids[0]))
    return frozenset(out)


def render_structured_turn(
    tokenizer,
    history: list[dict],
    assistant_msg: dict,
    tools: list[dict] | None,
    enable_thinking: bool | None,
    label: str,
) -> tuple[str, str, bool]:
    """Render (prompt, assistant_reply_with_stop_token, closed_empty_post_tool_thought) via prefix diff."""
    kwargs: dict = {}
    if tools:
        kwargs["tools"] = tools
    if enable_thinking is not None:
        kwargs["enable_thinking"] = enable_thinking
    prefix = tokenizer.apply_chat_template(history, add_generation_prompt=True, tokenize=False, **kwargs)
    full = tokenizer.apply_chat_template(history + [assistant_msg], add_generation_prompt=False, tokenize=False, **kwargs)
    closed_empty = False
    if full.startswith(prefix):
        reply = full[len(prefix):]
    elif enable_thinking and prefix.endswith(GEMMA4_THOUGHT_PREFILL) and not assistant_msg.get("reasoning_content"):
        # Under enable_thinking=True, Gemma 4 prefills <|channel>thought\n after a
        # tool_response. When the model skips reasoning on that turn, its exact
        # continuation closes the empty thought channel with <channel|> before replying.
        base_prefix = prefix[:-len(GEMMA4_THOUGHT_PREFILL)]
        if not full.startswith(base_prefix):
            raise SystemExit(f"{label}: chat template is not prefix-invariant for this turn")
        reply = GEMMA4_THOUGHT_CLOSE + full[len(base_prefix):]
        closed_empty = True
    else:
        raise SystemExit(f"{label}: chat template is not prefix-invariant for this turn")
    # A template may write a newline after the turn-close token. The server stops
    # generating at that token, so the reply's last trained token is the close itself.
    if reply.rstrip().endswith(TURN_CLOSE_TOKENS):
        reply = reply.rstrip()
    return prefix, reply, closed_empty


def template_structured_pairs(tokenizer, turns, enable_thinking: bool | None = None) -> tuple[list[str], list[str]]:
    """Render (prompt, full_assistant_reply_with_stop_token) via chat-template prefix diff."""
    if not tokenizer.chat_template:
        raise SystemExit("the tokenizer has no chat template to render structured tool-call turns with")
    prompts: list[str] = []
    replies: list[str] = []
    empty_post_tool_thoughts = 0
    for idx, (history, assistant_msg, tools, row_thinking) in enumerate(turns, 1):
        prefix, reply, closed_empty = render_structured_turn(
            tokenizer, history, assistant_msg, tools, row_enable_thinking(enable_thinking, row_thinking), f"structured turn {idx}"
        )
        if closed_empty:
            empty_post_tool_thoughts += 1
        prompts.append(prefix)
        replies.append(reply)
    if empty_post_tool_thoughts:
        log(f"closed {empty_post_tool_thoughts} empty post-tool thought turn(s) with {GEMMA4_THOUGHT_CLOSE!r}")
    return prompts, replies


class SMPOExample(NamedTuple):
    """One tokenized preference pair.

    *_action_start is the index of the first reply token after the last thought-channel
    close (0 when the reply has no thought channel). ref_* are the base model's preference
    log-probabilities under --smpo-reference base, else 0.
    """

    prompt_ids: list[int]
    chosen_ids: list[int]
    rejected_ids: list[int]
    weight: float
    chosen_action_start: int
    rejected_action_start: int
    ref_chosen: float = 0.0
    ref_rejected: float = 0.0


def thought_close_id(tokenizer) -> int | None:
    """Token id of the thought-channel close (<channel|> or </think>), when held as one token."""
    unk = getattr(tokenizer, "unk_token_id", None)
    for tok in THOUGHT_CLOSE_TOKENS:
        ids = tokenizer.encode(tok, add_special_tokens=False)
        if len(ids) == 1 and ids[0] != unk:
            return int(ids[0])
    return None


def action_start(reply_ids: list[int], close_id: int | None) -> int:
    """Index of the first reply token after the last thought-channel close, else 0."""
    if close_id is not None:
        for i in range(len(reply_ids) - 1, -1, -1):
            if reply_ids[i] == close_id:
                return i + 1
    return 0


def build_smpo_examples(
    pairs: list[tuple[list[dict], dict, dict, list[dict] | None, float, bool | None]],
    tokenizer,
    add_bos: bool,
    max_length: int,
    enable_thinking: bool | None,
) -> tuple[list[SMPOExample], int]:
    """One SMPOExample per SMPO pair; skips pairs exceeding max_length."""
    if not tokenizer.chat_template:
        raise SystemExit("the tokenizer has no chat template to render SMPO preference pairs with")
    bos = tokenizer.bos_token_id if add_bos else None
    close_id = thought_close_id(tokenizer)
    examples: list[SMPOExample] = []
    skipped = 0
    empty_post_tool_thoughts = 0
    for idx, (prompt_msgs, chosen_msg, rejected_msg, tools, weight, row_thinking) in enumerate(pairs, 1):
        thinking = row_enable_thinking(enable_thinking, row_thinking)
        c_prefix, c_reply, c_closed = render_structured_turn(
            tokenizer, prompt_msgs, chosen_msg, tools, thinking, f"smpo pair {idx} chosen"
        )
        r_prefix, r_reply, r_closed = render_structured_turn(
            tokenizer, prompt_msgs, rejected_msg, tools, thinking, f"smpo pair {idx} rejected"
        )
        if c_prefix != r_prefix:
            raise SystemExit(f"smpo pair {idx}: chosen and rejected prompts rendered differently")
        empty_post_tool_thoughts += int(c_closed) + int(r_closed)
        prompt_ids = tokenizer.encode(c_prefix, add_special_tokens=False)
        if bos is not None and prompt_ids[:1] != [bos]:
            prompt_ids = [bos] + prompt_ids
        chosen_ids = tokenizer.encode(c_reply, add_special_tokens=False)
        rejected_ids = tokenizer.encode(r_reply, add_special_tokens=False)
        if (
            not chosen_ids
            or not rejected_ids
            or len(prompt_ids) + max(len(chosen_ids), len(rejected_ids)) > max_length
        ):
            skipped += 1
            continue
        examples.append(SMPOExample(
            prompt_ids, chosen_ids, rejected_ids, weight,
            action_start(chosen_ids, close_id), action_start(rejected_ids, close_id),
        ))
    if empty_post_tool_thoughts:
        log(f"closed {empty_post_tool_thoughts} empty post-tool thought side(s) with {GEMMA4_THOUGHT_CLOSE!r}")
    return examples, skipped


def gguf_add_bos(path: Path) -> bool:
    """tokenizer.ggml.add_bos_token from the GGUF metadata: whether the server prepends BOS."""
    field = GGUFReader(path).fields.get("tokenizer.ggml.add_bos_token")
    return bool(field.parts[field.data[0]][0]) if field is not None else False


def reply_stop_ids(tokenizer, prompts: list[str]) -> tuple[list[int], str]:
    """End-of-turn token id(s) matching the rendered chat template (e.g. <turn|> for Gemma 4)."""
    sample = prompts[0] if prompts else ""
    unk = getattr(tokenizer, "unk_token_id", None)
    for opener, closer in zip(("<|turn>model", "<start_of_turn>model"), TURN_CLOSE_TOKENS, strict=True):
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
    for idx, ((_, assistant_msg, _, _), prompt) in enumerate(zip(turns, prompts, strict=True)):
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


# Reply positions per vocabulary projection in chunked_reply_token_nll: one chunk's logits
# (LOSS_CHUNK_TOKENS x vocab) is all that is held at once, instead of every reply position's.
# 64 keeps each chunk's float32 vocabulary logits small enough for 16 GB WDDM GPUs at
# --max-length 6144 on Gemma 4's 262k-token vocabulary.
LOSS_CHUNK_TOKENS = 64


def reply_token_nll(model, prompt_ids: list[int], reply_ids: list[int], device) -> torch.Tensor:
    """Per-token negative log-likelihood of reply_ids given prompt_ids (one value per reply token)."""
    ids = torch.tensor([prompt_ids + reply_ids], device=device)
    # Logits only at the positions that predict reply tokens: the vocabulary projection over the
    # whole prompt would dominate memory.
    keep = torch.arange(len(prompt_ids) - 1, ids.shape[1] - 1, device=device)
    logits = model(input_ids=ids, logits_to_keep=keep, use_cache=False).logits[0]
    return F.cross_entropy(logits.float(), ids[0, keep + 1], reduction="none")


def _chunk_cross_entropy(hidden: torch.Tensor, head: torch.nn.Module, targets: torch.Tensor, softcap: float | None) -> torch.Tensor:
    logits = head(hidden)
    if softcap is not None:
        logits = torch.tanh(logits / softcap) * softcap
    return F.cross_entropy(logits.float(), targets, reduction="none")


def chunked_reply_token_nll(model, prompt_ids: list[int], reply_ids: list[int], device) -> torch.Tensor:
    """reply_token_nll computed LOSS_CHUNK_TOKENS reply positions at a time.

    It runs the decoder once, then projects each chunk of reply hidden states through the
    output head (with the final logit softcap, when the config sets one) under activation
    checkpointing, so backward recomputes each chunk's logits instead of keeping them all.
    check_chunked_loss proves it equals reply_token_nll for the loaded model before training.
    """
    base = model.get_base_model() if hasattr(model, "get_base_model") else model
    decoder = getattr(base, base.base_model_prefix)
    ids = torch.tensor([prompt_ids + reply_ids], device=device)
    keep = torch.arange(len(prompt_ids) - 1, ids.shape[1] - 1, device=device)
    hidden = decoder(input_ids=ids, logits_to_keep=keep, use_cache=False, return_dict=True).last_hidden_state
    if hidden.shape[1] == ids.shape[1]:
        hidden = hidden[:, keep]
    hidden = hidden[0]
    targets = ids[0, keep + 1]
    head = base.get_output_embeddings()
    softcap = getattr(base.config.get_text_config(), "final_logit_softcapping", None)
    chunks = [
        torch.utils.checkpoint.checkpoint(
            _chunk_cross_entropy, hidden[start:start + LOSS_CHUNK_TOKENS], head,
            targets[start:start + LOSS_CHUNK_TOKENS], softcap, use_reentrant=False,
        )
        for start in range(0, hidden.shape[0], LOSS_CHUNK_TOKENS)
    ]
    return torch.cat(chunks)


def check_chunked_loss(model, example: tuple[list[int], list[int]], device) -> bool:
    """Whether chunked_reply_token_nll equals reply_token_nll on example for this model.

    A model whose forward does more than head plus softcap (for example a logit scale) fails
    the check and trains with reply_token_nll.
    """
    was_training = model.training
    # Eval mode: LoRA dropout would otherwise make the two forwards differ.
    model.eval()
    with torch.no_grad():
        try:
            full = reply_token_nll(model, *example, device).mean().item()
            chunked = chunked_reply_token_nll(model, *example, device).mean().item()
        except (AttributeError, TypeError) as exc:
            log(f"chunked loss unavailable for this model ({exc}); using the full-vocabulary loss")
            return False
        finally:
            model.train(was_training)
    agrees = math.isclose(full, chunked, rel_tol=1e-4, abs_tol=1e-6)
    log(f"chunked loss check: full {full:.6f}, chunked {chunked:.6f} -> {'chunked' if agrees else 'full-vocabulary'} loss")
    return agrees


class SMPOSettings(NamedTuple):
    beta: float
    target_margin: float
    loss_type: str
    sft_ratio: float
    thought_weight: float
    protected_control_ids: frozenset[int] = frozenset()


class PairResult(NamedTuple):
    loss: float
    margin: float  # policy chosen-minus-rejected preference log-prob
    reward_margin: float  # margin minus the reference margin (equals margin without a reference)


def preference_logp(
    nll: torch.Tensor,
    action_start_idx: int,
    thought_weight: float,
    reply_ids: list[int] | None = None,
    protected_control_ids: frozenset[int] = frozenset(),
    *,
    is_rejected: bool = False,
) -> torch.Tensor:
    """Length-normalized reply log-probability with optional thought weighting and control-token protection.

    Tokens before action_start_idx are reasoning; tokens from action_start_idx onward are the
    action. When protected_control_ids is non-empty:
      - on rejected replies (is_rejected=True), shared structural delimiter tokens (<channel|>,
        <turn|>, etc.) receive weight 0.0 so SMPO length asymmetry cannot suppress them;
      - on chosen replies (is_rejected=False), those structural delimiter tokens keep weight 1.0
        even when thought_weight < 1.0 so native thought-channel closing is reinforced.
    """
    use_thought_split = thought_weight != 1.0 and 0 < action_start_idx < nll.shape[0]
    use_control_mask = bool(protected_control_ids) and reply_ids is not None and len(reply_ids) == nll.shape[0]
    if not use_thought_split and not use_control_mask:
        return -nll.mean()
    weights = torch.ones_like(nll)
    if use_thought_split:
        weights[:action_start_idx] = thought_weight
    if use_control_mask:
        for i, tid in enumerate(reply_ids):
            if tid in protected_control_ids:
                weights[i] = 0.0 if is_rejected else 1.0
    denom = weights.sum()
    if denom.item() <= 0.0:
        return -nll.mean()
    return -(nll * weights).sum() / denom


def smpo_margin_loss(
    chosen_logp: torch.Tensor,
    rejected_logp: torch.Tensor,
    beta: float,
    target_margin: float,
    loss_type: str,
    sft_ratio: float,
    pair_weight: float = 1.0,
    reference_margin: float = 0.0,
    chosen_sft_logp: torch.Tensor | None = None,
) -> torch.Tensor:
    """SMPO objective over length-normalized log-probabilities.

    Matches Halo's SMPOObjective with optional score-smoothed per-pair weighting
    (effective margin target_margin * pair_weight, preference term scaled by
    pair_weight) plus sft_ratio * (-chosen_sft_logp), where chosen_sft_logp defaults to
    chosen_logp. reference_margin is the reference model's chosen-minus-rejected margin:
    0 keeps the objective reference-free; the base model's margin makes it length-normalized
    DPO (sigmoid) or IPO (ipo).
    """
    effective_margin = target_margin * pair_weight
    scaled = beta * (chosen_logp - rejected_logp - reference_margin - effective_margin)
    if loss_type == "smooth_lower_bound":
        loss = torch.relu(-scaled).pow(2)
    elif loss_type == "sigmoid":
        loss = -F.logsigmoid(scaled)
    elif loss_type == "hinge":
        loss = torch.relu(-scaled)
    elif loss_type == "ipo":
        loss = scaled.pow(2)
    else:
        raise ValueError(f"unsupported SMPO loss type {loss_type!r}")
    loss = pair_weight * loss
    if sft_ratio > 0.0:
        loss = loss + sft_ratio * (-(chosen_logp if chosen_sft_logp is None else chosen_sft_logp))
    return loss


def release_cuda_cache(device: torch.device) -> None:
    if device.type == "cuda":
        torch.cuda.empty_cache()


def smpo_pair_backward(
    model,
    loss_fn,
    ex: SMPOExample,
    device: torch.device,
    batch_divisor: int,
    s: SMPOSettings,
) -> PairResult:
    """Compute one SMPO pair's exact gradients holding only one sequence graph in VRAM at a time.

    Probes both chosen and rejected log-probabilities under torch.no_grad() first so zero-loss
    pairs (all scalar gradients 0) never build an un-backwarded checkpoint graph that leaks VRAM.
    Uses the scalar chain rule dL/dtheta = sum_k (dL/dv_k)*(dv_k/dtheta) over the chosen
    preference log-prob, the chosen SFT log-prob (both from one chosen forward), and the
    rejected preference log-prob, with saved RNG state across the probes and backward passes
    so dropout masks match bit-for-bit.
    """
    tw = s.thought_weight
    pids = s.protected_control_ids
    r_cpu_state = torch.get_rng_state()
    r_cuda_state = torch.cuda.get_rng_state(device) if device.type == "cuda" else None
    with torch.no_grad():
        r_val = preference_logp(
            loss_fn(model, ex.prompt_ids, ex.rejected_ids, device),
            ex.rejected_action_start, tw, ex.rejected_ids, pids, is_rejected=True,
        ).item()

    c_cpu_state = torch.get_rng_state()
    c_cuda_state = torch.cuda.get_rng_state(device) if device.type == "cuda" else None
    with torch.no_grad():
        c_nll = loss_fn(model, ex.prompt_ids, ex.chosen_ids, device)
        c_val = preference_logp(c_nll, ex.chosen_action_start, tw, ex.chosen_ids, pids, is_rejected=False).item()
        c_sft_val = (-c_nll.mean()).item()
        del c_nll

    after_cpu_state = torch.get_rng_state()
    after_cuda_state = torch.cuda.get_rng_state(device) if device.type == "cuda" else None

    reference_margin = ex.ref_chosen - ex.ref_rejected
    c_leaf = torch.tensor(c_val, device=device, dtype=torch.float32, requires_grad=True)
    c_sft_leaf = torch.tensor(c_sft_val, device=device, dtype=torch.float32, requires_grad=True)
    r_leaf = torch.tensor(r_val, device=device, dtype=torch.float32, requires_grad=True)
    pair_loss = smpo_margin_loss(
        c_leaf, r_leaf, s.beta, s.target_margin, s.loss_type, s.sft_ratio,
        pair_weight=ex.weight, reference_margin=reference_margin, chosen_sft_logp=c_sft_leaf,
    )
    g_c, g_cs, g_r = (
        0.0 if g is None else g.item()
        for g in torch.autograd.grad(pair_loss, (c_leaf, c_sft_leaf, r_leaf), allow_unused=True)
    )

    if g_c != 0.0 or g_cs != 0.0:
        torch.set_rng_state(c_cpu_state)
        if c_cuda_state is not None:
            torch.cuda.set_rng_state(c_cuda_state, device)
        c_nll = loss_fn(model, ex.prompt_ids, ex.chosen_ids, device)
        objective = (
            g_c * preference_logp(c_nll, ex.chosen_action_start, tw, ex.chosen_ids, pids, is_rejected=False)
            + g_cs * (-c_nll.mean())
        )
        (objective / batch_divisor).backward()
        del c_nll, objective

    if g_r != 0.0:
        torch.set_rng_state(r_cpu_state)
        if r_cuda_state is not None:
            torch.cuda.set_rng_state(r_cuda_state, device)
        r_logp = preference_logp(
            loss_fn(model, ex.prompt_ids, ex.rejected_ids, device),
            ex.rejected_action_start, tw, ex.rejected_ids, pids, is_rejected=True,
        )
        ((g_r / batch_divisor) * r_logp).backward()
        del r_logp

    torch.set_rng_state(after_cpu_state)
    if after_cuda_state is not None:
        torch.cuda.set_rng_state(after_cuda_state, device)

    margin = c_val - r_val
    return PairResult(pair_loss.item(), margin, margin - reference_margin)


def score_reference(
    model,
    loss_fn,
    examples: list[SMPOExample],
    device: torch.device,
    thought_weight: float,
    protected_control_ids: frozenset[int] = frozenset(),
) -> tuple[list[SMPOExample], int]:
    """Fill ref_chosen/ref_rejected with the base model's preference log-probs (adapter disabled).

    Scored once before training: the base weights never change, so the reference is the same
    in every epoch. A pair the GPU cannot score is dropped, as it could not train either.
    """
    was_training = model.training
    model.eval()
    scored: list[SMPOExample] = []
    dropped = 0
    try:
        with torch.no_grad(), model.disable_adapter():
            for ex in examples:
                try:
                    c = preference_logp(
                        loss_fn(model, ex.prompt_ids, ex.chosen_ids, device),
                        ex.chosen_action_start, thought_weight, ex.chosen_ids, protected_control_ids, is_rejected=False,
                    ).item()
                    r = preference_logp(
                        loss_fn(model, ex.prompt_ids, ex.rejected_ids, device),
                        ex.rejected_action_start, thought_weight, ex.rejected_ids, protected_control_ids, is_rejected=True,
                    ).item()
                except torch.cuda.OutOfMemoryError:
                    dropped += 1
                    gc.collect()
                    release_cuda_cache(device)
                    continue
                scored.append(ex._replace(ref_chosen=c, ref_rejected=r))
    finally:
        model.train(was_training)
    return scored, dropped


def offload_multimodal_towers(model) -> list[str]:
    """Move multimodal encoders to CPU: text-only training never runs them.

    On Gemma 4 this frees about 1.5 GiB of VRAM on 16 GB GPUs without changing any math.
    """
    moved: set[str] = set()
    for container in (model, getattr(model, "model", None)):
        if container is None:
            continue
        for attr in ("vision_tower", "audio_tower", "embed_vision", "embed_audio", "vision_embedder"):
            sub = getattr(container, attr, None)
            if sub is not None and hasattr(sub, "to"):
                sub.to("cpu")
                moved.add(attr)
    return sorted(moved)


def file_sha256(path: Path) -> str:
    return hashlib.sha256(path.read_bytes()).hexdigest()


TRAINING_SUMMARY_FILE = "training_summary.json"
TRAINING_SUMMARY_SCHEMA = "lora-train-summary.v1"
# Arguments that carry secrets never reach the summary.
SUMMARY_EXCLUDED_ARGS = frozenset({"llamacpp_api_key", "llamacpp_api_key_file"})


def write_training_summary(args: argparse.Namespace, run: dict) -> Path:
    """Record the run's script hash, arguments, and loss/margin trajectory next to the adapter."""
    settings = {
        k: (str(v) if isinstance(v, Path) else v)
        for k, v in sorted(vars(args).items())
        if k not in SUMMARY_EXCLUDED_ARGS
    }
    summary = {
        "schema": TRAINING_SUMMARY_SCHEMA,
        "lora_py_sha256": file_sha256(Path(__file__).resolve()),
        "args": settings,
        **run,
    }
    path = args.output_dir / TRAINING_SUMMARY_FILE
    path.write_text(json.dumps(summary, indent=2), encoding="utf-8")
    log(f"training summary written to {path}")
    return path


def quantiles(values: list[float]) -> dict:
    if not values:
        return {}
    v = sorted(values)
    return {
        "n": len(v),
        "mean": sum(v) / len(v),
        "min": v[0],
        "p50": v[len(v) // 2],
        "max": v[-1],
        "positive_fraction": sum(1 for x in v if x > 0) / len(v),
    }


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


def lora_config_for_model(model, rank: int, targets: str = "all", dropout: float = 0.05) -> LoraConfig:
    lora_kwargs: dict = {
        "r": rank,
        "lora_alpha": 2 * rank,
        "lora_dropout": dropout,
        "target_modules": "all-linear",
        "task_type": "CAUSAL_LM",
    }
    multimodal_attrs = ("vision_tower", "audio_tower", "embed_vision", "embed_audio", "vision_embedder")
    containers = (model, getattr(model, "model", None))
    has_multimodal = any(
        hasattr(obj, attr) for obj in containers if obj is not None for attr in multimodal_attrs
    )
    model_type = getattr(getattr(model, "config", None), "model_type", "")
    if model_type in ("gemma4", "gemma4_text", "gemma4_unified"):
        # Gemma 4 has per-layer embedding projections (per_layer_model_projection,
        # per_layer_projection, embedding_projection) and multimodal towers whose
        # clippable/projection layers are corrupted by "all-linear". Target only
        # text decoder projections.
        prefix = r".*language_model\.layers\.\d+\." if has_multimodal else r".*layers\.\d+\."
        if targets == "mlp":
            suffix = r"mlp\.(gate_proj|up_proj|down_proj)$"
        elif targets == "attn":
            suffix = r"self_attn\.(q_proj|k_proj|v_proj|o_proj)$"
        else:
            suffix = r"(self_attn\.(q_proj|k_proj|v_proj|o_proj)|mlp\.(gate_proj|up_proj|down_proj))$"
        lora_kwargs["target_modules"] = prefix + suffix
    else:
        if targets == "mlp":
            lora_kwargs["target_modules"] = ["gate_proj", "up_proj", "down_proj"]
        elif targets == "attn":
            lora_kwargs["target_modules"] = ["q_proj", "k_proj", "v_proj", "o_proj"]
        if has_multimodal:
            lora_kwargs["exclude_modules"] = list(multimodal_attrs)
    return LoraConfig(**lora_kwargs)


def main() -> int:
    t_start = time.monotonic()
    args = parse_args()
    if (
        min(args.epochs, args.rank, args.max_length, args.grad_accum) < 1
        or not math.isfinite(args.learning_rate)
        or args.learning_rate <= 0
    ):
        log("--epochs, --rank, --max-length, --grad-accum, and --learning-rate must be finite and positive")
        return 2
    if (
        not math.isfinite(args.smpo_beta)
        or not math.isfinite(args.smpo_target_margin)
        or not math.isfinite(args.smpo_sft_ratio)
        or args.smpo_beta <= 0
        or args.smpo_target_margin < 0
        or args.smpo_sft_ratio < 0
    ):
        log("--smpo-beta must be finite and positive, and --smpo-target-margin / --smpo-sft-ratio finite and non-negative")
        return 2
    if not math.isfinite(args.smpo_thought_weight) or not 0.0 <= args.smpo_thought_weight <= 1.0:
        log("--smpo-thought-weight must be finite and in [0, 1]")
        return 2
    if not math.isfinite(args.cuda_mem_fraction) or (args.cuda_mem_fraction != 0.0 and not 0.0 < args.cuda_mem_fraction < 1.0):
        log("--cuda-mem-fraction must be 0 (uncapped) or finite in (0, 1)")
        return 2
    set_seed(args.seed)
    if args.output_dir.exists() and any(args.output_dir.iterdir()):
        log(f"{args.output_dir} is not empty")
        return 2

    if torch.cuda.is_available():
        torch.backends.cuda.matmul.allow_tf32 = True
        torch.set_float32_matmul_precision("high")
        if args.cuda_mem_fraction > 0.0:
            torch.cuda.set_per_process_memory_fraction(args.cuda_mem_fraction, 0)
            log(f"CUDA memory capped at {args.cuda_mem_fraction:.2f} of device 0")

    if args.model and args.llamacpp_gguf:
        check_served_parity(Path(args.model), args.llamacpp_gguf)
    is_smpo = args.objective == "smpo"
    if is_smpo:
        smpo_pairs = load_smpo_pairs(args.data)
        turns, structured = [], True
    else:
        smpo_pairs = []
        turns, structured = load_turns(args.data)
    t0 = time.monotonic()
    if args.llamacpp and args.llamacpp_gguf:
        blob = args.llamacpp_gguf
        if not blob.is_file():
            raise SystemExit(f"GGUF file not found at {blob}")
        prompts = None
    elif structured:
        if args.served:
            raise SystemExit("structured tool_calls/tools and SMPO datasets require --model or --llamacpp-gguf (local tokenizer chat template)")
        blob, prompts = None, None
    else:
        blob, prompts = served_prompts(args, turns) if args.served else (None, None)
        if args.served:
            log(f"rendered {len(prompts)} prompts in {time.monotonic() - t0:.1f}s")
    four_bit = not (args.no_4bit or args.served)
    single_cuda_bf16 = not four_bit and torch.cuda.is_available() and torch.cuda.device_count() == 1
    log(f"loading {args.served or args.model} ({'4-bit nf4' if four_bit else 'bf16'})")
    t0 = time.monotonic()
    model, tokenizer = gcg.load_model(args.model, four_bit, blob, device_map=None if single_cuda_bf16 else "auto", double_quant=four_bit)
    if single_cuda_bf16:
        model = model.to("cuda:0")
    log(f"model ready in {time.monotonic() - t0:.1f}s")
    if torch.cuda.is_available():
        moved = offload_multimodal_towers(model)
        if moved:
            torch.cuda.empty_cache()
            log(f"multimodal modules moved to cpu: {moved} (cuda alloc={torch.cuda.memory_allocated() / (1024**3):.2f}GiB)")
    add_bos = gguf_add_bos(blob) if blob is not None else bool(getattr(tokenizer, "add_bos_token", False))
    if is_smpo:
        thinking_probe = [(p, c, t, th) for p, c, _, t, _, th in smpo_pairs] + [(p, r, t, th) for p, _, r, t, _, th in smpo_pairs]
        enable_thinking = resolve_enable_thinking(args.enable_thinking, tokenizer, thinking_probe)
        if enable_thinking is not None:
            log(f"chat template enable_thinking={enable_thinking} (mode={args.enable_thinking})")
        log_row_thinking(enable_thinking, [th for *_, th in smpo_pairs], "preference pair")
        examples, skipped = build_smpo_examples(smpo_pairs, tokenizer, add_bos, args.max_length, enable_thinking=enable_thinking)
        if args.smpo_ignore_pair_weights:
            examples = [ex._replace(weight=1.0) for ex in examples]
        ws = sorted(ex.weight for ex in examples)
        w_info = f" weights(min={ws[0]:.3f}, p50={ws[len(ws)//2]:.3f}, max={ws[-1]:.3f})" if ws else ""
        log(f"{len(examples)} preference-pair examples ({skipped} over {args.max_length} tokens skipped){w_info}")
        if args.smpo_thought_weight != 1.0:
            split_c = sum(1 for ex in examples if 0 < ex.chosen_action_start < len(ex.chosen_ids))
            split_r = sum(1 for ex in examples if 0 < ex.rejected_action_start < len(ex.rejected_ids))
            log(f"thought/action split found on {split_c} chosen and {split_r} rejected replies; unsplit replies score uniformly")
    else:
        rendered_replies = None
        enable_thinking = resolve_enable_thinking(args.enable_thinking, tokenizer, turns)
        if enable_thinking is not None:
            log(f"chat template enable_thinking={enable_thinking} (mode={args.enable_thinking})")
        log_row_thinking(enable_thinking, [th for *_, th in turns], "assistant turn")
        if structured:
            prompts, rendered_replies = template_structured_pairs(tokenizer, turns, enable_thinking=enable_thinking)
        elif prompts is None:
            prompts = template_prompts(tokenizer, turns, enable_thinking=enable_thinking)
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
    lora_dropout = 0.0 if is_smpo else 0.05
    model = get_peft_model(model, lora_config_for_model(model, args.rank, targets=args.lora_targets, dropout=lora_dropout))
    if is_smpo:
        log(
            f"objective=smpo loss_type={args.smpo_loss_type} beta={args.smpo_beta:g} "
            f"target_margin={args.smpo_target_margin:g} sft_ratio={args.smpo_sft_ratio:g} "
            f"reference={args.smpo_reference} thought_weight={args.smpo_thought_weight:g} "
            f"lora targets={args.lora_targets} rank={args.rank} alpha={2 * args.rank} "
            f"lr={args.learning_rate:.2e} scheduler={args.lr_scheduler}"
        )
    else:
        log(f"lora targets={args.lora_targets} rank={args.rank} alpha={2 * args.rank} lr={args.learning_rate:.2e} scheduler={args.lr_scheduler}")
    trainable_n, all_n = model.get_nb_trainable_parameters()
    log(f"trainable params: {trainable_n:,} || all params: {all_n:,} || trainable%: {100.0 * trainable_n / max(all_n, 1):.4f}")
    model.train()

    if is_smpo:
        probe_pair = min(examples, key=lambda ex: len(ex.prompt_ids) + len(ex.chosen_ids))
        probe = (probe_pair.prompt_ids, probe_pair.chosen_ids)
    else:
        probe = min(examples, key=lambda ex: len(ex[0]) + len(ex[1]))
    loss_fn = chunked_reply_token_nll if check_chunked_loss(model, probe, device) else reply_token_nll
    reference_margins: list[float] = []
    reference_dropped = 0
    protected_ids = protected_control_token_ids(tokenizer) if (is_smpo and args.smpo_protect_control_tokens) else frozenset()
    if protected_ids:
        log(f"protecting {len(protected_ids)} structural control token id(s) from SMPO rejected penalty: {sorted(protected_ids)}")
    if is_smpo and args.smpo_reference == "base":
        t0 = time.monotonic()
        examples, reference_dropped = score_reference(model, loss_fn, examples, device, args.smpo_thought_weight, protected_ids)
        reference_margins = [ex.ref_chosen - ex.ref_rejected for ex in examples]
        rq = quantiles(reference_margins)
        rq_info = f" margin(mean={rq['mean']:+.4f}, p50={rq['p50']:+.4f}, positive={rq['positive_fraction']:.2f})" if rq else ""
        log(f"base reference scored {len(examples)} pairs in {time.monotonic() - t0:.1f}s ({reference_dropped} dropped on OOM){rq_info}")
        if not examples:
            log("no pair could be scored against the base reference")
            return 1
    settings = SMPOSettings(
        args.smpo_beta, args.smpo_target_margin, args.smpo_loss_type, args.smpo_sft_ratio,
        args.smpo_thought_weight, protected_ids,
    )
    trainable = [p for p in model.parameters() if p.requires_grad]
    optimizer = make_optimizer(trainable, args.learning_rate, device)
    steps = math.ceil(len(examples) / args.grad_accum) * args.epochs
    warmup = max(1, steps // 20)
    if args.lr_scheduler == "linear":
        scheduler = get_linear_schedule_with_warmup(optimizer, warmup, steps)
    else:
        scheduler = get_cosine_schedule_with_warmup(optimizer, warmup, steps)
    order = list(range(len(examples)))
    rng = random.Random(args.seed)
    step = 0
    oom_pairs = 0
    discarded_pairs = 0
    history: list[dict] = []
    final_margins: dict[int, float] = {}
    final_reward_margins: dict[int, float] = {}
    t_train = time.monotonic()
    if device.type == "cuda":
        torch.cuda.reset_peak_memory_stats(device)
    for epoch in range(1, args.epochs + 1):
        rng.shuffle(order)
        for window_start in range(0, len(order), args.grad_accum):
            window = order[window_start:window_start + args.grad_accum]
            batch = len(window)
            running = 0.0
            running_margin = 0.0
            running_reward = 0.0
            running_acc = 0.0
            contributed = 0
            window_margins: dict[int, PairResult] = {}
            for idx in window:
                try:
                    if is_smpo:
                        result = smpo_pair_backward(model, loss_fn, examples[idx], device, batch, settings)
                        running += result.loss
                        running_margin += result.margin
                        running_reward += result.reward_margin
                        running_acc += 1.0 if result.reward_margin > 0 else 0.0
                        window_margins[idx] = result
                    else:
                        loss = loss_fn(model, *examples[idx], device).mean()
                        (loss / batch).backward()
                        running += loss.item()
                        del loss
                    contributed += 1
                except torch.cuda.OutOfMemoryError:
                    # A pair can OOM after part of its gradient landed; the window's gradient
                    # is no longer a clean sum, so drop it and keep the window's remaining pairs.
                    optimizer.zero_grad(set_to_none=True)
                    gc.collect()
                    release_cuda_cache(device)
                    oom_pairs += 1
                    discarded_pairs += contributed
                    log(f"CUDA OOM on example {idx}: dropped it and {contributed} earlier pair(s) of this window")
                    running = running_margin = running_reward = running_acc = 0.0
                    contributed = 0
                    window_margins.clear()
            applied_lr = scheduler.get_last_lr()[0]
            if contributed:
                if contributed < batch:
                    # Pairs backpropagated with a 1/batch divisor; rescale to a mean over contributed pairs.
                    for p in trainable:
                        if p.grad is not None:
                            p.grad.mul_(batch / contributed)
                torch.nn.utils.clip_grad_norm_(trainable, 1.0)
                optimizer.step()
                # Advance the LR scheduler only after optimizer.step() ran.
                scheduler.step()
            optimizer.zero_grad(set_to_none=True)
            if epoch == args.epochs:
                for idx, result in window_margins.items():
                    final_margins[idx] = result.margin
                    final_reward_margins[idx] = result.reward_margin
            step += 1
            entry: dict[str, object] = {
                "epoch": epoch,
                "step": step,
                "pairs": contributed,
                "loss": (running / contributed) if contributed else None,
                "lr": applied_lr,
            }
            extra = ""
            if is_smpo and contributed:
                entry |= {"margin": running_margin / contributed, "acc": running_acc / contributed}
                extra += f" margin={running_margin / contributed:+.4f}"
                if args.smpo_reference != "none":
                    entry["reward_margin"] = running_reward / contributed
                    extra += f" reward_margin={running_reward / contributed:+.4f}"
                extra += f" acc={running_acc / contributed:.2f}"
            if contributed < batch:
                extra += f" pairs={contributed}/{batch}"
            if device.type == "cuda":
                gib = 1024**3
                entry |= {
                    "vram_alloc_gib": torch.cuda.memory_allocated(device) / gib,
                    "vram_reserved_gib": torch.cuda.memory_reserved(device) / gib,
                    "vram_peak_gib": torch.cuda.max_memory_reserved(device) / gib,
                }
                extra += f" vram={entry['vram_alloc_gib']:.2f}/{entry['vram_reserved_gib']:.2f}GiB peak={entry['vram_peak_gib']:.2f}GiB"
            history.append(entry)
            loss_str = f"{entry['loss']:.4f}" if isinstance(entry["loss"], float) else "skipped-oom"
            log(f"epoch {epoch}/{args.epochs} step {step}/{steps} loss {loss_str} lr {entry['lr']:.2e}{extra}")

    if device.type == "cuda":
        log(f"peak CUDA VRAM: alloc={torch.cuda.max_memory_allocated(device) / (1024**3):.2f}GiB reserved={torch.cuda.max_memory_reserved(device) / (1024**3):.2f}GiB")
    if oom_pairs:
        log(f"{oom_pairs} pair(s) hit CUDA OOM and {discarded_pairs} earlier pair(s) were discarded with them")

    model.peft_config["default"].base_model_name_or_path = args.served or args.model
    # Extract LoRA tensors directly from named_parameters() instead of calling
    # model.save_pretrained() -> state_dict(), which walks 4-bit bitsandbytes
    # Params4bit tensors and can SIGSEGV (exit 139) on WSL2 CUDA.
    from safetensors.torch import save_file as safetensors_save_file

    args.output_dir.mkdir(parents=True, exist_ok=True)
    if device.type == "cuda":
        torch.cuda.synchronize(device)
        torch.cuda.empty_cache()
    adapter_name = "default"
    needle = f".{adapter_name}."
    suffix = f".{adapter_name}"
    cpu_state: dict[str, torch.Tensor] = {}
    for name, param in model.named_parameters():
        if "lora_" not in name and "modules_to_save" not in name:
            continue
        if needle in name:
            clean_key = name.replace(needle, ".")
        elif name.endswith(suffix):
            clean_key = name[:-len(suffix)]
        else:
            continue
        cpu_state[clean_key] = param.detach().to("cpu", copy=True).contiguous()
    if not cpu_state:
        raise RuntimeError(f"no LoRA adapter parameters found for adapter {adapter_name!r}")
    model.peft_config[adapter_name].save_pretrained(args.output_dir)
    safetensors_save_file(cpu_state, str(args.output_dir / "adapter_model.safetensors"), metadata={"format": "pt"})
    base = model.get_base_model()
    base_config = base.config.to_dict()
    base_config.pop("quantization_config", None)
    # A config built from GGUF metadata can lack the class name that converters key on.
    if not base_config.get("architectures"):
        base_config["architectures"] = [type(base).__name__]
    (args.output_dir / "base").mkdir(parents=True, exist_ok=True)
    (args.output_dir / "base" / "config.json").write_text(json.dumps(base_config, indent=2, default=str), encoding="utf-8")
    write_training_summary(args, {
        "objective": args.objective,
        "examples": len(examples),
        "skipped_over_max_length": skipped,
        "reference_dropped": reference_dropped,
        "oom_pairs": oom_pairs,
        "discarded_pairs": discarded_pairs,
        "steps": step,
        "train_seconds": round(time.monotonic() - t_train, 1),
        "reference_margin": quantiles(reference_margins),
        # Margins as seen during the last epoch, before each pair's own optimizer step.
        "last_epoch_margin": quantiles(list(final_margins.values())),
        "last_epoch_reward_margin": quantiles(list(final_reward_margins.values())),
        "history": history,
    })
    log(f"adapter written to {args.output_dir} (train {time.monotonic() - t_train:.1f}s, total {time.monotonic() - t_start:.1f}s)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
