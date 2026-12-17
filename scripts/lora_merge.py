#!/usr/bin/env -S uv run --script
# /// script
# requires-python = "==3.12.*"
# dependencies = [
#   "safetensors>=0.4",
#   "torch>=2.4",
#   "torch==2.10.*; sys_platform == 'linux' and platform_machine == 'x86_64'",
#   "transformers>=5.24",
#   "gguf>=0.10",
#   "sentencepiece>=0.2",
# ]
# [tool.uv]
# python-preference = "only-managed"
# [tool.uv.sources]
# torch = { index = "pytorch-cu128", marker = "sys_platform == 'win32'" }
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
"""Build one quantized GGUF of a ztd training job from a Hugging Face checkpoint.

`ztd eval jobs` runs this for a --base-weights job, once for the m0 baseline (no
--adapter) and once per trained cell, so the baseline and every trial come out of
the same chain and differ only by the adapter:

1. With --adapter, copy --base-weights tensor by tensor into --work-dir, replacing each
   adapted weight W with W + alpha/r * B @ A (alpha/sqrt(r) for rsLoRA). Every other
   tensor is copied unchanged, so the merged checkpoint holds exactly the base's tensors.
2. Convert the checkpoint to a bf16 GGUF with llama.cpp's convert_hf_to_gguf.py.
3. Quantize it to --quantization with llama-quantize, check that the quantized file
   holds every tensor of the bf16 one, and move it to --output.

--work-dir is this build's scratch directory: it is emptied first and removed after.

    uv run scripts/lora_merge.py --base-weights /models/gemma-4-E4B-it \\
        --convert-script ~/llama.cpp/convert_hf_to_gguf.py \\
        --quantize-bin ~/llama.cpp/build/bin/llama-quantize --quantization Q4_K_M \\
        --adapter ./lora/e1-r16/adapter --work-dir ./lora/e1-r16/merge-work \\
        --output ~/models/gemma4-e4b-job-e1-r16.gguf
"""

from __future__ import annotations

import argparse
from collections.abc import Sequence
import gc
import json
import math
import os
import shlex
import shutil
import struct
import subprocess
import sys
import time
from pathlib import Path

MAX_SAFETENSORS_HEADER_BYTES = 100 * 1024 * 1024


def gguf_tensor_count(path: Path) -> int:
    with path.open("rb") as f:
        header = f.read(16)
    if len(header) < 16 or header[:4] != b"GGUF":
        raise SystemExit(f"{path}: invalid GGUF header")
    version, count = struct.unpack("<IQ", header[4:16])
    if version not in (2, 3):
        raise SystemExit(f"{path}: unsupported GGUF version {version}")
    return int(count)


def log(msg: str) -> None:
    print(f"[lora_merge] {msg}", file=sys.stderr, flush=True)


def parse_args(argv: Sequence[str] | None = None) -> argparse.Namespace:
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("--base-weights", type=Path, required=True, help="Hugging Face checkpoint directory of the base model")
    p.add_argument("--adapter", type=Path, help="PEFT adapter directory to merge; omit for the m0 baseline")
    p.add_argument("--soup", action="append", default=[], metavar="WEIGHT=ADAPTER_DIR", help="Weighted LoRA adapter soup term (repeatable, e.g. --soup 1.0=./main --soup 0.85=./lite36); mutually exclusive with --adapter")
    p.add_argument("--convert-script", type=Path, required=True, help="llama.cpp convert_hf_to_gguf.py")
    p.add_argument("--quantize-bin", type=Path, required=True, help="llama.cpp llama-quantize executable")
    p.add_argument("--quantization", required=True, help="llama-quantize type, for example Q4_K_M")
    p.add_argument("--imatrix", type=Path, help="optional importance matrix GGUF passed to llama-quantize --imatrix")
    p.add_argument("--token-embedding-type", help="optional llama-quantize --token-embedding-type (for example q6_k)")
    p.add_argument("--tensor-type", action="append", default=[], help="optional llama-quantize --tensor-type override (repeatable)")
    p.add_argument("--work-dir", type=Path, required=True, help="scratch directory for this build")
    p.add_argument("--output", type=Path, required=True, help="quantized GGUF to write")
    p.add_argument("--save-merged-hf", type=Path, help="optional directory to move the merged Hugging Face checkpoint into (for chaining Stage 2 SMPO)")
    return p.parse_args(argv)


def safetensors_names(checkpoint: Path) -> set[str]:
    """Tensor names in a checkpoint's safetensors shards, read from their headers."""
    names: set[str] = set()
    for shard in sorted(checkpoint.glob("*.safetensors")):
        with shard.open("rb") as f:
            raw_len = f.read(8)
            if len(raw_len) < 8:
                raise SystemExit(f"{shard}: truncated safetensors header length")
            (size,) = struct.unpack("<Q", raw_len)
            if size == 0 or size > MAX_SAFETENSORS_HEADER_BYTES:
                raise SystemExit(f"{shard}: invalid safetensors header size {size}")
            raw_header = f.read(size)
            if len(raw_header) != size:
                raise SystemExit(f"{shard}: truncated safetensors header")
            header = json.loads(raw_header)
        names.update(k for k in header if k != "__metadata__")
    return names


def parse_soup_specs(specs: list[str]) -> list[tuple[float, Path]]:
    terms: list[tuple[float, Path]] = []
    for raw in specs:
        if "=" not in raw:
            raise SystemExit(f"--soup {raw!r} must have form WEIGHT=ADAPTER_DIR")
        weight_str, path_str = raw.split("=", 1)
        try:
            weight = float(weight_str.strip())
        except ValueError as exc:
            raise SystemExit(f"--soup {raw!r}: invalid weight {weight_str!r}") from exc
        if not math.isfinite(weight):
            raise SystemExit(f"--soup {raw!r}: weight must be finite")
        adapter_dir = Path(path_str.strip()).resolve()
        if not (adapter_dir / "adapter_config.json").is_file():
            raise SystemExit(f"--soup adapter {adapter_dir} holds no adapter_config.json")
        terms.append((weight, adapter_dir))
    return terms


def validate_safe_rmtree_target(target: Path, protected: Sequence[Path], label: str) -> Path:
    """Refuse to delete filesystem roots, home, cwd, or any path overlapping inputs (INV-PY-FS-03)."""
    resolved = target.resolve()
    forbidden = [Path(resolved.anchor).resolve(), Path.home().resolve(), Path.cwd().resolve()]
    if resolved in forbidden:
        raise SystemExit(f"{label} {resolved} cannot be a root, home, or current working directory")
    for p in protected:
        p_res = p.resolve()
        if resolved == p_res or resolved.is_relative_to(p_res) or p_res.is_relative_to(resolved):
            raise SystemExit(f"{label} {resolved} overlaps protected path {p_res}")
    return resolved


def load_adapter_pairs(adapter: Path) -> tuple[float, dict[str, tuple[object, object]]]:
    from safetensors.torch import load_file

    config = json.loads((adapter / "adapter_config.json").read_text(encoding="utf-8"))
    unsupported = {k: config.get(k) for k in ("use_dora", "fan_in_fan_out", "modules_to_save") if config.get(k)}
    if config.get("peft_type") != "LORA" or config.get("bias", "none") != "none" or unsupported:
        raise SystemExit(f"{adapter}: only plain LoRA adapters merge (peft_type={config.get('peft_type')}, bias={config.get('bias')}, {unsupported})")
    rank, alpha = int(config["r"]), float(config["lora_alpha"])
    if rank <= 0 or not math.isfinite(alpha):
        raise SystemExit(f"{adapter}: invalid LoRA rank={rank} or alpha={alpha}")
    scale = alpha / math.sqrt(rank) if config.get("use_rslora") else alpha / rank
    if config.get("rank_pattern") or config.get("alpha_pattern"):
        raise SystemExit(f"{adapter}: per-module rank or alpha patterns are not supported")

    weights_path = adapter / "adapter_model.safetensors"
    if not weights_path.is_file():
        raise SystemExit(f"{adapter}: missing adapter_model.safetensors")
    lora = load_file(weights_path)
    prefix = "base_model.model."
    pairs: dict[str, tuple[object, object]] = {}
    for key in lora:
        if not (key.startswith(prefix) and key.endswith(".lora_A.weight")):
            if not key.endswith(".lora_B.weight"):
                raise SystemExit(f"{adapter}: unexpected adapter tensor {key}")
            continue
        module = key[len(prefix):-len(".lora_A.weight")]
        b_key = f"{prefix}{module}.lora_B.weight"
        if b_key not in lora:
            raise SystemExit(f"{adapter}: {key} has no lora_B")
        pairs[module + ".weight"] = (lora[key], lora[b_key])
    if not pairs:
        raise SystemExit(f"{adapter}: no LoRA weights")
    return scale, pairs


def merge_adapters(base: Path, terms: list[tuple[float, Path]], merged: Path) -> None:
    """Write base with every adapted weight W replaced by W + sum_i weight_i * scale_i * B_i @ A_i.

    The merge reads tensors, not a model: every tensor the adapters do not touch is
    copied byte for byte, so nothing the training framework does not instantiate (for
    example the unused K/V projections of KV-shared layers) is dropped.
    """
    import torch
    from safetensors import safe_open
    from safetensors.torch import save_file

    t0 = time.monotonic()
    loaded: list[tuple[float, float, Path, dict[str, tuple[torch.Tensor, torch.Tensor]]]] = []
    all_adapted: set[str] = set()
    for weight, adapter in terms:
        scale, pairs = load_adapter_pairs(adapter)
        loaded.append((weight, scale, adapter, pairs))
        all_adapted.update(pairs)

    merged.mkdir(parents=True)
    shards = sorted(base.glob("*.safetensors"))
    remaining = set(all_adapted)
    for shard in shards:
        tensors = {}
        with safe_open(shard, "pt") as f:
            metadata = f.metadata()
            for name in f.keys():
                tensor = f.get_tensor(name)
                if name in all_adapted:
                    acc = tensor.to(torch.float32)
                    for weight, scale, _adapter, pairs in loaded:
                        if name not in pairs:
                            continue
                        a, b = pairs[name]
                        delta = (b.to(torch.float32) @ a.to(torch.float32)) * (scale * weight)
                        if delta.shape != tensor.shape:
                            raise SystemExit(f"{name}: delta {tuple(delta.shape)} does not fit weight {tuple(tensor.shape)}")
                        acc = acc + delta
                    tensor = acc.to(tensor.dtype)
                    remaining.discard(name)
                tensors[name] = tensor
        save_file(tensors, merged / shard.name, metadata=metadata)
        del tensors
    if remaining:
        raise SystemExit(f"adapters: {len(remaining)} adapted weights are not in {base} (first: {sorted(remaining)[:3]})")
    for item in base.iterdir():
        if item.is_file() and item.suffix != ".safetensors":
            shutil.copy2(item, merged / item.name)
    base_names, merged_names = safetensors_names(base), safetensors_names(merged)
    if base_names != merged_names:
        raise SystemExit(f"merged checkpoint tensor names differ from {base}")
    desc = ", ".join(f"{w:g}*{p.name}" for w, p in terms)
    log(f"merged {len(all_adapted)} adapted weights ({desc}) into a copy of {len(merged_names)} tensors ({time.monotonic() - t0:.0f}s)")


def run(argv: list[str]) -> None:
    log("running " + shlex.join(argv))
    subprocess.run(argv, check=True)


def main(argv: Sequence[str] | None = None) -> int:
    args = parse_args(argv)
    base = args.base_weights.resolve()
    if not (base / "config.json").is_file():
        raise SystemExit(f"--base-weights {base} holds no config.json")
    if not args.convert_script.is_file():
        raise SystemExit(f"--convert-script {args.convert_script} does not exist")
    if not args.quantize_bin.is_file():
        raise SystemExit(f"--quantize-bin {args.quantize_bin} does not exist")
    if args.adapter is not None and args.soup:
        raise SystemExit("--adapter and --soup are mutually exclusive")
    if args.adapter is not None and not (args.adapter / "adapter_config.json").is_file():
        raise SystemExit(f"--adapter {args.adapter} holds no adapter_config.json")
    soup_terms = parse_soup_specs(args.soup) if args.soup else ([(1.0, args.adapter.resolve())] if args.adapter is not None else [])
    if args.imatrix is not None and not args.imatrix.is_file():
        raise SystemExit(f"--imatrix {args.imatrix} does not exist")

    protected = [base, *(p for _, p in soup_terms)]
    work_dir = validate_safe_rmtree_target(args.work_dir, protected, "--work-dir")
    dest_hf: Path | None = None
    if args.save_merged_hf is not None and soup_terms:
        dest_hf = validate_safe_rmtree_target(args.save_merged_hf, [*protected, work_dir], "--save-merged-hf")

    if work_dir.exists():
        shutil.rmtree(work_dir)
    work_dir.mkdir(parents=True)

    try:
        source = base
        if soup_terms:
            source = work_dir / "hf"
            merge_adapters(base, soup_terms, source)
            gc.collect()

        bf16 = work_dir / "model-bf16.gguf"
        convert_cmd = [sys.executable, str(args.convert_script), str(source), "--no-lazy", "--outtype", "bf16", "--outfile", str(bf16)]
        for attempt in range(1, 4):
            try:
                run(convert_cmd)
                break
            except subprocess.CalledProcessError as exc:
                if bf16.exists():
                    bf16.unlink()
                if attempt == 3:
                    raise SystemExit(f"convert_hf_to_gguf failed after 3 attempts (exit {exc.returncode})") from exc
                log(f"convert_hf_to_gguf attempt {attempt}/3 failed; retrying")
                time.sleep(2)
        quantized = work_dir / "model-quantized.gguf"
        quant_cmd = [str(args.quantize_bin)]
        if args.imatrix is not None:
            quant_cmd.extend(["--imatrix", str(args.imatrix.resolve())])
        if args.token_embedding_type:
            quant_cmd.extend(["--token-embedding-type", args.token_embedding_type])
        for tt in args.tensor_type:
            quant_cmd.extend(["--tensor-type", tt])
        quant_cmd.extend([str(bf16), str(quantized), args.quantization])
        try:
            run(quant_cmd)
        except subprocess.CalledProcessError as exc:
            raise SystemExit(f"llama-quantize failed (exit {exc.returncode})") from exc

        want, got = gguf_tensor_count(bf16), gguf_tensor_count(quantized)
        if want != got:
            raise SystemExit(f"{quantized} holds {got} tensors, {bf16} holds {want}")
        args.output.parent.mkdir(parents=True, exist_ok=True)
        try:
            os.replace(quantized, args.output)
        except OSError:
            shutil.move(str(quantized), str(args.output))
        if dest_hf is not None:
            if dest_hf.exists():
                shutil.rmtree(dest_hf)
            dest_hf.parent.mkdir(parents=True, exist_ok=True)
            shutil.move(str(source), str(dest_hf))
            log(f"saved merged HF checkpoint to {dest_hf}")
        log(f"wrote {args.output} ({got} tensors, {args.quantization})")
        return 0
    finally:
        if work_dir.exists():
            shutil.rmtree(work_dir)


if __name__ == "__main__":
    raise SystemExit(main())
