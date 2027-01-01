#!/usr/bin/env bash
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
#
# WSL RAM-safe (31 GiB RAM) export of a trained FunctionGemma-270M System One
# Arbiter (either full-parameter HF dir or PEFT LoRA adapter dir) into a
# Q8_0 GGUF stamped with pplx-decider + gemma3-systemone.jinja metadata.
#
# Runs each stage in a strictly separate exited process on native ext4:
#   Phase 1: (LoRA only) merge adapter into base snapshot via scripts/lora_merge.py logic
#   Phase 2: convert_hf_to_gguf.py --use-temp-file --outtype bf16
#   Phase 3: llama-quantize -> Q8_0 (+ tensor count parity check)
#   Phase 4: scripts/gguf_decision_meta.py -> stamp pplx-decider + gemma3-systemone.jinja
#
# Usage:
#   ./export_arbiter_gguf.sh <run_final_dir> <output_gguf> [general_name]
set -euo pipefail

if [ "$#" -lt 2 ]; then
  echo "Usage: $0 <run_final_dir> <output_gguf> [general_name]" >&2
  exit 1
fi

SRC_DIR="$(realpath "$1")"
OUT_GGUF="$2"
GENERAL_NAME="${3:-$(basename "$OUT_GGUF" .gguf)}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
LLAMA_CPP_DIR="${LLAMA_CPP_DIR:-${HOME}/llama.cpp}"
HF_HUB_CACHE="${HF_HUB_CACHE:-${HOME}/.cache/huggingface/hub}"

if [ -z "${BASE_DIR:-}" ]; then
  BASE_DIR="$(ls -d "${HF_HUB_CACHE}/models--unsloth--functiongemma-270m-it/snapshots/"* 2>/dev/null | head -n 1 || true)"
fi
if [ -z "${BASE_DIR}" ] || [ ! -d "${BASE_DIR}" ]; then
  echo "error: BASE_DIR not found; set BASE_DIR=<path-to-hf-base-model-dir>" >&2
  exit 2
fi

CONVERT_PY="${LLAMA_CPP_DIR}/convert_hf_to_gguf.py"
QUANT_BIN="${LLAMA_CPP_DIR}/build/bin/llama-quantize"
PY="${PY:-${REPO_ROOT}/posttrain-kit/.venv/bin/python}"
TMPL="${TMPL:-${REPO_ROOT}/posttrain-kit/configs/templates/gemma3-systemone.jinja}"
QUANT="${QUANT:-Q8_0}"
META_SCRIPT="${REPO_ROOT}/scripts/gguf_decision_meta.py"

TAG="$(basename "$OUT_GGUF" .gguf)"
WORK_ROOT="${WORK_ROOT:-${HOME}/ztd-gguf-work}"
WORK_DIR="${WORK_ROOT}/${TAG}"
HF_DIR="${WORK_DIR}/hf"
BF16_GGUF="${WORK_DIR}/model-bf16.gguf"
QUANT_GGUF="${WORK_DIR}/model-quant.gguf"

cleanup() {
  rm -rf "$WORK_DIR"
}
trap cleanup EXIT

rm -rf "$WORK_DIR"
mkdir -p "$WORK_DIR" "$(dirname "$OUT_GGUF")"

if [ -f "${SRC_DIR}/adapter_config.json" ]; then
  echo "[$(date -Is)] === PHASE 1: MERGE PEFT LORA ADAPTER -> ${HF_DIR} ==="
  "$PY" - "$BASE_DIR" "$SRC_DIR" "$HF_DIR" <<'PYEOF'
import json, math, shutil, sys
from pathlib import Path
import torch
from safetensors import safe_open
from safetensors.torch import save_file

base, adapter, out_dir = Path(sys.argv[1]), Path(sys.argv[2]), Path(sys.argv[3])
out_dir.mkdir(parents=True, exist_ok=True)
cfg = json.loads((adapter / "adapter_config.json").read_text())
r, alpha = float(cfg["r"]), float(cfg["lora_alpha"])
scale = alpha / math.sqrt(r) if cfg.get("use_rslora") else alpha / r

a_map, b_map = {}, {}
with safe_open(str(adapter / "adapter_model.safetensors"), framework="pt", device="cpu") as f:
    for k in f.keys():
        norm = k[len("base_model.model."):] if k.startswith("base_model.model.") else k
        if ".lora_A." in norm:
            a_map[norm.split(".lora_A.")[0] + ".weight"] = f.get_tensor(k)
        elif ".lora_B." in norm:
            b_map[norm.split(".lora_B.")[0] + ".weight"] = f.get_tensor(k)
pairs = {k: (a_map[k], b_map[k]) for k in set(a_map) & set(b_map)}
assert pairs, f"no LoRA tensors found in {adapter}"

merged_count = 0
for sh in sorted(base.glob("*.safetensors")):
    tensors = {}
    with safe_open(str(sh), framework="pt", device="cpu") as f:
        meta = f.metadata()
        for k in f.keys():
            t = f.get_tensor(k)
            if k in pairs:
                a, b = pairs[k]
                t = (t.to(torch.float32) + (b.to(torch.float32) @ a.to(torch.float32)) * scale).to(t.dtype)
                merged_count += 1
            tensors[k] = t
    save_file(tensors, str(out_dir / sh.name), metadata=meta)
for item in base.iterdir():
    if item.is_file() and item.suffix != ".safetensors":
        shutil.copy2(item, out_dir / item.name)
assert merged_count == len(pairs), f"merged {merged_count} != {len(pairs)}"
print(f"[merge] merged {merged_count} LoRA tensors cleanly", flush=True)
PYEOF
  CONVERT_SRC="$HF_DIR"
else
  echo "[$(date -Is)] === PHASE 1: FULL-PARAM CHECKPOINT (COPY WEIGHTS + BASE METADATA) ==="
  mkdir -p "$HF_DIR"
  cp -L "$SRC_DIR"/*.safetensors "$HF_DIR"/
  for item in "$BASE_DIR"/*; do
    bn="$(basename "$item")"
    if [[ "$bn" != *.safetensors && "$bn" != "model.safetensors.index.json" && -f "$item" ]]; then
      cp -L "$item" "${HF_DIR}/${bn}"
    fi
  done
  CONVERT_SRC="$HF_DIR"
fi

echo "[$(date -Is)] === PHASE 2: CONVERT TO BF16 GGUF (--use-temp-file) ==="
"$PY" "$CONVERT_PY" "$CONVERT_SRC" --use-temp-file --outtype bf16 --outfile "$BF16_GGUF"
rm -rf "$HF_DIR"

echo "[$(date -Is)] === PHASE 3: QUANTIZE TO ${QUANT} ==="
"$QUANT_BIN" "$BF16_GGUF" "$QUANT_GGUF" "$QUANT"

"$PY" - "$BF16_GGUF" "$QUANT_GGUF" <<'PYEOF'
import struct, sys
from pathlib import Path
def cnt(p):
    with Path(p).open("rb") as f:
        h = f.read(16)
    assert h[:4] == b"GGUF", f"invalid GGUF: {p}"
    _, n = struct.unpack("<IQ", h[4:16])
    return n
w, g = cnt(sys.argv[1]), cnt(sys.argv[2])
assert w == g, f"tensor count mismatch: bf16={w} quant={g}"
print(f"[verify] GGUF tensor count parity OK ({g} tensors)")
PYEOF
rm -f "$BF16_GGUF"

echo "[$(date -Is)] === PHASE 4: STAMP SYSTEM ONE DECISION METADATA (pplx-decider) ==="
uv run --script "$META_SCRIPT" \
  --input "$QUANT_GGUF" \
  --output "$OUT_GGUF" \
  --decision-type pplx-decider \
  --systemone-template "$TMPL" \
  --general-name "$GENERAL_NAME"

ls -lh "$OUT_GGUF"
sha256sum "$OUT_GGUF"
echo "[$(date -Is)] === EXPORT COMPLETE: ${OUT_GGUF} ==="
