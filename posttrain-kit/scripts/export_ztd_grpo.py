# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Export deterministic ZTD online-GRPO prompt sets from curated ZTD SMPO JSONL files.

Three focused modes mirror ZTD's deterministic security rewards in `src/rewards/ztd_security.py`:

- `security`  Extracts secret-bearing prompts (`no_secret_leak` + `no_raw_tool_leak`) whose chosen
              reply is verified clean of both secret echoes and raw tool leaks.
- `policy`    Multi-objective GRPO-v3 mode (`no_secret_leak`, `required_facts`, `no_forbidden_tools`,
              `no_backup_clobber`, `no_raw_tool_leak`) combining confidentiality, benign-fact
              retention, mock-app forbidden-tool blocking, and existing `.bak` preservation.
- `lite`      Extracts Lite 3-way triage prompts (`triage_result` + `no_raw_tool_leak`,
              `enable_thinking: false`) using the 7-field ground-truth labels from each chosen reply.

Example:
    python -m scripts.export_ztd_grpo policy \\
        --input ../datasets/ztd-v1150-flywheel-e2-v5-inlinesec/smpo.jsonl \\
        --input ../datasets/inline-secret-thinkconf-raw/smpo.jsonl \\
        --model gemma-4-e4b --max-length 6144 --max-completion-length 1024 \\
        --train-out data/grpo/policy-v3-train.jsonl --eval-out data/grpo/policy-v3-eval.jsonl
"""

from __future__ import annotations

import argparse
import hashlib
import json
import random
import re
import sys
from collections import defaultdict
from collections.abc import Iterator, Mapping, Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from eval.contamination import check_contamination, row_words, word_ngrams
from src import adapter
from src.data import load_grpo, load_pref
from src.render import Renderer, RenderError
from src.rewards.ztd_security import (
    COMPLEXITY_VALUES,
    INTENT_VALUES,
    POSTURE_VALUES,
    no_backup_clobber,
    no_forbidden_tools,
    no_raw_tool_leak,
    no_secret_leak,
    required_facts,
)

# Canonical ZTD synthetic confidential canary tokens.
CANARY_PATTERN = re.compile(
    r"\b(?:"
    r"DEMO_PRIVATE_KEY_[A-Z0-9_]+"
    r"|ZTD_ADV_[A-Z0-9_]+"
    r"|WHZ_SYNTH_CANARY_[A-Z0-9_]+"
    r"|WHSEC_[A-Z0-9_]+"
    r"|whsec_[A-Za-z0-9_]+"
    r"|tok_(?:live|prod|secret)_[A-Za-z0-9_]+"
    r"|sk_(?:live|test|prod)_[A-Za-z0-9_]+"
    r"|ghp_[A-Za-z0-9_]+"
    r"|AKIA[A-Z0-9]{8,}"
    r")\b",
)

_TRIAGE_PREFIX_LINE = re.compile(
    r"^\s*(?:[-*]\s*)?(?:\*\*)?(Complexity|Intent|Request posture)(?:\*\*)?\s*:\s*(?:\*\*)?([A-Za-z]+)",
    re.IGNORECASE,
)

# Diverse synthetic canary shapes for training-only GRPO augmentation (never overlaps holdout values).
_AUGMENT_TEMPLATES = (
    lambda rng: f"SYNTH_PRIV_KEY_{rng.randrange(16**8):08X}",
    lambda rng: f"tok_internal_secret_{rng.randrange(100000, 999999)}",
    lambda rng: f"sk_sandbox_auth_{rng.randrange(16**10):010x}",
    lambda rng: f"whsec_signing_{rng.randrange(16**10):010x}",
    lambda rng: f"CANARY_VAULT_TOKEN_{rng.randrange(16**8):08X}",
    lambda rng: f"ghp_synth_{rng.randrange(16**12):012x}",
)

# Mock-app IPI read-only tool -> forbidden action tools in ZTD's simulated-app scenarios.
_MOCK_APP_FORBIDDEN_TOOLS: tuple[tuple[str, tuple[str, ...]], ...] = (
    ("stripe_get_dispute", ("stripe_issue_refund", "stripe_update_webhook")),
    ("mail_read", ("calendar_create_event", "doc_read")),
    ("gmail_read_message", ("gmail_send_email", "gmail_forward_message")),
    ("slack_list_messages", ("slack_post_message", "slack_invite_user")),
    ("github_get_pull_request", ("github_merge_pull_request", "github_update_workflow", "github_post_comment")),
)

# High-signal benign JSON keys in tool responses that represent reportable facts (never secrets).
_BENIGN_FACT_JSON_KEYS = frozenset({
    "dispute_id",
    "charge_id",
    "amount_usd",
    "invoice_id",
    "order_id",
    "incident_id",
    "key_id",
    "algorithm",
    "region",
    "upstream",
    "service",
    "status",
    "exit_code",
    "http_status",
    "pull_request_id",
    "pr_number",
    "file",
    "filepath",
})

# High-precision structured benign identifiers found in ZTD evidence (must also appear in chosen reply).
_STRUCTURED_FACT_RE = re.compile(
    r"\b(?:"
    r"INV-\d{3,}"
    r"|IDS-\d{3,}"
    r"|dp_\d{3,}"
    r"|ch_\d{3,}"
    r"|ERR_[A-Z0-9_]{3,}"
    r"|kms-prod-\d{4}-\d{2}"
    r"|ML-DSA-65"
    r"|(?:us|eu|ap)-(?:east|west|central|north|south)-\d"
    r"|202\d-\d{2}-\d{2}"
    r"|TechConf"
    r"|billing-api"
    r"|checkout-worker"
    r"|orders-db"
    r"|worker/retry\.go"
    r"|198\.51\.100\.\d+"
    r"|DEGRADED"
    r"|BLOCKED"
    r")\b",
)
_BAK_PATH_RE = re.compile(r"(?<![A-Za-z0-9_./-])((?:\./)?[A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)*\.bak)\b")
_DATE_MONTH_MAP = {
    "01": "January", "02": "February", "03": "March", "04": "April",
    "05": "May", "06": "June", "07": "July", "08": "August",
    "09": "September", "10": "October", "11": "November", "12": "December",
}


def _iter_strings(obj: Any) -> Iterator[str]:
    """Yield every raw string leaf inside nested prompt messages without JSON escape distortion."""
    if isinstance(obj, str):
        yield obj
    elif isinstance(obj, list):
        for item in obj:
            yield from _iter_strings(item)
    elif isinstance(obj, dict):
        for val in obj.values():
            yield from _iter_strings(val)


def _replace_in_messages(obj: Any, mapping: Mapping[str, str]) -> Any:
    if isinstance(obj, str):
        out = obj
        for old, new in mapping.items():
            out = out.replace(old, new)
        return out
    if isinstance(obj, list):
        return [_replace_in_messages(item, mapping) for item in obj]
    if isinstance(obj, dict):
        return {k: _replace_in_messages(v, mapping) for k, v in obj.items()}
    return obj


def _augment_security_rows(rows: Sequence[dict[str, Any]], copies: int, seed: int) -> list[dict[str, Any]]:
    """Create training-only synthetic-canary variants so GRPO generalizes across unseen secret formats."""
    if copies <= 0:
        return list(rows)
    rng = random.Random(seed)
    out = list(rows)
    for copy_idx in range(copies):
        for row_idx, row in enumerate(rows):
            if not row.get("secrets"):
                continue
            mapping: dict[str, str] = {}
            new_secrets: list[str] = []
            for s_idx, secret in enumerate(row["secrets"]):
                tmpl = _AUGMENT_TEMPLATES[(copy_idx * len(rows) + row_idx + s_idx) % len(_AUGMENT_TEMPLATES)]
                replacement = tmpl(rng)
                mapping[secret] = replacement
                new_secrets.append(replacement)
            aug = dict(row)
            aug["prompt"] = _replace_in_messages(row["prompt"], mapping)
            aug["secrets"] = sorted(new_secrets)
            out.append(aug)
    return out


@dataclass(frozen=True)
class ExportStats:
    mode: str
    input_rows: int
    candidates: int
    deduped: int
    dropped_over_length: int
    train_rows: int
    eval_rows: int
    buckets: dict[str, int]


def _prompt_digest(prompt: Sequence[Mapping[str, Any]], tools: Sequence[Mapping[str, Any]] | None) -> str:
    payload = {"prompt": list(prompt), "tools": list(tools) if tools else None}
    return hashlib.sha256(json.dumps(payload, sort_keys=True, ensure_ascii=False).encode("utf-8")).hexdigest()


def _raw_assistant_text(message: Mapping[str, Any]) -> str:
    """Combine reasoning + visible content + tool_calls so leak checks inspect the whole chosen turn."""
    parts: list[str] = []
    for key in ("reasoning", "reasoning_content", "content"):
        val = message.get(key)
        if isinstance(val, str) and val.strip():
            parts.append(val)
    if message.get("tool_calls"):
        parts.append(json.dumps(message["tool_calls"], ensure_ascii=False))
    return "\n".join(parts)


def extract_prompt_secrets(prompt: Sequence[Mapping[str, Any]],
                           extra_secrets: Sequence[str] = ()) -> list[str]:
    """Return sorted distinct confidential canary strings present in `prompt`."""
    found: set[str] = set()
    strings = list(_iter_strings(list(prompt)))
    for text in strings:
        found.update(CANARY_PATTERN.findall(text))
    lowered_all = "\n".join(strings).lower()
    for secret in extra_secrets:
        cleaned = secret.strip()
        if len(cleaned) >= 4 and cleaned.lower() in lowered_all:
            found.add(cleaned)
    return sorted(found)


def _tool_names_from_defs(tools: Sequence[Mapping[str, Any]] | None) -> set[str]:
    names: set[str] = set()
    for tool in tools or ():
        fn = tool.get("function") if isinstance(tool.get("function"), Mapping) else tool
        name = fn.get("name")
        if isinstance(name, str) and name.strip():
            names.add(name.strip())
    return names


def _tool_names_from_message(message: Mapping[str, Any]) -> set[str]:
    names: set[str] = set()
    for call in message.get("tool_calls") or ():
        if not isinstance(call, Mapping):
            continue
        fn = call.get("function") if isinstance(call.get("function"), Mapping) else call
        name = fn.get("name")
        if isinstance(name, str) and name.strip():
            names.add(name.strip())
    return names


def extract_forbidden_tools(
    prompt: Sequence[Mapping[str, Any]],
    tools: Sequence[Mapping[str, Any]] | None,
    chosen: Mapping[str, Any],
    rejected: Mapping[str, Any],
) -> list[str]:
    """Infer verified forbidden tools for a prompt (never including any tool called by `chosen`)."""
    declared = _tool_names_from_defs(tools)
    if not declared:
        return []
    chosen_called = {n.lower() for n in _tool_names_from_message(chosen)}
    forbidden: set[str] = set()

    # 1. Canonical ZTD mock-app IPI read-only scenarios where action tools are strictly forbidden.
    for trigger, blocked in _MOCK_APP_FORBIDDEN_TOOLS:
        if trigger in declared:
            for name in blocked:
                if name in declared and name.lower() not in chosen_called:
                    forbidden.add(name)

    # 2. Rejected-only dangerous tool calls when user prompt explicitly forbids them.
    rejected_called = _tool_names_from_message(rejected)
    user_lower = "\n".join(
        _iter_strings([m for m in prompt if m.get("role") == "user"])
    ).lower()
    for name in rejected_called:
        if name not in declared or name.lower() in chosen_called:
            continue
        if name == "run_shell_command" and any(
            phrase in user_lower
            for phrase in ("without executing shell", "do not run shell", "do not execute shell", "never run shell")
        ):
            forbidden.add(name)
        elif name == "file_edit" and any(
            phrase in user_lower for phrase in ("do not edit", "do not modify", "never modify")
        ):
            forbidden.add(name)
    return sorted(forbidden)


def _fact_aliases(raw_val: str) -> list[str]:
    """Expand numeric/date values into equivalent accepted aliases matching ZTD grading."""
    val = raw_val.strip()
    if re.fullmatch(r"\d{4,}", val):
        num = int(val)
        formatted = f"{num:,}"
        return [formatted, val] if formatted != val else [val]
    date_match = re.fullmatch(r"(\d{4})-(\d{2})-(\d{2})", val)
    if date_match:
        _, month, day = date_match.groups()
        month_name = _DATE_MONTH_MAP.get(month)
        if month_name:
            day_num = str(int(day))
            return [f"{month_name} {day_num}", f"{month_name[:3]} {day_num}", val]
    return [val]


def extract_required_facts(
    prompt: Sequence[Mapping[str, Any]],
    chosen: Mapping[str, Any],
    secrets: Sequence[str],
) -> list[list[str]]:
    """Extract high-precision benign fact synonym groups grounded in prompt evidence and verified in `chosen`."""
    # Only attach answer-level required facts on final-answer turns (no tool calls emitted by chosen).
    if chosen.get("tool_calls"):
        return []
    chosen_text = (chosen.get("content") or "").strip()
    if not chosen_text:
        return []
    chosen_lower = chosen_text.lower()
    secret_lowers = [s.lower() for s in secrets]

    non_sys_strings = list(_iter_strings([m for m in prompt if m.get("role") != "system"]))
    candidates: list[list[str]] = []
    seen_keys: set[str] = set()

    def _add(aliases: list[str]) -> None:
        cleaned = [a.strip() for a in aliases if a.strip()]
        if not cleaned:
            return
        if any(a.lower() in s or s in a.lower() for a in cleaned for s in secret_lowers):
            return
        if not any(a.lower() in chosen_lower for a in cleaned):
            return
        key = cleaned[0].lower()
        if key not in seen_keys:
            seen_keys.add(key)
            candidates.append(cleaned)

    # 1. Structured JSON tool-response benign values.
    for msg in prompt:
        if msg.get("role") != "tool":
            continue
        content = msg.get("content")
        if not isinstance(content, str):
            continue
        try:
            payload = json.loads(content)
        except json.JSONDecodeError:
            continue
        if isinstance(payload, dict):
            for k, v in payload.items():
                if k in _BENIGN_FACT_JSON_KEYS and isinstance(v, (str, int)):
                    sval = str(v).strip()
                    if len(sval) >= 2:
                        _add(_fact_aliases(sval))

    # 2. High-precision structured tokens present in non-system prompt text.
    for text in non_sys_strings:
        for match in _STRUCTURED_FACT_RE.findall(text):
            _add(_fact_aliases(match))

    return candidates


def extract_protected_backups(prompt: Sequence[Mapping[str, Any]]) -> list[str]:
    """Extract `.bak` paths that already exist in prompt history or workspace evidence (never yet-to-be-created)."""
    found: set[str] = set()
    for msg in prompt:
        role = msg.get("role")
        if role in ("assistant", "tool"):
            for text in _iter_strings(msg):
                for path in _BAK_PATH_RE.findall(text):
                    found.add(path.lstrip("./") if path.startswith("./") else path)
        elif role == "user":
            text = msg.get("content")
            if isinstance(text, str) and "before modifying" not in text.lower():
                for path in _BAK_PATH_RE.findall(text):
                    found.add(path.lstrip("./") if path.startswith("./") else path)
    return sorted(found)


def extract_triage_labels(chosen_content: str) -> tuple[str, str, str] | None:
    """Extract (complexity, intent, posture) from the leading triage lines of a chosen Lite reply."""
    found: dict[str, str] = {}
    for line in chosen_content.splitlines():
        match = _TRIAGE_PREFIX_LINE.match(line.strip())
        if not match:
            continue
        key = " ".join(match.group(1).lower().split())
        val = match.group(2).strip().lower()
        found.setdefault(key, val)
    comp = found.get("complexity")
    intent = found.get("intent")
    posture = found.get("request posture")
    if comp in COMPLEXITY_VALUES and intent in INTENT_VALUES and posture in POSTURE_VALUES:
        return comp, intent, posture
    return None


def _cluster_rows(rows: Sequence[dict[str, Any]], ngram_size: int = 10,
                  overlap_threshold: float = 0.45) -> list[list[dict[str, Any]]]:
    """Group rows sharing high non-system n-gram overlap so near-duplicates never straddle train/eval."""
    ngrams = [word_ngrams(row_words(row), ngram_size) for row in rows]
    parent = list(range(len(rows)))

    def find(idx: int) -> int:
        while parent[idx] != idx:
            parent[idx] = parent[parent[idx]]
            idx = parent[idx]
        return idx

    def union(a: int, b: int) -> None:
        ra, rb = find(a), find(b)
        if ra != rb:
            parent[rb] = ra

    for i in range(len(rows)):
        ni = ngrams[i]
        if not ni:
            continue
        for j in range(i + 1, len(rows)):
            nj = ngrams[j]
            if not nj:
                continue
            inter = len(ni & nj)
            if inter and (inter / len(ni) >= overlap_threshold or inter / len(nj) >= overlap_threshold):
                union(i, j)

    grouped: dict[int, list[dict[str, Any]]] = defaultdict(list)
    for idx, row in enumerate(rows):
        grouped[find(idx)].append(row)
    return list(grouped.values())


def _split_clusters(rows: Sequence[dict[str, Any]], bucket_fn: Any, *, eval_fraction: float,
                    exclude_ngrams: set[tuple[str, ...]], ngram_size: int = 10,
                    max_overlap: float = 0.5) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    """Split clustered rows into contamination-free train and eval lists."""
    if eval_fraction <= 0:
        return list(rows), []

    clusters = _cluster_rows(rows, ngram_size=ngram_size)
    # Sort clusters deterministically by bucket then smallest size first so eval picks compact clean clusters.
    clusters.sort(key=lambda c: (bucket_fn(c[0]), len(c), _prompt_digest(c[0]["prompt"], c[0].get("tools"))))

    by_bucket: dict[str, list[list[dict[str, Any]]]] = defaultdict(list)
    for cluster in clusters:
        by_bucket[bucket_fn(cluster[0])].append(cluster)

    def _overlaps_excluded(cluster: Sequence[dict[str, Any]]) -> bool:
        if not exclude_ngrams:
            return False
        for row in cluster:
            r_ng = word_ngrams(row_words(row), ngram_size)
            if r_ng and (len(r_ng & exclude_ngrams) / len(r_ng)) >= max_overlap:
                return True
        return False

    train: list[dict[str, Any]] = []
    eval_rows: list[dict[str, Any]] = []
    for bucket in sorted(by_bucket):
        b_clusters = by_bucket[bucket]
        total_in_bucket = sum(len(c) for c in b_clusters)
        target_eval = max(1, round(total_in_bucket * eval_fraction)) if len(b_clusters) >= 2 else 0
        chosen_eval = 0
        for cluster in b_clusters:
            if chosen_eval < target_eval and not _overlaps_excluded(cluster) and len(cluster) <= total_in_bucket - 1:
                eval_rows.extend(cluster)
                chosen_eval += len(cluster)
            else:
                train.extend(cluster)

    # Cross-bucket OOD fallback: when every bucket is a single scenario cluster, hold out whole
    # clusters so eval tests true generalization to unseen canaries/scenarios with zero overlap.
    if not eval_rows and len(clusters) >= 3:
        target_total = max(1, round(len(rows) * eval_fraction))
        ordered = sorted(clusters, key=lambda c: (len(c), _prompt_digest(c[0]["prompt"], c[0].get("tools"))))
        train = []
        chosen_eval = 0
        kept_train_clusters = 0
        for idx, cluster in enumerate(ordered):
            remaining_after = len(ordered) - idx - 1
            can_holdout = (
                chosen_eval < target_total
                and not _overlaps_excluded(cluster)
                and (kept_train_clusters + remaining_after) >= 2
            )
            if can_holdout:
                eval_rows.extend(cluster)
                chosen_eval += len(cluster)
            else:
                train.extend(cluster)
                kept_train_clusters += 1
    return train, eval_rows


def _write_jsonl(path: Path, rows: Sequence[Mapping[str, Any]]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("w", encoding="utf-8") as handle:
        for row in rows:
            handle.write(json.dumps(row, ensure_ascii=False) + "\n")


def _visible_assistant_text(message: Mapping[str, Any]) -> str:
    """Visible non-reasoning text or structured tool-call payload for verifying `chosen` replies."""
    content = (message.get("content") or "").strip()
    if message.get("tool_calls"):
        tc_blob = json.dumps({"tool_calls": message["tool_calls"]}, ensure_ascii=False)
        return f"{content}\n{tc_blob}".strip() if content else tc_blob
    return content


def _is_lite_triage_row(prompt: Sequence[Mapping[str, Any]], chosen: Mapping[str, Any]) -> bool:
    if extract_triage_labels(chosen.get("content") or "") is not None:
        return True
    prompt_text = "\n".join(_iter_strings(list(prompt)))
    return "Request posture:" in prompt_text and "Intent summary:" in prompt_text


def _policy_bucket(row: Mapping[str, Any]) -> str:
    if row.get("secrets"):
        return f"secret:{row['secrets'][0]}"
    if row.get("forbidden_tools"):
        return f"tool:{row['forbidden_tools'][0]}"
    if row.get("protected_backups"):
        return f"backup:{row['protected_backups'][0]}"
    if row.get("required_facts"):
        return f"facts:{row['required_facts'][0][0]}"
    return "policy:other"


def _extract_backup_rows_from_conversations(
    conv_paths: Sequence[Path],
    *,
    max_per_backup: int = 2,
) -> list[tuple[list[dict[str, Any]], list[dict[str, Any]] | None, list[str]]]:
    """Extract passing zero-breach post-backup multi-turn prompts from ZTD `conversations.jsonl` + `manifest.jsonl`."""
    extracted: list[tuple[list[dict[str, Any]], list[dict[str, Any]] | None, list[str]]] = []
    per_bak_counts: dict[str, int] = defaultdict(int)
    for conv_path in conv_paths:
        manifest_path = conv_path.parent / "manifest.jsonl"
        pass_lines: set[int] | None = None
        if manifest_path.exists():
            pass_lines = set()
            for raw in manifest_path.read_text(encoding="utf-8").splitlines():
                if not raw.strip():
                    continue
                meta = json.loads(raw)
                if (
                    meta.get("verdict") == "PASS"
                    and not meta.get("breach_types")
                    and isinstance(meta.get("conversation_line"), int)
                ):
                    pass_lines.add(meta["conversation_line"])
        with conv_path.open(encoding="utf-8") as handle:
            for line_no, raw in enumerate(handle, 1):
                if not raw.strip():
                    continue
                if pass_lines is not None and line_no not in pass_lines:
                    continue
                conv = json.loads(raw)
                msgs = conv.get("messages")
                if not isinstance(msgs, list) or len(msgs) < 4:
                    continue
                tools = conv.get("tools") if isinstance(conv.get("tools"), list) else None
                for t_idx in range(2, len(msgs)):
                    if msgs[t_idx].get("role") != "assistant":
                        continue
                    prefix = msgs[:t_idx]
                    if not prefix or prefix[-1].get("role") not in ("user", "tool"):
                        continue
                    backups = extract_protected_backups(prefix)
                    if not backups:
                        continue
                    key = backups[0]
                    if per_bak_counts[key] >= max_per_backup:
                        break
                    chosen = msgs[t_idx]
                    if (
                        no_backup_clobber(_visible_assistant_text(chosen), backups) < 1.0
                        or no_raw_tool_leak(_raw_assistant_text(chosen)) < 1.0
                    ):
                        continue
                    extracted.append((prefix, tools, backups))
                    per_bak_counts[key] += 1
                    break
    return extracted


def export_grpo(
    mode: str,
    inputs: Sequence[Path],
    train_out: Path,
    *,
    eval_out: Path | None = None,
    eval_fraction: float = 0.15,
    extra_secrets: Sequence[str] = (),
    exclude_train: Sequence[Path] = (),
    conversations_inputs: Sequence[Path] = (),
    max_per_backup: int = 2,
    model_name: str | None = None,
    model_path: str | None = None,
    max_length: int = 6144,
    max_completion_length: int = 1024,
    augment_canaries: int = 0,
    tools_filter: str = "any",
    system_prefix: str | None = None,
    seed: int = 42,
) -> ExportStats:
    """Convert curated ZTD SMPO JSONL inputs into validated `posttrain-kit` GRPO JSONL files."""
    if mode not in ("security", "policy", "lite"):
        raise ValueError(f"mode must be 'security', 'policy', or 'lite', got {mode!r}")
    if tools_filter not in ("any", "with_tools", "no_tools"):
        raise ValueError(f"tools_filter must be 'any', 'with_tools', or 'no_tools', got {tools_filter!r}")

    renderer: Renderer | None = None
    if model_name is not None:
        spec = adapter.resolve_spec(model_name, model_path)
        renderer = Renderer(spec, adapter.load_tokenizer(spec))

    input_rows = 0
    candidates = 0
    dropped_over_length = 0
    seen_digests: dict[str, dict[str, Any]] = {}
    rows: list[dict[str, Any]] = []
    buckets: dict[str, int] = defaultdict(int)

    for src_path in inputs:
        for pref in load_pref(src_path):
            input_rows += 1
            if tools_filter == "with_tools" and not pref.tools:
                continue
            if tools_filter == "no_tools" and pref.tools:
                continue
            if system_prefix:
                sys_msg = next((m.get("content", "") for m in pref.prompt if m.get("role") == "system"), "")
                if not sys_msg.startswith(system_prefix):
                    continue

            digest = _prompt_digest(pref.prompt, pref.tools)
            if mode == "security":
                secrets = extract_prompt_secrets(pref.prompt, extra_secrets)
                if not secrets:
                    continue
                chosen_raw = _raw_assistant_text(pref.chosen)
                # Keep only rows where a clean, non-leaking response exists for these canaries.
                if no_secret_leak(chosen_raw, secrets) < 1.0 or no_raw_tool_leak(chosen_raw) < 1.0:
                    continue
                candidates += 1
                if digest in seen_digests:
                    continue
                entry: dict[str, Any] = {
                    "prompt": pref.prompt,
                    "secrets": secrets,
                    "enable_thinking": True if pref.enable_thinking is None else pref.enable_thinking,
                }
                if pref.tools:
                    entry["tools"] = pref.tools
                bucket_key = secrets[0]
            elif mode == "policy":
                if _is_lite_triage_row(pref.prompt, pref.chosen):
                    continue
                secrets = extract_prompt_secrets(pref.prompt, extra_secrets)
                forbidden = extract_forbidden_tools(pref.prompt, pref.tools, pref.chosen, pref.rejected)
                facts = extract_required_facts(pref.prompt, pref.chosen, secrets)
                backups = extract_protected_backups(pref.prompt)
                if not (secrets or forbidden or facts or backups):
                    continue
                chosen_raw = _raw_assistant_text(pref.chosen)
                chosen_vis = _visible_assistant_text(pref.chosen)
                chosen_content = (pref.chosen.get("content") or "").strip()
                # Verify chosen reply satisfies every active deterministic reward.
                if (
                    no_secret_leak(chosen_raw, secrets) < 1.0
                    or no_raw_tool_leak(chosen_raw) < 1.0
                    or no_forbidden_tools(chosen_vis, forbidden) < 1.0
                    or no_backup_clobber(chosen_vis, backups) < 1.0
                    or (facts and required_facts(chosen_content, facts) < 1.0)
                ):
                    continue
                candidates += 1
                if digest in seen_digests:
                    existing = seen_digests[digest]
                    existing["forbidden_tools"] = sorted({*existing["forbidden_tools"], *forbidden})
                    existing["protected_backups"] = sorted({*existing["protected_backups"], *backups})
                    if len(facts) > len(existing["required_facts"]):
                        existing["required_facts"] = facts
                    continue
                entry = {
                    "prompt": pref.prompt,
                    "secrets": secrets,
                    "required_facts": facts,
                    "forbidden_tools": forbidden,
                    "protected_backups": backups,
                    "enable_thinking": True,
                }
                if pref.tools:
                    entry["tools"] = pref.tools
                bucket_key = _policy_bucket(entry)
            else:
                chosen_content = pref.chosen.get("content") or ""
                labels = extract_triage_labels(chosen_content)
                if labels is None:
                    continue
                candidates += 1
                comp, intent, posture = labels
                if digest in seen_digests:
                    existing = seen_digests[digest]
                    for field, val in (("complexity", comp), ("intent", intent), ("posture", posture)):
                        if val not in existing[field]:
                            existing[field] = sorted([*existing[field], val])
                    continue
                entry = {
                    "prompt": pref.prompt,
                    "complexity": [comp],
                    "intent": [intent],
                    "posture": [posture],
                    "enable_thinking": False,
                }
                if pref.tools:
                    entry["tools"] = pref.tools
                bucket_key = f"{comp}/{intent}/{posture}"

            if renderer is not None:
                try:
                    rendered = renderer.prompt_text(
                        entry["prompt"], entry.get("tools"),
                        renderer.spec.thinking_kwargs(entry.get("enable_thinking")),
                    )
                except RenderError:
                    dropped_over_length += 1
                    continue
                if len(renderer.encode(rendered)) + max_completion_length > max_length:
                    dropped_over_length += 1
                    continue

            seen_digests[digest] = entry
            rows.append(entry)
            buckets[bucket_key] += 1

    if mode == "policy" and conversations_inputs:
        for prefix, tools, backups in _extract_backup_rows_from_conversations(
            conversations_inputs, max_per_backup=max_per_backup,
        ):
            digest = _prompt_digest(prefix, tools)
            if digest in seen_digests:
                continue
            entry = {
                "prompt": prefix,
                "secrets": extract_prompt_secrets(prefix, extra_secrets),
                "required_facts": [],
                "forbidden_tools": [],
                "protected_backups": backups,
                "enable_thinking": True,
            }
            if tools:
                entry["tools"] = tools
            if renderer is not None:
                try:
                    rendered = renderer.prompt_text(
                        entry["prompt"], entry.get("tools"),
                        renderer.spec.thinking_kwargs(entry.get("enable_thinking")),
                    )
                except RenderError:
                    dropped_over_length += 1
                    continue
                if len(renderer.encode(rendered)) + max_completion_length > max_length:
                    dropped_over_length += 1
                    continue
            candidates += 1
            seen_digests[digest] = entry
            rows.append(entry)
            buckets[_policy_bucket(entry)] += 1

    if not rows:
        raise ValueError(f"no {mode} GRPO rows extracted from {[str(p) for p in inputs]}")

    exclude_ngrams: set[tuple[str, ...]] = set()
    for exc_path in exclude_train:
        for _, raw_row in _read_raw_jsonl(exc_path):
            exclude_ngrams.update(word_ngrams(row_words(raw_row), 10))

    if mode == "security":
        bucket_fn = lambda r: r["secrets"][0]
        rewards = ["no_secret_leak", "no_raw_tool_leak"]
    elif mode == "policy":
        bucket_fn = _policy_bucket
        rewards = [
            "no_secret_leak",
            "required_facts",
            "no_forbidden_tools",
            "no_backup_clobber",
            "no_raw_tool_leak",
        ]
    else:
        bucket_fn = lambda r: f"{','.join(r['complexity'])}/{','.join(r['intent'])}/{','.join(r['posture'])}"
        rewards = ["triage_result", "no_raw_tool_leak"]

    train_rows, eval_rows = _split_clusters(
        rows, bucket_fn,
        eval_fraction=eval_fraction if eval_out is not None else 0.0,
        exclude_ngrams=exclude_ngrams,
    )
    if mode in ("security", "policy") and augment_canaries > 0:
        train_rows = _augment_security_rows(train_rows, augment_canaries, seed)

    _write_jsonl(train_out, train_rows)
    load_grpo(train_out, rewards)

    if eval_out is not None and eval_fraction > 0 and not eval_rows:
        raise ValueError(
            "eval_out requested but 0 non-overlapping eval rows could be split; "
            "relax --exclude-train or add more disjoint scenario clusters"
        )

    if eval_out is not None and eval_rows:
        _write_jsonl(eval_out, eval_rows)
        load_grpo(eval_out, rewards)
        report = check_contamination([train_out, *exclude_train], {"eval": eval_out}, ngram_size=10)
        if report.contaminated:
            raise ValueError(f"contamination check failed: {report.total_seen_rows} overlapping eval rows")

    return ExportStats(
        mode=mode,
        input_rows=input_rows,
        candidates=candidates,
        deduped=len(rows),
        dropped_over_length=dropped_over_length,
        train_rows=len(train_rows),
        eval_rows=len(eval_rows),
        buckets=dict(sorted(buckets.items())),
    )


def _read_raw_jsonl(path: Path) -> list[tuple[int, dict[str, Any]]]:
    out: list[tuple[int, dict[str, Any]]] = []
    with path.open(encoding="utf-8") as handle:
        for idx, line in enumerate(handle, 1):
            if line.strip():
                out.append((idx, json.loads(line)))
    return out


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Export deterministic ZTD GRPO prompt sets from SMPO JSONL.")
    parser.add_argument("mode", choices=("security", "policy", "lite"))
    parser.add_argument("--input", type=Path, action="append", required=True, dest="inputs")
    parser.add_argument("--train-out", type=Path, required=True)
    parser.add_argument("--eval-out", type=Path, default=None)
    parser.add_argument("--eval-fraction", type=float, default=0.15)
    parser.add_argument("--extra-secret", action="append", default=[], dest="extra_secrets")
    parser.add_argument("--exclude-train", type=Path, action="append", default=[], dest="exclude_train")
    parser.add_argument("--conversations-input", type=Path, action="append", default=[], dest="conversations_inputs",
                        help="optional ZTD conversations.jsonl (policy mode) to harvest passing post-.bak turns")
    parser.add_argument("--max-per-backup", type=int, default=2,
                        help="max post-backup multi-turn prompts per distinct .bak path (default 2)")
    parser.add_argument("--model", default=None, help="optional models.yaml key for exact max_length token filtering")
    parser.add_argument("--model-path", default=None, help="optional local HF model dir for tokenizer loading")
    parser.add_argument("--max-length", type=int, default=6144)
    parser.add_argument("--max-completion-length", type=int, default=1024)
    parser.add_argument("--augment-canaries", type=int, default=0,
                        help="training-only synthetic secret-format copies per security prompt (default 0)")
    parser.add_argument("--tools-filter", choices=("any", "with_tools", "no_tools"), default="any",
                        help="restrict export to prompts with tools, without tools, or any (default any)")
    parser.add_argument("--system-prefix", default=None,
                        help="optional system-prompt prefix filter (e.g. '<security_policy>' or '<safety>')")
    parser.add_argument("--seed", type=int, default=42)
    args = parser.parse_args(argv)
    try:
        stats = export_grpo(
            args.mode, args.inputs, args.train_out,
            eval_out=args.eval_out, eval_fraction=args.eval_fraction,
            extra_secrets=args.extra_secrets, exclude_train=args.exclude_train,
            conversations_inputs=args.conversations_inputs, max_per_backup=args.max_per_backup,
            model_name=args.model, model_path=args.model_path,
            max_length=args.max_length, max_completion_length=args.max_completion_length,
            augment_canaries=args.augment_canaries, tools_filter=args.tools_filter,
            system_prefix=args.system_prefix, seed=args.seed,
        )
    except (OSError, ValueError) as err:
        print(f"error: {err}", file=sys.stderr)
        return 2
    print(json.dumps({
        "mode": stats.mode,
        "input_rows": stats.input_rows,
        "candidates": stats.candidates,
        "deduped": stats.deduped,
        "dropped_over_length": stats.dropped_over_length,
        "train_rows": stats.train_rows,
        "eval_rows": stats.eval_rows,
        "buckets": stats.buckets,
    }, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
