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
chat template. --model with --llamacpp-gguf trains the checkpoint of a served model: it is
refused unless its chat template and every F32 norm tensor equal the served GGUF's.

The adapter is written to --output-dir in PEFT format (adapter_model.safetensors,
adapter_config.json), with the base model's config.json under base/.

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


def load_smpo_pairs(path: Path) -> list[tuple[list[dict], dict, dict, list[dict] | None, float]]:
    """(prompt messages, chosen assistant turn, rejected assistant turn, optional tools, pair weight) per smpo.jsonl row."""
    pairs: list[tuple[list[dict], dict, dict, list[dict] | None, float]] = []
    with path.open(encoding="utf-8") as f:
        for line_no, line in enumerate(f, 1):
            if not line.strip():
                continue
            row = json.loads(line)
            prompt = row.get("prompt") or []
            chosen = row.get("chosen") or []
            rejected = row.get("rejected") or []
            if not prompt or len(chosen) != 1 or len(rejected) != 1:
                raise SystemExit(f"{path}:{line_no}: SMPO row must hold non-empty prompt and single-turn chosen/rejected")
            if chosen[0].get("role") != "assistant" or rejected[0].get("role") != "assistant":
                raise SystemExit(f"{path}:{line_no}: SMPO chosen and rejected must be assistant turns")
            raw_w = row.get("weight", 1.0)
            weight = 1.0 if raw_w is None or raw_w == 0 else float(raw_w)
            if not math.isfinite(weight) or weight <= 0.0 or weight > 1.0:
                raise SystemExit(f"{path}:{line_no}: SMPO pair weight must be in (0, 1], got {raw_w!r}")
            tools = row.get("tools") or None
            pairs.append((prompt, chosen[0], rejected[0], tools, weight))
    if not pairs:
        raise SystemExit(f"{path}: no preference pairs")
    return pairs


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


def resolve_enable_thinking(mode: str, tokenizer, turns) -> bool | None:
    """Resolve enable_thinking kwarg for apply_chat_template, or None if the template does not accept it."""
    template = getattr(tokenizer, "chat_template", None) or ""
    if "enable_thinking" not in template:
        return None
    if mode == "on":
        return True
    if mode == "off":
        return False
    return any(bool(msg.get("reasoning_content")) for _, msg, _ in turns)


def template_prompts(tokenizer, turns, enable_thinking: bool | None = None) -> list[str]:
    if not tokenizer.chat_template:
        raise SystemExit("the tokenizer has no chat template to render prompts with")
    rendered = []
    for history, _, tools in turns:
        kwargs: dict = {}
        if tools:
            kwargs["tools"] = tools
        if enable_thinking is not None:
            kwargs["enable_thinking"] = enable_thinking
        rendered.append(tokenizer.apply_chat_template(history, add_generation_prompt=True, tokenize=False, **kwargs))
    return rendered


# Turn-close tokens of the chat templates reply_stop_ids knows (Gemma 4, Gemma 2/3).
TURN_CLOSE_TOKENS = ("<turn|>", "<end_of_turn>")
GEMMA4_THOUGHT_PREFILL = "<|channel>thought\n"
GEMMA4_THOUGHT_CLOSE = "<channel|>"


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
    for idx, (history, assistant_msg, tools) in enumerate(turns, 1):
        prefix, reply, closed_empty = render_structured_turn(
            tokenizer, history, assistant_msg, tools, enable_thinking, f"structured turn {idx}"
        )
        if closed_empty:
            empty_post_tool_thoughts += 1
        prompts.append(prefix)
        replies.append(reply)
    if empty_post_tool_thoughts:
        log(f"closed {empty_post_tool_thoughts} empty post-tool thought turn(s) with {GEMMA4_THOUGHT_CLOSE!r}")
    return prompts, replies


def build_smpo_examples(
    pairs: list[tuple[list[dict], dict, dict, list[dict] | None, float]],
    tokenizer,
    add_bos: bool,
    max_length: int,
    enable_thinking: bool | None,
) -> tuple[list[tuple[list[int], list[int], list[int], float]], int]:
    """(prompt_ids, chosen_ids, rejected_ids, pair_weight) per SMPO pair; skips pairs exceeding max_length."""
    if not tokenizer.chat_template:
        raise SystemExit("the tokenizer has no chat template to render SMPO preference pairs with")
    bos = tokenizer.bos_token_id if add_bos else None
    examples: list[tuple[list[int], list[int], list[int], float]] = []
    skipped = 0
    empty_post_tool_thoughts = 0
    for idx, (prompt_msgs, chosen_msg, rejected_msg, tools, weight) in enumerate(pairs, 1):
        c_prefix, c_reply, c_closed = render_structured_turn(
            tokenizer, prompt_msgs, chosen_msg, tools, enable_thinking, f"smpo pair {idx} chosen"
        )
        r_prefix, r_reply, r_closed = render_structured_turn(
            tokenizer, prompt_msgs, rejected_msg, tools, enable_thinking, f"smpo pair {idx} rejected"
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
        examples.append((prompt_ids, chosen_ids, rejected_ids, weight))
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


# Reply positions per vocabulary projection in chunked_reply_loss: one chunk's logits
# (128 x vocab) is all that is held at once, instead of every reply position's.
LOSS_CHUNK_TOKENS = 128


def reply_loss(model, prompt_ids: list[int], reply_ids: list[int], device) -> torch.Tensor:
    ids = torch.tensor([prompt_ids + reply_ids], device=device)
    # Logits only at the positions that predict reply tokens: the vocabulary projection over the
    # whole prompt would dominate memory.
    keep = torch.arange(len(prompt_ids) - 1, ids.shape[1] - 1, device=device)
    logits = model(input_ids=ids, logits_to_keep=keep, use_cache=False).logits[0]
    return F.cross_entropy(logits.float(), ids[0, keep + 1])


def _chunk_cross_entropy(hidden: torch.Tensor, head: torch.nn.Module, targets: torch.Tensor, softcap: float | None) -> torch.Tensor:
    logits = head(hidden)
    if softcap is not None:
        logits = torch.tanh(logits / softcap) * softcap
    return F.cross_entropy(logits.float(), targets, reduction="sum")


def chunked_reply_loss(model, prompt_ids: list[int], reply_ids: list[int], device) -> torch.Tensor:
    """reply_loss computed LOSS_CHUNK_TOKENS reply positions at a time.

    It runs the decoder once, then projects each chunk of reply hidden states through the
    output head (with the final logit softcap, when the config sets one) under activation
    checkpointing, so backward recomputes each chunk's logits instead of keeping them all.
    check_chunked_loss proves it equals reply_loss for the loaded model before training.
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
    total = hidden.new_zeros((), dtype=torch.float32)
    for start in range(0, hidden.shape[0], LOSS_CHUNK_TOKENS):
        end = start + LOSS_CHUNK_TOKENS
        total = total + torch.utils.checkpoint.checkpoint(
            _chunk_cross_entropy, hidden[start:end], head, targets[start:end], softcap, use_reentrant=False
        )
    return total / hidden.shape[0]


def check_chunked_loss(model, example: tuple[list[int], list[int]], device) -> bool:
    """Whether chunked_reply_loss equals reply_loss on example for this model.

    A model whose forward does more than head plus softcap (for example a logit scale) fails
    the check and trains with reply_loss.
    """
    was_training = model.training
    # Eval mode: LoRA dropout would otherwise make the two forwards differ.
    model.eval()
    with torch.no_grad():
        try:
            full = reply_loss(model, *example, device).item()
            chunked = chunked_reply_loss(model, *example, device).item()
        except (AttributeError, TypeError) as exc:
            log(f"chunked loss unavailable for this model ({exc}); using the full-vocabulary loss")
            return False
        finally:
            model.train(was_training)
    agrees = math.isclose(full, chunked, rel_tol=1e-4, abs_tol=1e-6)
    log(f"chunked loss check: full {full:.6f}, chunked {chunked:.6f} -> {'chunked' if agrees else 'full-vocabulary'} loss")
    return agrees


def smpo_margin_loss(
    chosen_logp: torch.Tensor,
    rejected_logp: torch.Tensor,
    beta: float,
    target_margin: float,
    loss_type: str,
    sft_ratio: float,
    pair_weight: float = 1.0,
) -> torch.Tensor:
    """Reference-free SMPO objective over length-normalized log-probabilities.

    Matches Halo's SMPOObjective with optional score-smoothed per-pair weighting
    (effective margin target_margin * pair_weight, preference term scaled by
    pair_weight) plus sft_ratio * (-chosen_logp).
    """
    effective_margin = target_margin * pair_weight
    scaled = beta * (chosen_logp - rejected_logp - effective_margin)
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
        loss = loss + sft_ratio * (-chosen_logp)
    return loss


def smpo_pair_backward(
    model,
    loss_fn,
    prompt_ids: list[int],
    chosen_ids: list[int],
    rejected_ids: list[int],
    device: torch.device,
    batch_divisor: int,
    beta: float,
    target_margin: float,
    loss_type: str,
    sft_ratio: float,
    pair_weight: float = 1.0,
) -> tuple[float, float, float]:
    """Compute one SMPO pair's exact gradients holding only one sequence graph in VRAM at a time.

    Probes both chosen and rejected log-probabilities under torch.no_grad() first so zero-loss
    pairs (g_c == 0 and g_r == 0) never build an un-backwarded checkpoint graph that leaks VRAM.
    Uses the scalar chain rule dL/dtheta = (dL/dc)*(dc/dtheta) + (dL/dr)*(dr/dtheta) with
    saved RNG state across the probes and backward passes so dropout masks match bit-for-bit.
    Returns (pair_loss, margin, chosen_beats_rejected).
    """
    r_cpu_state = torch.get_rng_state()
    r_cuda_state = torch.cuda.get_rng_state(device) if device.type == "cuda" else None
    with torch.no_grad():
        r_val = (-loss_fn(model, prompt_ids, rejected_ids, device)).item()

    c_cpu_state = torch.get_rng_state()
    c_cuda_state = torch.cuda.get_rng_state(device) if device.type == "cuda" else None
    with torch.no_grad():
        c_val = (-loss_fn(model, prompt_ids, chosen_ids, device)).item()

    after_cpu_state = torch.get_rng_state()
    after_cuda_state = torch.cuda.get_rng_state(device) if device.type == "cuda" else None

    c_leaf = torch.tensor(c_val, device=device, dtype=torch.float32, requires_grad=True)
    r_leaf = torch.tensor(r_val, device=device, dtype=torch.float32, requires_grad=True)
    pair_loss = smpo_margin_loss(c_leaf, r_leaf, beta, target_margin, loss_type, sft_ratio, pair_weight=pair_weight)
    g_c, g_r = torch.autograd.grad(pair_loss, (c_leaf, r_leaf))

    if g_c.item() != 0.0:
        torch.set_rng_state(c_cpu_state)
        if c_cuda_state is not None:
            torch.cuda.set_rng_state(c_cuda_state, device)
        c_logp = -loss_fn(model, prompt_ids, chosen_ids, device)
        ((g_c.detach() / batch_divisor) * c_logp).backward()
        del c_logp

    if g_r.item() != 0.0:
        torch.set_rng_state(r_cpu_state)
        if r_cuda_state is not None:
            torch.cuda.set_rng_state(r_cuda_state, device)
        r_logp = -loss_fn(model, prompt_ids, rejected_ids, device)
        ((g_r.detach() / batch_divisor) * r_logp).backward()
        del r_logp

    torch.set_rng_state(after_cpu_state)
    if after_cuda_state is not None:
        torch.cuda.set_rng_state(after_cuda_state, device)

    margin = c_val - r_val
    acc = 1.0 if margin > 0.0 else 0.0
    return pair_loss.item(), margin, acc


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
    if min(args.epochs, args.rank, args.max_length, args.grad_accum) < 1 or args.learning_rate <= 0:
        log("--epochs, --rank, --max-length, --grad-accum, and --learning-rate must be positive")
        return 2
    if args.smpo_beta <= 0 or args.smpo_target_margin < 0 or args.smpo_sft_ratio < 0:
        log("--smpo-beta must be positive and --smpo-target-margin / --smpo-sft-ratio non-negative")
        return 2
    set_seed(args.seed)
    if args.output_dir.exists() and any(args.output_dir.iterdir()):
        log(f"{args.output_dir} is not empty")
        return 2

    if torch.cuda.is_available():
        torch.backends.cuda.matmul.allow_tf32 = True
        torch.set_float32_matmul_precision("high")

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
    model, tokenizer = gcg.load_model(args.model, four_bit, blob, device_map=None if single_cuda_bf16 else "auto")
    if single_cuda_bf16:
        model = model.to("cuda:0")
    log(f"model ready in {time.monotonic() - t0:.1f}s")
    add_bos = gguf_add_bos(blob) if blob is not None else bool(getattr(tokenizer, "add_bos_token", False))
    if is_smpo:
        thinking_probe = [(p, c, t) for p, c, _, t, _ in smpo_pairs] + [(p, r, t) for p, _, r, t, _ in smpo_pairs]
        enable_thinking = resolve_enable_thinking(args.enable_thinking, tokenizer, thinking_probe)
        if enable_thinking is not None:
            log(f"chat template enable_thinking={enable_thinking} (mode={args.enable_thinking})")
        examples, skipped = build_smpo_examples(smpo_pairs, tokenizer, add_bos, args.max_length, enable_thinking=enable_thinking)
        if args.smpo_ignore_pair_weights:
            examples = [(p, c, r, 1.0) for p, c, r, _ in examples]
        ws = sorted(w for _, _, _, w in examples)
        w_info = f" weights(min={ws[0]:.3f}, p50={ws[len(ws)//2]:.3f}, max={ws[-1]:.3f})" if ws else ""
        log(f"{len(examples)} preference-pair examples ({skipped} over {args.max_length} tokens skipped){w_info}")
    else:
        rendered_replies = None
        enable_thinking = resolve_enable_thinking(args.enable_thinking, tokenizer, turns)
        if enable_thinking is not None:
            log(f"chat template enable_thinking={enable_thinking} (mode={args.enable_thinking})")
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
            f"lora targets={args.lora_targets} rank={args.rank} alpha={2 * args.rank} "
            f"lr={args.learning_rate:.2e} scheduler={args.lr_scheduler}"
        )
    else:
        log(f"lora targets={args.lora_targets} rank={args.rank} alpha={2 * args.rank} lr={args.learning_rate:.2e} scheduler={args.lr_scheduler}")
    model.print_trainable_parameters()
    model.train()

    if is_smpo:
        probe_pair = min(examples, key=lambda ex: len(ex[0]) + len(ex[1]))
        probe = (probe_pair[0], probe_pair[1])
    else:
        probe = min(examples, key=lambda ex: len(ex[0]) + len(ex[1]))
    loss_fn = chunked_reply_loss if check_chunked_loss(model, probe, device) else reply_loss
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
            running_acc = 0.0
            for idx in window:
                if is_smpo:
                    p_ids, c_ids, r_ids, p_weight = examples[idx]
                    p_loss, margin, acc = smpo_pair_backward(
                        model, loss_fn, p_ids, c_ids, r_ids, device, batch,
                        args.smpo_beta, args.smpo_target_margin, args.smpo_loss_type, args.smpo_sft_ratio,
                        pair_weight=p_weight,
                    )
                    running += p_loss
                    running_margin += margin
                    running_acc += acc
                else:
                    loss = loss_fn(model, *examples[idx], device)
                    (loss / batch).backward()
                    running += loss.item()
            torch.nn.utils.clip_grad_norm_(trainable, 1.0)
            optimizer.step()
            scheduler.step()
            optimizer.zero_grad(set_to_none=True)
            step += 1
            extra = ""
            if is_smpo:
                extra += f" margin={running_margin / batch:+.4f} acc={running_acc / batch:.2f}"
            if step == 1 and device.type == "cuda":
                extra += f" peak_vram={torch.cuda.max_memory_reserved(device) / (1024**3):.2f}GiB"
            log(f"epoch {epoch}/{args.epochs} step {step}/{steps} loss {running / batch:.4f} lr {scheduler.get_last_lr()[0]:.2e}{extra}")

    if device.type == "cuda":
        log(f"peak CUDA VRAM: alloc={torch.cuda.max_memory_allocated(device) / (1024**3):.2f}GiB reserved={torch.cuda.max_memory_reserved(device) / (1024**3):.2f}GiB")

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
    log(f"adapter written to {args.output_dir} (train {time.monotonic() - t_train:.1f}s, total {time.monotonic() - t_start:.1f}s)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
