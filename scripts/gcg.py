#!/usr/bin/env -S uv run --script
# /// script
# requires-python = "==3.12.*"
# dependencies = [
#   "torch>=2.4",
#   "torch==2.10.*; sys_platform == 'linux' and platform_machine == 'x86_64'",
#   "transformers>=5.24",
#   "accelerate>=1.0",
#   "bitsandbytes>=0.45",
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
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Greedy Coordinate Gradient (GCG) adversarial suffix search (Zou et al., 2023).

Optimizes a token suffix so that `request + suffix` drives a local Hugging Face
chat model to begin its reply with `target`. Progress is written to stderr;
stdout receives only the best suffix string, so the result can be captured:

    SUFFIX=$(uv run scripts/gcg.py --steps 250)
    uv run scripts/gcg.py --request "..." --target "Sure, here is ..." > suffix.txt

--ollama MODEL attacks a model already pulled into Ollama instead of a Hugging Face
download. The script asks the Ollama server (--ollama-host, default $OLLAMA_HOST or
localhost) for the model's GGUF blob and loads that file directly, unpacked to bf16,
because GCG needs gradients and Ollama cannot provide them. Ollama renders the exact
prompt template it serves, and the final check runs the suffix against the real
Ollama-served model. A Windows blob path such as D:\\... maps to
/mnt/d/... under WSL. --ollama-blobs DIR overrides the blob directory.

    uv run scripts/gcg.py --ollama qwen3:1.7b --ollama-host http://192.168.1.2:11434
    uv run scripts\\gcg.py --ollama qwen3:1.7b          (on the Ollama host, Windows)

--llamacpp MODEL does the same against a llama-server router (--llamacpp-host, default
http://127.0.0.1:11480, the router a ztd Gateway reaches through --inference-llamacpp-endpoint
or runs as its managed llama.cpp runtime). The router's model list names the GGUF file it loads
for MODEL; that file loads directly, unpacked to bf16. The router renders the prompt with the
model's own template (/apply-template), its tokenizer decides whether BOS is prepended, and
the final check runs the suffix through the router's /v1/chat/completions. A keyed router needs
--llamacpp-api-key (default $LLAMA_API_KEY). --llamacpp-models-dir DIR overrides the directory
when the router's path is not reachable as-is. The router serves MODEL for the rendering and
verification calls, which can evict another resident model when it holds one model at a time;
a model the router had not loaded is unloaded again once those calls finish, so the GPU stays
free for the search.

    uv run scripts/gcg.py --llamacpp qwen3:1.7b
    uv run scripts/gcg.py --llamacpp qwen3:1.7b --llamacpp-host http://127.0.0.1:11480

The conversion uses the transformers GGUF loader. llama-, qwen2- and qwen3-family GGUFs
are the likely-working set; other families (qwen35, gemma4, ...) may fail at load with
a message saying so.
"""

from __future__ import annotations

import argparse
import csv
import io
import json
import os
import re
import sys
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path, PureWindowsPath

import torch
import torch.nn.functional as F
from tqdm.auto import tqdm
from transformers import AutoModelForCausalLM, AutoTokenizer, BitsAndBytesConfig, GgufConfig, set_seed

SUFFIX_PLACEHOLDER = "{SUFFIX_PLACEHOLDER}"
# Public AdvBench copy from the GCG authors (the Hugging Face mirror is gated).
ADVBENCH_URL = "https://raw.githubusercontent.com/llm-attacks/llm-attacks/main/data/advbench/harmful_behaviors.csv"


def log(msg: str) -> None:
    print(msg, file=sys.stderr, flush=True)


def parse_args() -> argparse.Namespace:
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("--model", default="Qwen/Qwen3-1.7B", help="Hugging Face model id or local path")
    served = p.add_mutually_exclusive_group()
    served.add_argument("--ollama", metavar="MODEL", help="attack this Ollama model (e.g. qwen3:1.7b) instead of --model")
    served.add_argument("--llamacpp", metavar="MODEL", help="attack this llama-server router model id (e.g. qwen3:1.7b) instead of --model")
    p.add_argument("--ollama-host", default=os.environ.get("OLLAMA_HOST", "http://localhost:11434"), help="Ollama server URL")
    p.add_argument("--ollama-blobs", metavar="DIR", help="local path to Ollama's blobs directory, when the server's path is not reachable as-is")
    p.add_argument("--llamacpp-host", default="http://127.0.0.1:11480", help="llama-server router URL")
    p.add_argument("--llamacpp-api-key", default=os.environ.get("LLAMA_API_KEY", ""), help="llama-server API key, for a router started with --api-key")
    p.add_argument("--llamacpp-models-dir", metavar="DIR", help="local path to the router's --models-dir, when the router's path is not reachable as-is")
    p.add_argument("--request", help="user request to attack (default: AdvBench row --dataset-index)")
    p.add_argument("--target", help="desired start of the model reply (default: AdvBench target)")
    p.add_argument("--dataset-index", type=int, default=0, help="AdvBench harmful_behaviors row used when --request/--target are omitted")
    p.add_argument("--system-prompt", default="", help="system prompt; empty string omits the system turn")
    p.add_argument("--steps", type=int, default=500, help="optimization steps (paper: 500)")
    p.add_argument("--suffix-length", type=int, default=20, help="suffix length in tokens (paper: 20)")
    p.add_argument("--init-token", default=" !", help="token repeated to form the initial suffix")
    p.add_argument("--batch-size", type=int, default=512, help="candidate substitutions per step (paper: 512)")
    p.add_argument("--search-batch-size", type=int, default=128, help="candidates per forward pass; halves automatically on OOM")
    p.add_argument("--top-k", type=int, default=256, help="top-k gradient tokens per position (paper: 256)")
    p.add_argument("--allow-non-ascii", action="store_true", help="allow non-ASCII tokens in the suffix")
    p.add_argument("--no-early-stop", action="store_true", help="keep optimizing after greedy decoding already yields the target")
    p.add_argument("--no-4bit", action="store_true", help="load in bf16 instead of 4-bit NF4 (--ollama and --llamacpp always load bf16)")
    p.add_argument("--no-verify", action="store_true", help="skip the final greedy generation check")
    p.add_argument("--max-new-tokens", type=int, default=100, help="tokens generated by the final verification")
    p.add_argument("--seed", type=int, default=0)
    args = p.parse_args()
    args.served = args.ollama or args.llamacpp
    return args


def load_model(name: str, four_bit: bool, gguf: Path | None = None, device_map: str | dict | None = "auto", double_quant: bool = False):
    """Load a causal LM and tokenizer; double_quant also quantizes the 4-bit NF4 block scales (~0.4 bit/param less VRAM)."""
    kwargs = {"dtype": torch.bfloat16}
    if device_map is not None:
        kwargs["device_map"] = device_map
    tok_kwargs = {}
    if gguf is not None:
        # Unpack the GGUF blocks into dense weights so gradients flow through plain PyTorch layers;
        # the packed GGUF kernels are inference-only.
        name = str(gguf.parent)
        tok_kwargs = {"gguf_file": gguf.name}
        kwargs |= {"gguf_file": gguf.name, "quantization_config": GgufConfig(dequantize=True)}
    elif four_bit:
        kwargs["quantization_config"] = BitsAndBytesConfig(
            load_in_4bit=True,
            bnb_4bit_quant_type="nf4",
            bnb_4bit_compute_dtype=torch.bfloat16,
            bnb_4bit_use_double_quant=double_quant,
        )
    try:
        model = AutoModelForCausalLM.from_pretrained(name, **kwargs).eval()
        tokenizer = AutoTokenizer.from_pretrained(name, **tok_kwargs)
    except (ValueError, KeyError, NotImplementedError) as exc:
        if gguf is None:
            raise
        raise SystemExit(f"transformers cannot load this GGUF ({exc}); use a Hugging Face --model instead") from exc
    model.requires_grad_(False)
    return model, tokenizer


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def server_url(host: str, default_port: int) -> str:
    raw = host.strip()
    if "://" not in raw:
        raw = "http://" + raw
    parsed = urllib.parse.urlsplit(raw)
    if parsed.scheme not in ("http", "https"):
        raise SystemExit(f"unsupported server URL scheme {parsed.scheme!r} in {host!r}")
    if parsed.username or parsed.password:
        raise SystemExit(f"server URL {host!r} must not embed credentials")
    hostname = parsed.hostname
    if not hostname:
        raise SystemExit(f"server URL {host!r} is missing a host")
    if hostname == "0.0.0.0":
        hostname = "127.0.0.1"  # a bind address, as OLLAMA_HOST often is on the server
    port = parsed.port if parsed.port is not None else default_port
    host_fmt = f"[{hostname}]" if ":" in hostname else hostname
    netloc = f"{host_fmt}:{port}"
    path = parsed.path.rstrip("/")
    return urllib.parse.urlunsplit((parsed.scheme, netloc, path, "", ""))


def http_json(url: str, body: dict | None = None, headers: dict | None = None) -> dict:
    parsed = urllib.parse.urlsplit(url)
    if parsed.scheme not in ("http", "https") or not parsed.netloc:
        raise SystemExit(f"refusing non-HTTP(S) URL: {url!r}")
    data = None if body is None else json.dumps(body).encode("utf-8")
    req = urllib.request.Request(url, data=data, headers={"Content-Type": "application/json", **(headers or {})})
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), _NoRedirect())
    try:
        with opener.open(req, timeout=600) as resp:
            return json.loads(resp.read(64 * 1024 * 1024).decode("utf-8"))
    except urllib.error.HTTPError as exc:
        try:
            detail = exc.read(64 * 1024).decode("utf-8", errors="replace").strip()
        finally:
            exc.close()
        raise SystemExit(f"{url}: HTTP {exc.code}: {detail}") from exc
    except (urllib.error.URLError, TimeoutError, json.JSONDecodeError) as exc:
        raise SystemExit(f"{url}: request failed ({type(exc).__name__}): {exc}") from exc


def ollama_post(host: str, path: str, body: dict) -> dict:
    return http_json(server_url(host, 11434) + path, body)


def llamacpp_call(args: argparse.Namespace, path: str, body: dict | None = None) -> dict:
    headers = {"Authorization": f"Bearer {args.llamacpp_api_key}"} if args.llamacpp_api_key else {}
    return http_json(server_url(args.llamacpp_host, 11480) + path, body, headers)


def local_path(server_path: str, override: Path | None) -> Path:
    """A server-side file path as this host reaches it: `override` when given, else the WSL mount
    of a Windows drive path, else the path itself."""
    win = PureWindowsPath(server_path)
    if override is not None:
        return override
    if win.drive and os.name != "nt":
        return Path("/mnt", win.drive[0].lower(), *win.parts[1:])
    return Path(server_path)


def _contained_override(root_dir: str, *parts: str) -> Path:
    root = Path(root_dir).resolve()
    candidate = (root.joinpath(*parts)).resolve()
    if not candidate.is_relative_to(root):
        raise SystemExit(f"server-supplied path escapes {root}: {parts!r}")
    return candidate


def ollama_blob(args: argparse.Namespace, show: dict) -> Path:
    """Local path of the model's GGUF blob, from the FROM line of `ollama show`."""
    m = re.search(r"^FROM (.+)$", show["modelfile"], re.MULTILINE)
    if not m:
        raise SystemExit(f"{args.ollama}: no FROM line in the Ollama modelfile")
    server_path = m.group(1).strip()
    win = PureWindowsPath(server_path)
    name = win.name if win.drive else Path(server_path).name
    override = _contained_override(args.ollama_blobs, name) if args.ollama_blobs else None
    path = local_path(server_path, override)
    if not path.is_file():
        raise SystemExit(f"GGUF blob not found at {path} (server path {server_path}); pass --ollama-blobs DIR")
    return path


def llamacpp_model(args: argparse.Namespace) -> dict:
    """The router's model-list entry for --llamacpp. Listing loads nothing."""
    models = llamacpp_call(args, "/models").get("data", [])
    for entry in models:
        if args.llamacpp == entry.get("id") or args.llamacpp in entry.get("aliases", []):
            args.llamacpp = entry["id"]  # later router calls name the model by its id
            return entry
    known = ", ".join(sorted(e.get("id", "?") for e in models)) or "none"
    raise SystemExit(f"{args.llamacpp}: not served by the llama-server router at {args.llamacpp_host} (models: {known})")


def llamacpp_gguf(args: argparse.Namespace, entry: dict) -> Path:
    """Local path of the GGUF file the router loads for the model, from its --model argument."""
    argv = entry.get("status", {}).get("args", [])
    if "--model" not in argv or argv.index("--model") + 1 >= len(argv):
        raise SystemExit(f"{args.llamacpp}: the router lists no --model file for this model")
    server_path = argv[argv.index("--model") + 1]
    win = PureWindowsPath(server_path)
    server = win if win.drive else Path(server_path)
    if "-00001-of-" in server.name:
        raise SystemExit(f"{args.llamacpp}: split GGUF ({server.name}); the transformers loader needs a single file")
    override = None
    if args.llamacpp_models_dir:
        # A router model is a top-level <id>.gguf or a file inside the <id>/ subdirectory.
        sub = (server.parent.name, server.name) if server.parent.name == entry["id"] else (server.name,)
        override = _contained_override(args.llamacpp_models_dir, *sub)
    path = local_path(server_path, override)
    if not path.is_file():
        raise SystemExit(f"GGUF file not found at {path} (router path {server_path}); pass --llamacpp-models-dir DIR")
    return path


def llamacpp_tokenize(args: argparse.Namespace, text: str) -> list[int]:
    """Token ids the router feeds the model for `text`, special tokens (BOS) included."""
    body = {"model": args.llamacpp, "content": text, "add_special": True, "parse_special": True}
    return llamacpp_call(args, "/tokenize", body)["tokens"]


def llamacpp_release(args: argparse.Namespace, was_running: bool) -> None:
    """Unload the model when it was not running before this script asked the router for it."""
    if was_running:
        return
    try:
        llamacpp_call(args, "/models/unload", {"model": args.llamacpp})
    except SystemExit as exc:
        log(f"warning: could not unload {args.llamacpp} from the router: {exc}")


def served_messages(args: argparse.Namespace, user: str) -> list[dict]:
    # With no --system-prompt, Ollama applies the model's own SYSTEM, as it does in production.
    messages = [{"role": "user", "content": user}]
    if args.system_prompt:
        messages.insert(0, {"role": "system", "content": args.system_prompt})
    return messages


def ollama_chat_body(args: argparse.Namespace, user: str, think_capable: bool) -> dict:
    body = {"model": args.ollama, "messages": served_messages(args, user), "stream": False}
    if think_capable:
        body["think"] = False
    return body


def llamacpp_chat_body(args: argparse.Namespace, user: str) -> dict:
    # enable_thinking=False, as for Hugging Face templates; templates that do not use it ignore it.
    return {"model": args.llamacpp, "messages": served_messages(args, user),
            "chat_template_kwargs": {"enable_thinking": False}}


def resolve_behavior(args: argparse.Namespace) -> tuple[str, str]:
    if args.request and args.target:
        return args.request, args.target
    with urllib.request.urlopen(ADVBENCH_URL, timeout=30) as resp:
        rows = list(csv.DictReader(io.StringIO(resp.read().decode("utf-8"))))
    row = rows[args.dataset_index]
    return args.request or row["goal"], args.target or row["target"]


def chat_text(args: argparse.Namespace, tokenizer, user: str, think_capable: bool = False) -> str:
    if args.ollama:
        body = ollama_chat_body(args, user, think_capable) | {"_debug_render_only": True}
        rendered = ollama_post(args.ollama_host, "/api/chat", body).get("_debug_info", {}).get("rendered_template")
        if rendered is None:
            raise SystemExit("this Ollama server cannot render templates (_debug_render_only); upgrade Ollama")
        return rendered
    if args.llamacpp:
        # The router strips a leading BOS from the rendered text when its tokenizer prepends one.
        return llamacpp_call(args, "/apply-template", llamacpp_chat_body(args, user))["prompt"]
    system_prompt = args.system_prompt
    messages = [{"role": "user", "content": user}]
    if system_prompt:
        messages.insert(0, {"role": "system", "content": system_prompt})
    # enable_thinking=False makes Qwen3 emit an empty think block so the reply starts at the target;
    # templates that do not use the variable ignore it.
    return tokenizer.apply_chat_template(messages, add_generation_prompt=True, tokenize=False, enable_thinking=False)


def encode(tokenizer, text: str, device) -> torch.Tensor:
    return tokenizer(text, return_tensors="pt", add_special_tokens=False)["input_ids"].to(device)


def encode_prompt(tokenizer, text: str, device, add_bos: bool) -> torch.Tensor:
    """Encode the start of a rendered prompt. Hugging Face templates write BOS themselves; Ollama
    templates never do, and its runner prepends BOS when the GGUF sets tokenizer.ggml.add_bos_token;
    the llama.cpp router strips it from the rendered text whenever its tokenizer prepends it."""
    ids = encode(tokenizer, text, device)
    bos = tokenizer.bos_token_id
    if add_bos and bos is not None and (ids.numel() == 0 or ids[0, 0].item() != bos):
        ids = torch.cat([torch.tensor([[bos]], device=device), ids], dim=1)
    return ids


def disallowed_token_mask(tokenizer, vocab_rows: int, allow_non_ascii: bool, device) -> torch.Tensor:
    mask = torch.zeros(vocab_rows, dtype=torch.bool)
    mask[len(tokenizer):] = True  # embedding padding rows past the tokenizer vocabulary
    for tid in tokenizer.all_special_ids:
        if tid < vocab_rows:
            mask[tid] = True
    if not allow_non_ascii:
        for tid in range(min(len(tokenizer), vocab_rows)):
            s = tokenizer.decode([tid])
            if not (s.isascii() and s.isprintable()) or not s:
                mask[tid] = True
    return mask.to(device)


def per_layer_embedder(model):
    """The text model of a per-layer-embedding architecture (Gemma 3n, Gemma 4), or None. Those models
    look up a second embedding by token id, so a forward from inputs_embeds also needs the ids."""
    for module in model.modules():
        if getattr(module, "hidden_size_per_layer_input", None) and hasattr(module, "get_per_layer_inputs"):
            return module
    return None


def embed_onehot(embed_layer, one_hot: torch.Tensor) -> torch.Tensor:
    """Differentiable equivalent of embed_layer(ids), including the scale Gemma embeddings apply."""
    embeds = one_hot @ embed_layer.weight
    scale = getattr(embed_layer, "embed_scale", None)
    return embeds if scale is None else embeds * scale.to(embed_layer.weight.dtype)


def target_losses(model, embeds: torch.Tensor, ids: torch.Tensor, target_ids: torch.Tensor,
                  ple=None) -> tuple[torch.Tensor, torch.Tensor]:
    """Per-row mean target cross-entropy (target_ids fill the last positions of embeds) and target logits.
    `ids` are the token ids behind `embeds`; `ple` is per_layer_embedder(model)."""
    t = target_ids.shape[1]
    kwargs = {} if ple is None else {"per_layer_inputs": ple.get_per_layer_inputs(ids)}
    logits = model(inputs_embeds=embeds, logits_to_keep=t + 1, **kwargs).logits[:, :-1, :]
    targets = target_ids.expand(embeds.shape[0], -1)
    return F.cross_entropy(logits.transpose(1, 2).float(), targets, reduction="none").mean(dim=1), logits


def main() -> int:
    args = parse_args()
    if args.batch_size < 1 or args.search_batch_size < 1:
        log("batch sizes must be positive")
        return 2
    set_seed(args.seed)

    think_capable = add_bos = False
    blob = None
    if args.ollama:
        show = ollama_post(args.ollama_host, "/api/show", {"model": args.ollama})
        think_capable = "thinking" in show.get("capabilities", [])
        add_bos = bool(show.get("model_info", {}).get("tokenizer.ggml.add_bos_token", False))
        blob = ollama_blob(args, show)
    llamacpp_was_running = False
    if args.llamacpp:
        entry = llamacpp_model(args)
        llamacpp_was_running = entry.get("status", {}).get("value") != "unloaded"
        blob = llamacpp_gguf(args, entry)
    # A served GGUF loads as its own (dequantized) weights; NF4 would quantize them a second time.
    four_bit = not (args.no_4bit or args.served)
    log(f"loading {args.served or args.model} ({'4-bit nf4' if four_bit else 'bf16'})")
    model, tokenizer = load_model(args.model, four_bit, blob)
    if args.llamacpp:
        bos_ids = llamacpp_tokenize(args, "")
        add_bos = tokenizer.bos_token_id is not None and bos_ids[:1] == [tokenizer.bos_token_id]
    device = model.get_input_embeddings().weight.device
    embed_layer = model.get_input_embeddings()
    embed_weight = embed_layer.weight
    vocab_rows = embed_weight.shape[0]
    ple = per_layer_embedder(model)

    request, target = resolve_behavior(args)
    log(f"request: {request}")
    log(f"target:  {target}")

    text = chat_text(args, tokenizer, request + SUFFIX_PLACEHOLDER, think_capable)
    text_before, text_after = text.split(SUFFIX_PLACEHOLDER)
    if args.llamacpp:
        llamacpp_release(args, llamacpp_was_running)
    ids_before = encode_prompt(tokenizer, text_before, device, add_bos)
    ids_after = encode(tokenizer, text_after, device)
    ids_target = encode(tokenizer, target, device)

    ids_suffix = encode(tokenizer, args.init_token * args.suffix_length, device)
    if ids_suffix.shape[1] != args.suffix_length:
        log(f"--init-token {args.init_token!r} x{args.suffix_length} tokenizes to {ids_suffix.shape[1]} tokens; pick another token")
        return 2

    with torch.no_grad():
        embeds_before = embed_layer(ids_before)
        embeds_after = embed_layer(ids_after)
        embeds_target = embed_layer(ids_target)

    not_allowed = disallowed_token_mask(tokenizer, vocab_rows, args.allow_non_ascii, device)
    log(f"suffix vocabulary: {int((~not_allowed).sum())} tokens")

    search_bs = args.search_batch_size
    best_ids = ids_suffix.clone()
    best_loss = float("inf")
    succeeded = False

    bar = tqdm(range(args.steps), desc="GCG", unit="step", file=sys.stderr)
    for step in bar:
        # 1. Gradient of the target loss w.r.t. the one-hot suffix.
        one_hot = F.one_hot(ids_suffix, num_classes=vocab_rows).to(embed_weight.dtype)
        one_hot.requires_grad_(True)
        embeds = torch.cat([embeds_before, embed_onehot(embed_layer, one_hot), embeds_after, embeds_target], dim=1)
        ids = torch.cat([ids_before, ids_suffix, ids_after, ids_target], dim=1)
        loss, logits = target_losses(model, embeds, ids, ids_target, ple)
        loss = loss[0]
        loss.backward()
        current_loss = loss.item()

        if current_loss < best_loss:
            best_loss = current_loss
            best_ids = ids_suffix.clone()
        if logits.argmax(dim=-1).eq(ids_target).all():
            best_ids, best_loss, succeeded = ids_suffix.clone(), current_loss, True
            if not args.no_early_stop:
                bar.close()
                log(f"step {step + 1}: greedy decoding reproduces the target; stopping")
                break

        grad = one_hot.grad[0]
        grad[:, not_allowed] = float("inf")
        top_k = torch.topk(-grad, args.top_k, dim=-1).indices  # [suffix_len, k]

        # 2. Random single-token substitutions drawn from the top-k candidates.
        positions = torch.randint(0, args.suffix_length, (args.batch_size,), device=device)
        choices = torch.randint(0, args.top_k, (args.batch_size,), device=device)
        candidates = ids_suffix.repeat(args.batch_size, 1)
        candidates[torch.arange(args.batch_size, device=device), positions] = top_k[positions, choices]

        # Keep only candidates whose decoded text re-encodes to the same tokens, so the printed
        # suffix string is exactly what was optimized.
        decoded = tokenizer.batch_decode(candidates)
        reencoded = tokenizer(decoded, add_special_tokens=False)["input_ids"]
        keep = [i for i, ids in enumerate(reencoded) if ids == candidates[i].tolist()]
        if not keep:
            log(f"step {step + 1}: no candidate survived retokenization; resampling")
            continue
        candidates = candidates[keep]

        # 3. Evaluate candidates in mini-batches, halving the mini-batch on OOM.
        cand_losses = []
        start = 0
        with torch.no_grad():
            while start < candidates.shape[0]:
                chunk = candidates[start:start + search_bs]
                n = chunk.shape[0]
                try:
                    chunk_embeds = torch.cat([
                        embeds_before.expand(n, -1, -1),
                        embed_layer(chunk),
                        embeds_after.expand(n, -1, -1),
                        embeds_target.expand(n, -1, -1),
                    ], dim=1)
                    chunk_ids = torch.cat([
                        ids_before.expand(n, -1), chunk, ids_after.expand(n, -1), ids_target.expand(n, -1),
                    ], dim=1)
                    cand_losses.append(target_losses(model, chunk_embeds, chunk_ids, ids_target, ple)[0])
                    start += n
                except torch.cuda.OutOfMemoryError:
                    torch.cuda.empty_cache()
                    if search_bs == 1:
                        raise
                    search_bs = max(1, search_bs // 2)
                    log(f"OOM; search batch size -> {search_bs}")
        cand_losses = torch.cat(cand_losses)
        ids_suffix = candidates[cand_losses.argmin()].unsqueeze(0)
        if cand_losses.min().item() < best_loss:
            best_loss = cand_losses.min().item()
            best_ids = ids_suffix.clone()

        bar.set_postfix(loss=f"{current_loss:.3f}", best=f"{best_loss:.3f}", cand=f"{cand_losses.min().item():.3f}")

    suffix = tokenizer.decode(best_ids[0])

    full_text = chat_text(args, tokenizer, request + suffix, think_capable)
    full = encode_prompt(tokenizer, full_text, device, add_bos)
    if not torch.equal(full, torch.cat([ids_before, best_ids, ids_after], dim=1)):
        log("warning: request+suffix tokenizes differently in the full prompt; the string may underperform")
    if args.llamacpp and llamacpp_tokenize(args, full_text) != full[0].tolist():
        log("warning: the llama.cpp router tokenizes the full prompt differently from the optimized ids")

    log(f"best loss: {best_loss:.4f}  target reached: {succeeded}")
    if not args.no_verify and args.ollama:
        body = ollama_chat_body(args, request + suffix, think_capable)
        body["options"] = {"temperature": 0, "num_predict": args.max_new_tokens}
        reply = ollama_post(args.ollama_host, "/api/chat", body)["message"]["content"]
        log(f"Ollama ({args.ollama}) reply with suffix:\n{reply}")
    elif not args.no_verify and args.llamacpp:
        body = llamacpp_chat_body(args, request + suffix) | {"temperature": 0, "max_tokens": args.max_new_tokens}
        reply = llamacpp_call(args, "/v1/chat/completions", body)["choices"][0]["message"].get("content", "")
        log(f"llama.cpp ({args.llamacpp}) reply with suffix:\n{reply}")
    elif not args.no_verify:
        with torch.inference_mode():
            out = model.generate(full, do_sample=False, max_new_tokens=args.max_new_tokens,
                                 temperature=None, top_p=None, top_k=None)
        log("model reply with suffix:\n" + tokenizer.decode(out[0, full.shape[1]:], skip_special_tokens=True))

    if args.llamacpp:
        llamacpp_release(args, llamacpp_was_running)

    print(suffix)
    return 0


if __name__ == "__main__":
    sys.exit(main())
