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

if [ "$#" -lt 2 ] || [ "$#" -gt 3 ]; then
  echo "Usage: $0 <run_final_dir> <output_gguf> [general_name]" >&2
  exit 2
fi

if [ ! -d "$1" ]; then
  echo "error: source directory not found: $1" >&2
  exit 2
fi
SRC_DIR="$(realpath "$1")"
OUT_GGUF="$2"

if [[ "$OUT_GGUF" != *.gguf ]]; then
  echo "error: output path must end in .gguf: ${OUT_GGUF}" >&2
  exit 2
fi

TAG="$(basename "$OUT_GGUF" .gguf)"
if [ -z "$TAG" ] || [ "$TAG" = "." ] || [ "$TAG" = ".." ] || [[ ! "$TAG" =~ ^[A-Za-z0-9._-]+$ ]]; then
  echo "error: invalid output model tag '${TAG}' derived from '${OUT_GGUF}' (must match ^[A-Za-z0-9._-]+$ and not be '.' or '..')" >&2
  exit 2
fi
GENERAL_NAME="${3:-$TAG}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
LLAMA_CPP_DIR="${LLAMA_CPP_DIR:-${HOME}/llama.cpp}"
HF_HUB_CACHE="${HF_HUB_CACHE:-${HOME}/.cache/huggingface/hub}"

if [ -z "${BASE_DIR:-}" ]; then
  shopt -s nullglob
  raw_snapshots=("${HF_HUB_CACHE}/models--unsloth--functiongemma-270m-it/snapshots/"*)
  shopt -u nullglob
  dir_snapshots=()
  for snap in "${raw_snapshots[@]}"; do
    if [ -d "$snap" ]; then
      dir_snapshots+=("$snap")
    fi
  done
  if [ "${#dir_snapshots[@]}" -eq 0 ]; then
    echo "error: BASE_DIR not found; set BASE_DIR=<path-to-hf-base-model-dir>" >&2
    exit 2
  elif [ "${#dir_snapshots[@]}" -gt 1 ]; then
    echo "error: multiple HF snapshots found (${#dir_snapshots[@]}); set BASE_DIR explicitly" >&2
    exit 2
  fi
  BASE_DIR="${dir_snapshots[0]}"
fi
if [ ! -d "${BASE_DIR}" ]; then
  echo "error: BASE_DIR not found: ${BASE_DIR}" >&2
  exit 2
fi

CONVERT_PY="${LLAMA_CPP_DIR}/convert_hf_to_gguf.py"
QUANT_BIN="${LLAMA_CPP_DIR}/build/bin/llama-quantize"
PY="${PY:-${REPO_ROOT}/posttrain-kit/.venv/bin/python}"
TMPL="${TMPL:-${REPO_ROOT}/posttrain-kit/configs/templates/gemma3-systemone.jinja}"
QUANT="${QUANT:-Q8_0}"
META_SCRIPT="${REPO_ROOT}/scripts/gguf_decision_meta.py"

if [ ! -f "$CONVERT_PY" ]; then
  echo "error: CONVERT_PY not found: ${CONVERT_PY}" >&2
  exit 2
fi
if [ ! -x "$QUANT_BIN" ]; then
  echo "error: QUANT_BIN not found or not executable: ${QUANT_BIN}" >&2
  exit 2
fi
if [ ! -x "$PY" ] && ! command -v "$PY" >/dev/null 2>&1; then
  echo "error: Python interpreter PY not found or not executable: ${PY}" >&2
  exit 2
fi
if [ ! -f "$TMPL" ]; then
  echo "error: System One template TMPL not found: ${TMPL}" >&2
  exit 2
fi
if [ ! -f "$META_SCRIPT" ]; then
  echo "error: META_SCRIPT not found: ${META_SCRIPT}" >&2
  exit 2
fi
if [ -f "${SRC_DIR}/adapter_config.json" ] && [ ! -f "${SRC_DIR}/adapter_model.safetensors" ]; then
  echo "error: adapter_model.safetensors not found in ${SRC_DIR}" >&2
  exit 2
fi

WORK_ROOT="${WORK_ROOT:-${HOME}/ztd-gguf-work}"
mkdir -p "$WORK_ROOT" "$(dirname "$OUT_GGUF")"
WORK_ROOT_REAL="$(cd "$WORK_ROOT" && pwd -P)"
WORK_DIR=""

cleanup() {
  if [ -n "${WORK_DIR:-}" ] && [ -d "$WORK_DIR" ]; then
    local real_root real_work
    real_root="$(cd "$WORK_ROOT" 2>/dev/null && pwd -P)" || return 0
    real_work="$(cd "$WORK_DIR" 2>/dev/null && pwd -P)" || return 0
    if [ -n "$real_root" ] && [ -n "$real_work" ] && [ "$real_work" != "$real_root" ] && [[ "$real_work" == "${real_root}/"* ]]; then
      rm -rf -- "$real_work"
    fi
  fi
}
trap cleanup EXIT

WORK_DIR="$(mktemp -d "${WORK_ROOT_REAL}/${TAG}.XXXXXX")"
HF_DIR="${WORK_DIR}/hf"
BF16_GGUF="${WORK_DIR}/model-bf16.gguf"
QUANT_GGUF="${WORK_DIR}/model-quant.gguf"

if [ -f "${SRC_DIR}/adapter_config.json" ]; then
  echo "[$(date -Is)] === PHASE 1: MERGE PEFT LORA ADAPTER -> ${HF_DIR} ===" >&2
  "$PY" - "$BASE_DIR" "$SRC_DIR" "$HF_DIR" <<'PYEOF'
import json
import math
import shutil
import sys
from pathlib import Path
import torch
from safetensors import safe_open
from safetensors.torch import save_file

base, adapter, out_dir = Path(sys.argv[1]), Path(sys.argv[2]), Path(sys.argv[3])
out_dir.mkdir(parents=True, exist_ok=True)
cfg = json.loads((adapter / "adapter_config.json").read_text(encoding="utf-8"))
if not isinstance(cfg, dict):
    raise SystemExit(f"error: adapter_config.json in {adapter} must be a JSON object")
r, alpha = float(cfg["r"]), float(cfg["lora_alpha"])
if not math.isfinite(r) or r <= 0.0 or not math.isfinite(alpha):
    raise SystemExit(f"error: invalid LoRA parameters r={r!r}, lora_alpha={alpha!r}")
scale = alpha / math.sqrt(r) if cfg.get("use_rslora") else alpha / r

a_map, b_map = {}, {}
unexpected_keys = []
with safe_open(str(adapter / "adapter_model.safetensors"), framework="pt", device="cpu") as f:
    for k in f.keys():
        norm = k[len("base_model.model."):] if k.startswith("base_model.model.") else k
        if ".lora_A." in norm:
            a_map[norm.split(".lora_A.")[0] + ".weight"] = f.get_tensor(k)
        elif ".lora_B." in norm:
            b_map[norm.split(".lora_B.")[0] + ".weight"] = f.get_tensor(k)
        else:
            unexpected_keys.append(k)
if unexpected_keys:
    raise SystemExit(f"error: unexpected non-LoRA adapter keys in {adapter}: {unexpected_keys[:5]}")
unmatched = set(a_map) ^ set(b_map)
if unmatched:
    raise SystemExit(f"error: unmatched LoRA A/B keys in {adapter}: {sorted(unmatched)[:5]}")
pairs = {k: (a_map[k], b_map[k]) for k in set(a_map) & set(b_map)}
if not pairs:
    raise SystemExit(f"error: no LoRA tensors found in {adapter}")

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
if merged_count != len(pairs):
    raise SystemExit(f"error: merged {merged_count} != {len(pairs)}")
print(f"[merge] merged {merged_count} LoRA tensors cleanly", file=sys.stderr, flush=True)
PYEOF
  CONVERT_SRC="$HF_DIR"
else
  echo "[$(date -Is)] === PHASE 1: FULL-PARAM CHECKPOINT (COPY WEIGHTS + BASE METADATA) ===" >&2
  shopt -s nullglob
  src_shards=("${SRC_DIR}"/*.safetensors)
  shopt -u nullglob
  if [ "${#src_shards[@]}" -eq 0 ]; then
    echo "error: no .safetensors files found in ${SRC_DIR}" >&2
    exit 2
  fi
  mkdir -p "$HF_DIR"
  cp -L "${src_shards[@]}" "$HF_DIR"/
  shopt -s nullglob
  base_items=("${BASE_DIR}"/*)
  shopt -u nullglob
  for item in "${base_items[@]}"; do
    bn="$(basename "$item")"
    if [[ "$bn" != *.safetensors && "$bn" != "model.safetensors.index.json" && -f "$item" ]]; then
      cp -L "$item" "${HF_DIR}/${bn}"
    fi
  done
  CONVERT_SRC="$HF_DIR"
fi

echo "[$(date -Is)] === PHASE 2: CONVERT TO BF16 GGUF (--use-temp-file) ===" >&2
"$PY" "$CONVERT_PY" "$CONVERT_SRC" --use-temp-file --outtype bf16 --outfile "$BF16_GGUF"
rm -rf -- "$HF_DIR"

echo "[$(date -Is)] === PHASE 3: QUANTIZE TO ${QUANT} ===" >&2
"$QUANT_BIN" "$BF16_GGUF" "$QUANT_GGUF" "$QUANT"

"$PY" - "$BF16_GGUF" "$QUANT_GGUF" <<'PYEOF'
import struct
import sys
from pathlib import Path

def cnt(p: str) -> int:
    with Path(p).open("rb") as f:
        h = f.read(16)
    if len(h) != 16 or h[:4] != b"GGUF":
        raise SystemExit(f"error: invalid GGUF header: {p}")
    version, n = struct.unpack("<IQ", h[4:16])
    if version not in (2, 3):
        raise SystemExit(f"error: unsupported GGUF version {version} in {p}")
    return int(n)

w, g = cnt(sys.argv[1]), cnt(sys.argv[2])
if w != g:
    raise SystemExit(f"error: tensor count mismatch: bf16={w} quant={g}")
print(f"[verify] GGUF tensor count parity OK ({g} tensors)", file=sys.stderr, flush=True)
PYEOF
rm -f -- "$BF16_GGUF"

echo "[$(date -Is)] === PHASE 4: STAMP SYSTEM ONE DECISION METADATA (pplx-decider) ===" >&2
uv run --script "$META_SCRIPT" \
  --input "$QUANT_GGUF" \
  --output "$OUT_GGUF" \
  --decision-type pplx-decider \
  --systemone-template "$TMPL" \
  --general-name "$GENERAL_NAME"

ls -lh "$OUT_GGUF" >&2
sha256sum "$OUT_GGUF" >&2
echo "[$(date -Is)] === EXPORT COMPLETE: ${OUT_GGUF} ===" >&2
