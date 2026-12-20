# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Phase-0 eval gate: contamination check, flat JSONL scoring, baseline comparison, and accepted pointer.

    python -m eval.gate --config configs/gate.yaml --run runs/sft [--baseline base|<run-dir>]

Exit codes:
    0  passed (no contamination and no metric regressed beyond its allowed threshold)
    1  failed (train/eval contamination detected or a tracked metric regressed)
    2  setup/config/data/runtime error
"""

from __future__ import annotations

import argparse
import hashlib
import json
import math
import os
from collections.abc import Mapping, Sequence
from dataclasses import asdict, dataclass, field
from pathlib import Path
from typing import Any

from eval.contamination import ContaminationReport, check_contamination, resolve_train_lineage
from eval.engines import Engine, HFEngine, VLLMEngine
from eval.scoring import LOWER_IS_BETTER, SuiteResult, score_grpo, score_pref, score_sft
from src import adapter
from src.adapter import ModelSpec
from src.common import PACKAGES, _distribution, file_sha256, log
from src.config import ROOT, ConfigError, build, load_yaml
from src.data import DataError
from src.render import Renderer
from src.rewards import REWARDS
from src.serve import ServerError

ENGINES = ("hf", "vllm")
SUITE_KINDS = ("sft", "pref", "grpo")


@dataclass(frozen=True)
class ContaminationSettings:
    ngram_size: int = 10
    max_overlap_fraction: float = 0.5
    max_seen_rows: int = 0


@dataclass(frozen=True)
class SuiteConfig:
    kind: str
    data: str
    metrics: dict[str, float]
    max_length: int = 2048
    max_tokens: int = 256
    rewards: tuple[str, ...] = ()
    default_enable_thinking: bool | None = None


@dataclass(frozen=True)
class GateConfig:
    suites: dict[str, SuiteConfig]
    engine: str = "hf"
    load_in_4bit: bool = False
    cuda_mem_fraction: float | None = None
    accepted_dir: str = "runs/.accepted"
    contamination: ContaminationSettings = field(default_factory=ContaminationSettings)
    vllm_args: tuple[str, ...] = ()


def _resolve_path(raw: str) -> Path:
    path = Path(raw)
    return path if path.is_absolute() else (ROOT / path)


def _check_non_neg(where: str, value: Any, *, integer: bool = False) -> None:
    kinds = int if integer else (int, float)
    if isinstance(value, bool) or not isinstance(value, kinds) or not math.isfinite(value) or value < 0:
        raise ConfigError(f"{where}: must be a non-negative {'integer' if integer else 'number'}, got {value!r}")


def load_gate_config(path: Path) -> GateConfig:
    raw = load_yaml(path)
    where = path.name
    if "contamination" in raw and raw["contamination"] is not None:
        raw["contamination"] = build(ContaminationSettings, raw["contamination"], f"{where}: contamination")
    elif "contamination" in raw:
        del raw["contamination"]
    raw_suites = raw.get("suites")
    if not isinstance(raw_suites, Mapping) or not raw_suites:
        raise ConfigError(f"{where}: suites must be a non-empty mapping")
    parsed_suites: dict[str, SuiteConfig] = {}
    for sname, sentry in raw_suites.items():
        if not isinstance(sentry, Mapping):
            raise ConfigError(f"{where}: suites.{sname}: expected a mapping")
        entry = dict(sentry)
        if "rewards" in entry and entry["rewards"] is not None:
            if not isinstance(entry["rewards"], list) or not all(isinstance(r, str) for r in entry["rewards"]):
                raise ConfigError(f"{where}: suites.{sname}.rewards must be a list of reward names")
            entry["rewards"] = tuple(entry["rewards"])
        suite = build(SuiteConfig, entry, f"{where}: suites.{sname}")
        _validate_suite(f"{where}: suites.{sname}", suite)
        parsed_suites[sname] = suite
    raw["suites"] = parsed_suites
    if "vllm_args" in raw and raw["vllm_args"] is not None:
        if not isinstance(raw["vllm_args"], list) or not all(isinstance(a, str) for a in raw["vllm_args"]):
            raise ConfigError(f"{where}: vllm_args must be a list of strings")
        raw["vllm_args"] = tuple(raw["vllm_args"])
    cfg = build(GateConfig, raw, where)
    if cfg.engine not in ENGINES:
        raise ConfigError(f"{where}: engine must be one of {', '.join(ENGINES)}, got {cfg.engine!r}")
    if not isinstance(cfg.load_in_4bit, bool):
        raise ConfigError(f"{where}: load_in_4bit must be true or false")
    if cfg.cuda_mem_fraction is not None:
        _check_non_neg(f"{where}: cuda_mem_fraction", cfg.cuda_mem_fraction)
        if not 0 < cfg.cuda_mem_fraction < 1:
            raise ConfigError(f"{where}: cuda_mem_fraction must be strictly between 0 and 1")
    c = cfg.contamination
    if isinstance(c.ngram_size, bool) or not isinstance(c.ngram_size, int) or c.ngram_size < 1:
        raise ConfigError(f"{where}: contamination.ngram_size must be a positive integer")
    _check_non_neg(f"{where}: contamination.max_overlap_fraction", c.max_overlap_fraction)
    if c.max_overlap_fraction > 1:
        raise ConfigError(f"{where}: contamination.max_overlap_fraction must be at most 1")
    _check_non_neg(f"{where}: contamination.max_seen_rows", c.max_seen_rows, integer=True)
    return cfg


def _validate_suite(where: str, suite: SuiteConfig) -> None:
    if suite.kind not in SUITE_KINDS:
        raise ConfigError(f"{where}: kind must be one of {', '.join(SUITE_KINDS)}, got {suite.kind!r}")
    if isinstance(suite.max_length, bool) or not isinstance(suite.max_length, int) or suite.max_length < 2:
        raise ConfigError(f"{where}: max_length must be an integer >= 2")
    if isinstance(suite.max_tokens, bool) or not isinstance(suite.max_tokens, int) or suite.max_tokens < 1:
        raise ConfigError(f"{where}: max_tokens must be a positive integer")
    if suite.default_enable_thinking is not None and not isinstance(suite.default_enable_thinking, bool):
        raise ConfigError(f"{where}: default_enable_thinking must be true, false or null")
    if not isinstance(suite.metrics, dict) or not suite.metrics:
        raise ConfigError(f"{where}: metrics must map at least one metric to its allowed regression")
    allowed_metrics = _allowed_metrics(suite)
    for mname, tol in suite.metrics.items():
        if mname not in allowed_metrics:
            raise ConfigError(f"{where}: unknown metric {mname!r}; allowed: {sorted(allowed_metrics)}")
        _check_non_neg(f"{where}: metrics.{mname}", tol)
    if suite.kind == "grpo":
        if not suite.rewards:
            raise ConfigError(f"{where}: grpo suite requires at least one reward")
        for rname in suite.rewards:
            if rname not in REWARDS:
                raise ConfigError(f"{where}: unknown reward {rname!r}; known: {sorted(REWARDS)}")
    elif suite.rewards:
        raise ConfigError(f"{where}: rewards is only for grpo suites")


def _allowed_metrics(suite: SuiteConfig) -> set[str]:
    if suite.kind == "sft":
        return {"loss"}
    if suite.kind == "pref":
        return {"pair_accuracy", "margin"}
    return {*suite.rewards, "cut_off"}


def _checkpoint_fingerprint(spec: ModelSpec, checkpoint: Path | None) -> dict[str, Any]:
    if checkpoint is None:
        if spec.local_path is not None:
            max_hash_bytes = 64 * 1024 * 1024
            files = {
                c.name: file_sha256(c)
                for c in sorted(spec.local_path.iterdir())
                if c.is_file() and c.suffix in (".json", ".safetensors", ".bin")
                and (c.suffix == ".json" or c.name.endswith(".index.json") or c.stat().st_size <= max_hash_bytes)
            }
            names = sorted(c.name for c in spec.local_path.iterdir()
                           if c.is_file() and c.suffix in (".safetensors", ".bin"))
            return {"kind": "local_base", "path": str(spec.local_path), "files": files, "weight_files": names}
        return {"kind": "base", "repo": spec.repo, "revision": spec.revision}
    files: dict[str, str] = {}
    for candidate in sorted(checkpoint.iterdir()):
        if candidate.is_file() and candidate.suffix in (".safetensors", ".bin", ".json"):
            files[candidate.name] = file_sha256(candidate)
    if not files:
        raise ConfigError(f"checkpoint directory {checkpoint} contains no weights or config files")
    return {"kind": "checkpoint", "path": str(checkpoint.resolve()), "files": files}


def _eval_cache_key(spec: ModelSpec, checkpoint: Path | None, cfg: GateConfig) -> str:
    packages = {p.metadata["Name"]: p.version for p in map(_distribution, PACKAGES) if p}
    suite_hashes = {}
    for sname, suite in sorted(cfg.suites.items()):
        data_path = _resolve_path(suite.data)
        if not data_path.is_file():
            raise ConfigError(f"suite {sname!r}: data file {data_path} not found")
        suite_hashes[sname] = {
            "data_sha256": file_sha256(data_path),
            "kind": suite.kind,
            "max_length": suite.max_length,
            "max_tokens": suite.max_tokens,
            "rewards": list(suite.rewards),
            "default_enable_thinking": suite.default_enable_thinking,
        }
    payload = {
        "checkpoint": _checkpoint_fingerprint(spec, checkpoint),
        "engine": cfg.engine,
        "load_in_4bit": cfg.load_in_4bit,
        "vllm_args": list(cfg.vllm_args),
        "suites": suite_hashes,
        "packages": packages,
    }
    return hashlib.sha256(json.dumps(payload, sort_keys=True).encode("utf-8")).hexdigest()


def _evaluate_checkpoint(spec: ModelSpec, renderer: Renderer, checkpoint: Path | None, cfg: GateConfig,
                         log_path: Path) -> tuple[dict[str, dict[str, float]], list[dict[str, Any]]]:
    engine_ctx: Any = (
        VLLMEngine(spec, checkpoint, log_path, extra_args=cfg.vllm_args)
        if cfg.engine == "vllm"
        else HFEngine(spec, checkpoint, load_in_4bit=cfg.load_in_4bit, cuda_mem_fraction=cfg.cuda_mem_fraction)
    )
    scores: dict[str, dict[str, float]] = {}
    replies: list[dict[str, Any]] = []
    with engine_ctx as engine:
        for sname, suite in cfg.suites.items():
            res = _score_suite(sname, suite, renderer, engine)
            scores[sname] = res.metrics
            replies.extend(res.replies)
    return scores, replies


def _score_suite(name: str, suite: SuiteConfig, renderer: Renderer, engine: Engine) -> SuiteResult:
    path = _resolve_path(suite.data)
    if suite.kind == "sft":
        return score_sft(name, path, renderer, engine, max_length=suite.max_length,
                         default_enable_thinking=suite.default_enable_thinking)
    if suite.kind == "pref":
        return score_pref(name, path, renderer, engine, max_length=suite.max_length,
                          default_enable_thinking=suite.default_enable_thinking)
    return score_grpo(name, path, renderer, engine, rewards=suite.rewards, max_length=suite.max_length,
                      max_tokens=suite.max_tokens, default_enable_thinking=suite.default_enable_thinking)


def compare_scores(cfg: GateConfig, baseline: Mapping[str, Mapping[str, float]],
                   candidate: Mapping[str, Mapping[str, float]]) -> list[dict[str, Any]]:
    """Return every metric regression exceeding its configured tolerance."""
    regressions: list[dict[str, Any]] = []
    for sname, suite in cfg.suites.items():
        for mname, allowed in suite.metrics.items():
            base_val = baseline[sname][mname]
            cand_val = candidate[sname][mname]
            delta = (cand_val - base_val) if mname in LOWER_IS_BETTER else (base_val - cand_val)
            if delta > allowed:
                regressions.append({
                    "suite": sname,
                    "metric": mname,
                    "direction": "lower_is_better" if mname in LOWER_IS_BETTER else "higher_is_better",
                    "baseline": base_val,
                    "candidate": cand_val,
                    "regression": delta,
                    "allowed": allowed,
                })
    return regressions


def _write_json_atomic(path: Path, payload: Mapping[str, Any]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = path.with_suffix(path.suffix + ".tmp")
    tmp.write_text(json.dumps(payload, indent=2) + "\n", encoding="utf-8")
    os.replace(tmp, path)


def _read_run_model(run_dir: Path) -> tuple[str, str | None]:
    record_path = run_dir / "run.json"
    if not record_path.is_file():
        raise ConfigError(f"missing {record_path}")
    record = json.loads(record_path.read_text(encoding="utf-8"))
    cfg = record.get("config", {})
    model = cfg.get("model")
    if not isinstance(model, str) or not model:
        raise ConfigError(f"{record_path}: missing config.model")
    model_path = cfg.get("model_path")
    if model_path is not None and (not isinstance(model_path, str) or not model_path.strip()):
        raise ConfigError(f"{record_path}: invalid config.model_path")
    return model, model_path


def _checkpoint_for_run(run_dir: Path) -> Path:
    final = run_dir / "final"
    if final.is_dir():
        return final
    if (run_dir / "adapter_config.json").is_file() or (run_dir / "config.json").is_file():
        return run_dir
    raise ConfigError(f"no saved checkpoint in {run_dir} (expected {final})")


def run_gate(config_path: Path, run_dir: Path, *, baseline_arg: str | None = None,
             update_accepted: bool = True) -> tuple[int, Path]:
    """Run contamination check, scoring, and regression gating for `run_dir`. Returns (exit_code, report_path)."""
    cfg = load_gate_config(config_path)
    run_dir = run_dir.resolve()
    model_name, model_path = _read_run_model(run_dir)
    spec = adapter.resolve_spec(model_name, model_path)
    candidate_ckpt = _checkpoint_for_run(run_dir)

    gate_dir = run_dir / "gate"
    gate_dir.mkdir(parents=True, exist_ok=True)
    report_path = gate_dir / "report.json"

    # 1. Contamination check across full init_adapter lineage (fail fast before GPU scoring).
    train_files = resolve_train_lineage(run_dir)
    suite_paths = {name: _resolve_path(suite.data) for name, suite in cfg.suites.items()}
    for sname, spath in suite_paths.items():
        if not spath.is_file():
            raise ConfigError(f"suite {sname!r}: data file {spath} not found")
    contamination: ContaminationReport = check_contamination(
        train_files, suite_paths,
        ngram_size=cfg.contamination.ngram_size,
        max_overlap_fraction=cfg.contamination.max_overlap_fraction,
        max_seen_rows=cfg.contamination.max_seen_rows,
    )
    if contamination.contaminated:
        report_data: dict[str, Any] = {
            "passed": False,
            "reason": "contamination",
            "model": model_name,
            "run_dir": str(run_dir),
            "contamination": contamination.to_dict(),
            "regressions": [],
        }
        _write_json_atomic(report_path, report_data)
        log(f"gate FAILED: {contamination.total_seen_rows} eval row(s) overlap training data")
        return 1, report_path

    # 2. Resolve baseline (explicit --baseline, else last accepted run for this model, else base model).
    accepted_file = _resolve_path(cfg.accepted_dir) / f"{model_name}.json"
    accepted_record = json.loads(accepted_file.read_text(encoding="utf-8")) if accepted_file.is_file() else None
    using_default_baseline = baseline_arg is None
    if baseline_arg == "base":
        baseline_label, baseline_ckpt = "base", None
    elif baseline_arg is not None:
        base_path = _resolve_path(baseline_arg).resolve()
        baseline_label, baseline_ckpt = str(base_path), _checkpoint_for_run(base_path)
    elif accepted_record and Path(accepted_record["checkpoint"]).is_dir():
        baseline_label = str(accepted_record["run_dir"])
        baseline_ckpt = Path(accepted_record["checkpoint"])
    else:
        baseline_label, baseline_ckpt = "base", None

    renderer = Renderer(spec, adapter.load_tokenizer(spec))

    # 3. Evaluate baseline (reusing cached scores only on exact cache-key match).
    base_key = _eval_cache_key(spec, baseline_ckpt, cfg)
    cached_base = None
    if using_default_baseline and accepted_record and accepted_record.get("cache_key") == base_key:
        cached_base = accepted_record.get("scores")
    elif baseline_ckpt is None:
        base_tag = (
            f"{model_name}.{hashlib.sha256(str(spec.local_path).encode('utf-8')).hexdigest()[:12]}"
            if spec.local_path is not None
            else model_name
        )
        base_cache = _resolve_path(cfg.accepted_dir) / f"{base_tag}.base.json"
        if base_cache.is_file():
            entry = json.loads(base_cache.read_text(encoding="utf-8"))
            if entry.get("cache_key") == base_key:
                cached_base = entry.get("scores")
    if cached_base is not None:
        baseline_scores = cached_base
        log(f"gate: reused cached baseline scores ({baseline_label})")
    else:
        log(f"gate: scoring baseline ({baseline_label}) with {cfg.engine}")
        baseline_scores, _ = _evaluate_checkpoint(spec, renderer, baseline_ckpt, cfg, gate_dir / "vllm-baseline.log")
        if baseline_ckpt is None:
            _write_json_atomic(base_cache, {"cache_key": base_key, "scores": baseline_scores})

    # 4. Evaluate candidate.
    cand_key = _eval_cache_key(spec, candidate_ckpt, cfg)
    log(f"gate: scoring candidate ({candidate_ckpt}) with {cfg.engine}")
    candidate_scores, replies = _evaluate_checkpoint(
        spec, renderer, candidate_ckpt, cfg, gate_dir / "vllm-candidate.log",
    )
    _write_json_atomic(gate_dir / "scores.json", {"cache_key": cand_key, "scores": candidate_scores})
    (gate_dir / "replies.jsonl").write_text(
        "".join(json.dumps(item, ensure_ascii=False) + "\n" for item in replies), encoding="utf-8",
    )

    # 5. Compare and decide.
    regressions = compare_scores(cfg, baseline_scores, candidate_scores)
    passed = not regressions
    report_data = {
        "passed": passed,
        "reason": "ok" if passed else "regression",
        "model": model_name,
        "run_dir": str(run_dir),
        "baseline": baseline_label,
        "baseline_scores": baseline_scores,
        "candidate_scores": candidate_scores,
        "contamination": contamination.to_dict(),
        "regressions": regressions,
        "config": asdict(cfg),
    }
    _write_json_atomic(report_path, report_data)
    if passed:
        if using_default_baseline and update_accepted:
            _write_json_atomic(accepted_file, {
                "model": model_name,
                "run_dir": str(run_dir),
                "checkpoint": str(candidate_ckpt),
                "cache_key": cand_key,
                "scores": candidate_scores,
            })
        log(f"gate PASSED against {baseline_label}")
        return 0, report_path
    for reg in regressions:
        log(f"gate REGRESSION {reg['suite']}.{reg['metric']}: baseline={reg['baseline']:.4f} "
            f"candidate={reg['candidate']:.4f} regression={reg['regression']:.4f} > allowed={reg['allowed']:.4f}")
    return 1, report_path


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog="python -m eval.gate", description=__doc__.splitlines()[0])
    parser.add_argument("--config", type=Path, required=True, help="gate config YAML (e.g. configs/gate.yaml)")
    parser.add_argument("--run", type=Path, required=True, help="training run directory containing run.json & final/")
    parser.add_argument("--baseline", default=None, help="'base' or a baseline run/checkpoint directory")
    parser.add_argument("--no-update-accepted", action="store_true", help="do not update the accepted pointer on pass")
    args = parser.parse_args(argv)
    try:
        code, report_path = run_gate(args.config, args.run, baseline_arg=args.baseline,
                                     update_accepted=not args.no_update_accepted)
    except (ConfigError, DataError, ServerError, OSError) as err:
        log(f"error: {err}")
        return 2
    print(report_path)
    return code


if __name__ == "__main__":
    raise SystemExit(main())
