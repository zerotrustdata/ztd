#!/usr/bin/env -S uv run --script
# /// script
# requires-python = "==3.12.*"
# dependencies = [
#   "gguf>=0.10",
#   "numpy>=1.26",
# ]
# [tool.uv]
# python-preference = "only-managed"
# ///
# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Losslessly inject System One decision metadata into a GGUF checkpoint.

Copies every tensor byte-for-byte from --input to --output (writing atomically via
a sibling temporary file) while adding or updating:
  - <arch>.decision.type (e.g. "pplx-decider")
  - tokenizer.chat_template.systemone (from --systemone-template)
  - <arch>.decision.temperature.<bucket> (repeatable --decision-temp KEY=FLOAT)
  - optional general.name (from --general-name)

All existing KV metadata keys (including tokenizer.chat_template) are preserved.
"""

from __future__ import annotations

import argparse
from collections.abc import Sequence
from dataclasses import dataclass
import math
import os
from pathlib import Path
import struct
import sys
from typing import Any

SUPPORTED_DECISION_TYPES = frozenset({"pplx-decider", "openjev", "lev", "nimble", "granite-switch"})


@dataclass(frozen=True)
class MetaEntry:
    value_type: Any
    value: Any
    sub_type: Any = None


def parse_decision_temp(spec: str) -> tuple[str, float]:
    """Parse a KEY=FLOAT temperature specification such as 'noul.2=1.15'."""
    if "=" not in spec:
        raise ValueError(f"--decision-temp {spec!r} must have form KEY=FLOAT")
    key, raw = spec.split("=", 1)
    key = key.strip()
    if not key or any(c.isspace() for c in key):
        raise ValueError(f"--decision-temp key {key!r} must be non-empty without whitespace")
    try:
        val = float(raw.strip())
    except ValueError as exc:
        raise ValueError(f"--decision-temp {spec!r}: invalid float {raw!r}") from exc
    if not math.isfinite(val) or val <= 0.0:
        raise ValueError(f"--decision-temp {spec!r}: temperature must be finite and > 0")
    return key, val


def gguf_tensor_count(path: Path) -> int:
    """Read the tensor count directly from a GGUF binary header."""
    with path.open("rb") as fh:
        header = fh.read(16)
    if len(header) < 16 or header[:4] != b"GGUF":
        raise ValueError(f"{path}: invalid GGUF header")
    version, count = struct.unpack("<IQ", header[4:16])
    if version not in (2, 3):
        raise ValueError(f"{path}: unsupported GGUF version {version}")
    return int(count)


def parse_args(argv: Sequence[str] | None = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--input", type=Path, required=True, help="Source GGUF file")
    parser.add_argument("--output", type=Path, required=True, help="Destination GGUF file (written atomically)")
    parser.add_argument(
        "--decision-type",
        required=True,
        choices=sorted(SUPPORTED_DECISION_TYPES),
        help="System One decision type metadata value (e.g. pplx-decider)",
    )
    parser.add_argument(
        "--systemone-template",
        type=Path,
        required=True,
        help="Path to the Jinja file written into tokenizer.chat_template.systemone",
    )
    parser.add_argument(
        "--decision-temp",
        action="append",
        default=[],
        metavar="BUCKET=FLOAT",
        help="Calibrated softmax temperature (repeatable, e.g. --decision-temp noul.2=1.15)",
    )
    parser.add_argument("--general-name", default="", help="Optional replacement general.name metadata value")
    return parser.parse_args(argv)


def inject_decision_metadata(
    src: Path,
    dst: Path,
    decision_type: str,
    template_text: str,
    temps: dict[str, float],
    general_name: str = "",
) -> dict[str, Any]:
    """Copy src to dst with System One decision metadata injected."""
    import gguf

    if not src.is_file():
        raise FileNotFoundError(f"source GGUF not found: {src}")
    if decision_type not in SUPPORTED_DECISION_TYPES:
        raise ValueError(f"unsupported decision type: {decision_type!r}")
    if not template_text.strip():
        raise ValueError("systemone template text is empty")

    src_resolved = src.resolve()
    dst_resolved = dst.resolve()
    dst_resolved.parent.mkdir(parents=True, exist_ok=True)
    tmp_path = dst_resolved.with_name(f".{dst_resolved.name}.tmp.{os.getpid()}")

    reader = gguf.GGUFReader(str(src_resolved), "r")
    arch_field = reader.get_field(gguf.Keys.General.ARCHITECTURE)
    if arch_field is None:
        raise ValueError(f"{src}: missing general.architecture metadata")
    arch = str(arch_field.contents()).strip()
    if not arch:
        raise ValueError(f"{src}: empty general.architecture metadata")

    overrides: dict[str, MetaEntry] = {
        f"{arch}.decision.type": MetaEntry(gguf.GGUFValueType.STRING, decision_type),
        "tokenizer.chat_template.systemone": MetaEntry(gguf.GGUFValueType.STRING, template_text),
    }
    if general_name.strip():
        overrides[gguf.Keys.General.NAME] = MetaEntry(gguf.GGUFValueType.STRING, general_name.strip())
    for bucket, val in sorted(temps.items()):
        overrides[f"{arch}.decision.temperature.{bucket}"] = MetaEntry(gguf.GGUFValueType.FLOAT32, float(val))

    try:
        writer = gguf.GGUFWriter(str(tmp_path), arch=arch, endianess=reader.endianess)
        pending = dict(overrides)
        for field in reader.fields.values():
            if field.name == gguf.Keys.General.ARCHITECTURE or field.name.startswith("GGUF."):
                continue
            val_type = field.types[0]
            sub_type = field.types[-1] if val_type == gguf.GGUFValueType.ARRAY else None
            if field.name in pending:
                entry = pending.pop(field.name)
                writer.add_key_value(field.name, entry.value, entry.value_type, sub_type=entry.sub_type)
            else:
                contents = field.contents()
                if contents is not None:
                    writer.add_key_value(field.name, contents, val_type, sub_type=sub_type)

        for key, entry in pending.items():
            writer.add_key_value(key, entry.value, entry.value_type, sub_type=entry.sub_type)

        for tensor in reader.tensors:
            writer.add_tensor_info(tensor.name, tensor.data.shape, tensor.data.dtype, tensor.data.nbytes, tensor.tensor_type)

        writer.write_header_to_file()
        writer.write_kv_data_to_file()
        writer.write_ti_data_to_file()
        for tensor in reader.tensors:
            writer.write_tensor_data(tensor.data, tensor_endianess=reader.endianess)
        writer.close()

        in_count = gguf_tensor_count(src_resolved)
        out_count = gguf_tensor_count(tmp_path)
        if in_count != out_count:
            raise RuntimeError(f"tensor count mismatch after metadata copy: input={in_count} output={out_count}")
        os.replace(tmp_path, dst_resolved)
    except Exception:
        if tmp_path.exists():
            tmp_path.unlink()
        raise

    return {
        "input": str(src_resolved),
        "output": str(dst_resolved),
        "architecture": arch,
        "decision_type": decision_type,
        "tensors": out_count,
        "temperatures": dict(sorted(temps.items())),
    }


def main(argv: Sequence[str] | None = None) -> int:
    try:
        args = parse_args(argv)
        temps: dict[str, float] = {}
        for raw in args.decision_temp:
            bucket, val = parse_decision_temp(raw)
            temps[bucket] = val
        template_text = args.systemone_template.read_text(encoding="utf-8")
        summary = inject_decision_metadata(
            src=args.input,
            dst=args.output,
            decision_type=args.decision_type,
            template_text=template_text,
            temps=temps,
            general_name=args.general_name,
        )
    except (ValueError, FileNotFoundError) as exc:
        print(f"gguf_decision_meta: error: {exc}", file=sys.stderr)
        return 2
    except Exception as exc:
        print(f"gguf_decision_meta: error: {type(exc).__name__}: {exc}", file=sys.stderr)
        return 1

    import json

    print(json.dumps(summary, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
