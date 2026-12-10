#!/usr/bin/env -S uv run --script
# /// script
# requires-python = "==3.12.*"
# dependencies = [
#   "torch>=2.4",
#   "torch==2.10.*; sys_platform == 'linux' and platform_machine == 'x86_64'",
#   "transformers>=5.24",
#   "gguf>=0.10",
#   "sentencepiece",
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
import gc
import json
import math
import shutil
import struct
import subprocess
import sys
import time
from pathlib import Path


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


def parse_args() -> argparse.Namespace:
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("--base-weights", type=Path, required=True, help="Hugging Face checkpoint directory of the base model")
    p.add_argument("--adapter", type=Path, help="PEFT adapter directory to merge; omit for the m0 baseline")
    p.add_argument("--convert-script", type=Path, required=True, help="llama.cpp convert_hf_to_gguf.py")
    p.add_argument("--quantize-bin", type=Path, required=True, help="llama.cpp llama-quantize executable")
    p.add_argument("--quantization", required=True, help="llama-quantize type, for example Q4_K_M")
    p.add_argument("--work-dir", type=Path, required=True, help="scratch directory for this build")
    p.add_argument("--output", type=Path, required=True, help="quantized GGUF to write")
    p.add_argument("--save-merged-hf", type=Path, help="optional directory to move the merged Hugging Face checkpoint into (for chaining Stage 2 SMPO)")
    return p.parse_args()


def safetensors_names(checkpoint: Path) -> set[str]:
    """Tensor names in a checkpoint's safetensors shards, read from their headers."""
    names: set[str] = set()
    for shard in sorted(checkpoint.glob("*.safetensors")):
        with shard.open("rb") as f:
            (size,) = struct.unpack("<Q", f.read(8))
            header = json.loads(f.read(size))
        names.update(k for k in header if k != "__metadata__")
    return names


def merge_adapter(base: Path, adapter: Path, merged: Path) -> None:
    """Write base with every adapted weight W replaced by W + scale * B @ A.

    The merge reads tensors, not a model: every tensor the adapter does not touch is
    copied byte for byte, so nothing the training framework does not instantiate (for
    example the unused K/V projections of KV-shared layers) is dropped.
    """
    import torch
    from safetensors import safe_open
    from safetensors.torch import load_file, save_file

    t0 = time.monotonic()
    config = json.loads((adapter / "adapter_config.json").read_text(encoding="utf-8"))
    unsupported = {k: config.get(k) for k in ("use_dora", "fan_in_fan_out", "modules_to_save") if config.get(k)}
    if config.get("peft_type") != "LORA" or config.get("bias", "none") != "none" or unsupported:
        raise SystemExit(f"{adapter}: only plain LoRA adapters merge (peft_type={config.get('peft_type')}, bias={config.get('bias')}, {unsupported})")
    rank, alpha = int(config["r"]), float(config["lora_alpha"])
    scale = alpha / math.sqrt(rank) if config.get("use_rslora") else alpha / rank
    if config.get("rank_pattern") or config.get("alpha_pattern"):
        raise SystemExit(f"{adapter}: per-module rank or alpha patterns are not supported")

    lora = load_file(adapter / "adapter_model.safetensors")
    prefix = "base_model.model."
    pairs: dict[str, tuple[torch.Tensor, torch.Tensor]] = {}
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

    merged.mkdir(parents=True)
    shards = sorted(base.glob("*.safetensors"))
    remaining = set(pairs)
    for shard in shards:
        tensors = {}
        with safe_open(shard, "pt") as f:
            metadata = f.metadata()
            for name in f.keys():
                tensor = f.get_tensor(name)
                if name in pairs:
                    a, b = pairs[name]
                    delta = (b.to(torch.float32) @ a.to(torch.float32)) * scale
                    if delta.shape != tensor.shape:
                        raise SystemExit(f"{name}: delta {tuple(delta.shape)} does not fit weight {tuple(tensor.shape)}")
                    tensor = (tensor.to(torch.float32) + delta).to(tensor.dtype)
                    remaining.discard(name)
                tensors[name] = tensor
        save_file(tensors, merged / shard.name, metadata=metadata)
        del tensors
    if remaining:
        raise SystemExit(f"{adapter}: {len(remaining)} adapted weights are not in {base} (first: {sorted(remaining)[:3]})")
    for item in base.iterdir():
        if item.is_file() and item.suffix != ".safetensors":
            shutil.copy2(item, merged / item.name)
    base_names, merged_names = safetensors_names(base), safetensors_names(merged)
    if base_names != merged_names:
        raise SystemExit(f"merged checkpoint tensor names differ from {base}")
    log(f"merged {len(pairs)} adapted weights (scale {scale:g}) into a copy of {len(merged_names)} tensors ({time.monotonic() - t0:.0f}s)")


def run(argv: list[str]) -> None:
    log("running " + " ".join(argv))
    subprocess.run(argv, check=True)


def main() -> int:
    args = parse_args()
    base = args.base_weights.resolve()
    if not (base / "config.json").is_file():
        raise SystemExit(f"--base-weights {base} holds no config.json")
    if args.adapter is not None and not (args.adapter / "adapter_config.json").is_file():
        raise SystemExit(f"--adapter {args.adapter} holds no adapter_config.json")
    if args.work_dir.exists():
        shutil.rmtree(args.work_dir)
    args.work_dir.mkdir(parents=True)

    source = base
    if args.adapter is not None:
        source = args.work_dir / "hf"
        merge_adapter(base, args.adapter.resolve(), source)
        gc.collect()

    bf16 = args.work_dir / "model-bf16.gguf"
    convert_cmd = [sys.executable, str(args.convert_script), str(source), "--outtype", "bf16", "--outfile", str(bf16)]
    for attempt in range(1, 4):
        try:
            run(convert_cmd)
            break
        except subprocess.CalledProcessError:
            if bf16.exists():
                bf16.unlink()
            if attempt == 3:
                raise
            log(f"convert_hf_to_gguf attempt {attempt}/3 failed; retrying")
            time.sleep(2)
    quantized = args.work_dir / "model-quantized.gguf"
    run([str(args.quantize_bin), str(bf16), str(quantized), args.quantization])

    want, got = gguf_tensor_count(bf16), gguf_tensor_count(quantized)
    if want != got:
        raise SystemExit(f"{quantized} holds {got} tensors, {bf16} holds {want}")
    args.output.parent.mkdir(parents=True, exist_ok=True)
    shutil.move(str(quantized), str(args.output))
    if args.save_merged_hf is not None and args.adapter is not None:
        dest_hf = args.save_merged_hf.resolve()
        if dest_hf.exists():
            shutil.rmtree(dest_hf)
        dest_hf.parent.mkdir(parents=True, exist_ok=True)
        shutil.move(str(source), str(dest_hf))
        log(f"saved merged HF checkpoint to {dest_hf}")
    shutil.rmtree(args.work_dir)
    log(f"wrote {args.output} ({got} tensors, {args.quantization})")
    return 0


if __name__ == "__main__":
    sys.exit(main())
