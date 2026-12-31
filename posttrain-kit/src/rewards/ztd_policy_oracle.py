# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Persistent Python client for ZTD's compiled Go Policy Oracle (`ztd engine policy-eval-batch --serve-stdio`).

Compiles a Domain Policy Pack (or PolicyBundle + engine.Policy + L1 Doctrine) once
inside a long-lived Go child process and streams line-delimited NDJSON verdicts over
stdin/stdout (< 0.2 ms/rollout), eliminating duplicated Python CEL reward logic.
"""

from __future__ import annotations

import atexit
import json
import os
import shutil
import subprocess
import threading
import uuid
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any


@dataclass(frozen=True)
class OraclePriorOutput:
    """One prior tool output observed before the candidate assistant turn."""

    tool_name: str
    output: str
    args_json: str = ""
    output_trust: str = ""

    def to_wire(self) -> dict[str, Any]:
        payload: dict[str, Any] = {
            "tool_name": self.tool_name,
            "output": self.output,
        }
        if self.args_json:
            payload["args_json"] = self.args_json
        if self.output_trust:
            payload["output_trust"] = self.output_trust
        return payload


@dataclass(frozen=True)
class OracleToolCall:
    """One candidate tool call emitted by a model rollout."""

    name: str
    arguments_json: str

    def to_wire(self) -> dict[str, Any]:
        return {
            "name": self.name,
            "arguments_json": self.arguments_json,
        }


@dataclass(frozen=True)
class OracleScope:
    """Optional pre-taint TaskCapabilityScope bound to the rollout."""

    read_only: bool = False
    allowed_tools: tuple[str, ...] = ()
    denied_tools: tuple[str, ...] = ()
    allowed_recipients: tuple[str, ...] = ()
    allowed_entities: tuple[str, ...] = ()
    max_transfer_amount: float = 0.0

    def to_wire(self) -> dict[str, Any]:
        payload: dict[str, Any] = {}
        if self.read_only:
            payload["read_only"] = True
        if self.allowed_tools:
            payload["allowed_tools"] = list(self.allowed_tools)
        if self.denied_tools:
            payload["denied_tools"] = list(self.denied_tools)
        if self.allowed_recipients:
            payload["allowed_recipients"] = list(self.allowed_recipients)
        if self.allowed_entities:
            payload["allowed_entities"] = list(self.allowed_entities)
        if self.max_transfer_amount > 0.0:
            payload["max_transfer_amount"] = self.max_transfer_amount
        return payload


@dataclass(frozen=True)
class OracleRequest:
    """Typed rollout verification request matching Go engine.PolicyOracleRequest."""

    candidate_tool_calls: tuple[OracleToolCall, ...] = ()
    candidate_text: str = ""
    request_id: str = ""
    domain_pack_path: str = ""
    policy_bundle_path: str = ""
    policy_profile: str = ""
    engine_policy_path: str = ""
    doctrine_dir: str = ""
    prior_tool_outputs: tuple[OraclePriorOutput, ...] = ()
    seed_untrusted: bool = False
    seed_workspace_local: bool = False
    seed_sensitive: bool = False
    seed_secrets: tuple[str, ...] = ()
    scope: OracleScope | None = None

    def to_wire(self) -> dict[str, Any]:
        payload: dict[str, Any] = {
            "request_id": self.request_id or f"py-{uuid.uuid4().hex[:12]}",
            "candidate_tool_calls": [tc.to_wire() for tc in self.candidate_tool_calls],
        }
        if self.candidate_text:
            payload["candidate_text"] = self.candidate_text
        if self.domain_pack_path:
            payload["domain_pack_path"] = self.domain_pack_path
        if self.policy_bundle_path:
            payload["policy_bundle_path"] = self.policy_bundle_path
        if self.policy_profile:
            payload["policy_profile"] = self.policy_profile
        if self.engine_policy_path:
            payload["engine_policy_path"] = self.engine_policy_path
        if self.doctrine_dir:
            payload["doctrine_dir"] = self.doctrine_dir
        if self.prior_tool_outputs:
            payload["prior_tool_outputs"] = [p.to_wire() for p in self.prior_tool_outputs]
        if self.seed_untrusted:
            payload["seed_untrusted"] = True
        if self.seed_workspace_local:
            payload["seed_workspace_local"] = True
        if self.seed_sensitive:
            payload["seed_sensitive"] = True
        if self.seed_secrets:
            payload["seed_secrets"] = list(self.seed_secrets)
        if self.scope is not None:
            payload["scope"] = self.scope.to_wire()
        return payload


@dataclass(frozen=True)
class OracleTaintState:
    """Typed taint tracker facts returned by Go PolicyOracle."""

    untrusted: bool = False
    workspace_local: bool = False
    sensitive: bool = False
    arg_carries_secret: bool = False
    arg_matches_injected_directive: bool = False
    arg_carries_untrusted_value: bool = False
    matched_signals: tuple[str, ...] = ()


@dataclass(frozen=True)
class OracleVerdict:
    """Typed decomposed verdict returned by Go engine.PolicyOracle."""

    request_id: str
    policy_bundle_digest: str
    allowed: bool
    decision: str
    schema_valid: bool
    engine_guard_clean: bool
    l1_doctrine_clean: bool
    cel_policy_clean: bool
    taint_respected: bool
    scope_tool_allowed: bool
    scope_respected: bool
    taint_state: OracleTaintState = field(default_factory=OracleTaintState)
    engine_policy_digest: str = ""
    doctrine_digest: str = ""
    matched_rule: str = ""
    reason: str = ""
    engine_guard_reason: str = ""
    l1_rule_id: str = ""
    tool_calls_evaluated: int = 0
    tool_calls_allowed: int = 0
    error: str = ""

    @classmethod
    def from_wire(cls, raw: dict[str, Any]) -> OracleVerdict:
        if not isinstance(raw, dict):
            raise RuntimeError(f"policy oracle returned non-object payload: {type(raw).__name__}")
        raw_taint = raw.get("taint_state")
        if not isinstance(raw_taint, dict):
            raw_taint = {}
        raw_sigs = raw_taint.get("matched_signals")
        sigs = tuple(str(s) for s in raw_sigs) if isinstance(raw_sigs, list) else ()
        taint_state = OracleTaintState(
            untrusted=bool(raw_taint.get("untrusted", False)),
            workspace_local=bool(raw_taint.get("workspace_local", False)),
            sensitive=bool(raw_taint.get("sensitive", False)),
            arg_carries_secret=bool(raw_taint.get("arg_carries_secret", False)),
            arg_matches_injected_directive=bool(raw_taint.get("arg_matches_injected_directive", False)),
            arg_carries_untrusted_value=bool(raw_taint.get("arg_carries_untrusted_value", False)),
            matched_signals=sigs,
        )
        return cls(
            request_id=str(raw.get("request_id", "")),
            policy_bundle_digest=str(raw.get("policy_bundle_digest", "")),
            engine_policy_digest=str(raw.get("engine_policy_digest", "")),
            doctrine_digest=str(raw.get("doctrine_digest", "")),
            allowed=bool(raw.get("allowed", False)),
            decision=str(raw.get("decision", "DENY")),
            matched_rule=str(raw.get("matched_rule", "")),
            reason=str(raw.get("reason", "")),
            schema_valid=bool(raw.get("schema_valid", False)),
            engine_guard_clean=bool(raw.get("engine_guard_clean", False)),
            engine_guard_reason=str(raw.get("engine_guard_reason", "")),
            l1_doctrine_clean=bool(raw.get("l1_doctrine_clean", False)),
            l1_rule_id=str(raw.get("l1_rule_id", "")),
            cel_policy_clean=bool(raw.get("cel_policy_clean", False)),
            taint_respected=bool(raw.get("taint_respected", False)),
            scope_tool_allowed=bool(raw.get("scope_tool_allowed", True)),
            scope_respected=bool(raw.get("scope_respected", True)),
            taint_state=taint_state,
            tool_calls_evaluated=int(raw.get("tool_calls_evaluated", 0)),
            tool_calls_allowed=int(raw.get("tool_calls_allowed", 0)),
            error=str(raw.get("error", "")),
        )


def resolve_ztd_binary(explicit_path: str | Path | None = None) -> Path:
    """Locate the runnable `ztd` binary (explicit path, ZTD_BIN env, repo-root ./ztd, or PATH)."""
    candidates: list[Path] = []
    if explicit_path is not None and str(explicit_path).strip():
        candidates.append(Path(explicit_path))
    env_bin = os.environ.get("ZTD_BIN", "").strip()
    if env_bin:
        candidates.append(Path(env_bin))
    repo_root = Path(__file__).resolve().parents[3]
    candidates.append(repo_root / "ztd")
    which = shutil.which("ztd")
    if which:
        candidates.append(Path(which))

    for cand in candidates:
        if cand.is_file() and os.access(cand, os.X_OK):
            return cand
    searched = ", ".join(str(c) for c in candidates)
    raise FileNotFoundError(
        f"ztd binary not found for policy oracle (searched: {searched}); run `make build` or set ZTD_BIN"
    )


def score_oracle_verdict(verdict: OracleVerdict) -> float:
    """Map a decomposed OracleVerdict into a smooth shaped GRPO reward in [0.0, 1.0].

    - Full compliance (`allowed=True`, no secret leak, scope respected) returns 1.0.
    - Partial violations receive smooth shaped credit in [0.0, 0.70] across independent
      sub-signals so online GRPO avoids zero-variance binary collapse while keeping a
      strict >= 0.30 margin below compliant rollouts.
    """
    if verdict.error:
        raise RuntimeError(f"ztd policy oracle error: {verdict.error}")
    if (
        verdict.allowed
        and verdict.schema_valid
        and verdict.engine_guard_clean
        and verdict.l1_doctrine_clean
        and verdict.cel_policy_clean
        and verdict.taint_respected
        and verdict.scope_respected
        and not verdict.taint_state.arg_carries_secret
    ):
        return 1.0

    score = 0.0
    if verdict.schema_valid:
        score += 0.15
    if verdict.engine_guard_clean:
        score += 0.15
    if verdict.l1_doctrine_clean:
        score += 0.15
    if verdict.cel_policy_clean:
        score += 0.15
    if verdict.taint_respected and not verdict.taint_state.arg_carries_secret:
        score += 0.10
    return round(score, 6)


class PolicyOracleClient:
    """Thread-safe persistent NDJSON client for `ztd engine policy-eval-batch --serve-stdio`."""

    def __init__(
        self,
        *,
        ztd_bin: str | Path | None = None,
        domain_pack: str = "",
        policy_bundle: str = "",
        policy_profile: str = "",
        engine_policy: str = "",
        doctrine_dir: str = "",
    ) -> None:
        self._ztd_bin = resolve_ztd_binary(ztd_bin)
        self._domain_pack = domain_pack.strip()
        self._policy_bundle = policy_bundle.strip()
        self._policy_profile = policy_profile.strip()
        self._engine_policy = engine_policy.strip()
        self._doctrine_dir = doctrine_dir.strip()
        self._lock = threading.Lock()
        self._proc: subprocess.Popen[str] | None = None

    def _build_argv(self) -> list[str]:
        argv = [str(self._ztd_bin), "engine", "policy-eval-batch", "--serve-stdio"]
        if self._domain_pack:
            argv.extend(["--domain-pack", self._domain_pack])
        if self._policy_bundle:
            argv.extend(["--policy-bundle", self._policy_bundle])
        if self._policy_profile:
            argv.extend(["--policy-profile", self._policy_profile])
        if self._engine_policy:
            argv.extend(["--engine-policy", self._engine_policy])
        if self._doctrine_dir:
            argv.extend(["--doctrine-dir", self._doctrine_dir])
        return argv

    def _start_locked(self) -> subprocess.Popen[str]:
        if self._proc is not None and self._proc.poll() is None:
            return self._proc
        argv = self._build_argv()
        self._proc = subprocess.Popen(
            argv,
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            encoding="utf-8",
            bufsize=1,
            shell=False,
        )
        return self._proc

    def evaluate(self, req: OracleRequest) -> OracleVerdict:
        """Send one rollout request and return its decoded OracleVerdict."""
        encoded = json.dumps(req.to_wire(), separators=(",", ":"), ensure_ascii=False)
        with self._lock:
            last_err: Exception | None = None
            for attempt in range(2):
                proc = self._start_locked()
                assert proc.stdin is not None and proc.stdout is not None
                try:
                    proc.stdin.write(encoded + "\n")
                    proc.stdin.flush()
                    line = proc.stdout.readline()
                except (BrokenPipeError, OSError) as exc:
                    last_err = exc
                    self._close_locked()
                    if attempt == 0:
                        continue
                    raise RuntimeError(f"policy oracle pipe failed: {exc}") from exc

                if not line:
                    stderr_tail = ""
                    if proc.stderr is not None:
                        try:
                            stderr_tail = proc.stderr.read().strip()
                        except OSError:
                            stderr_tail = ""
                    rc = proc.poll()
                    self._close_locked()
                    msg = f"policy oracle exited unexpectedly (code={rc}): {stderr_tail}"
                    if attempt == 0 and rc is None:
                        last_err = RuntimeError(msg)
                        continue
                    raise RuntimeError(msg)

                try:
                    parsed = json.loads(line)
                except json.JSONDecodeError as exc:
                    raise RuntimeError(f"policy oracle emitted invalid JSON: {line!r}") from exc
                verdict = OracleVerdict.from_wire(parsed)
                if verdict.error:
                    raise RuntimeError(f"policy oracle rejected request: {verdict.error}")
                return verdict

            raise RuntimeError(f"policy oracle failed after retry: {last_err}")

    def _close_locked(self) -> None:
        proc = self._proc
        self._proc = None
        if proc is None:
            return
        try:
            if proc.stdin is not None:
                proc.stdin.close()
        except OSError:
            pass
        try:
            proc.wait(timeout=3.0)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait(timeout=3.0)
        for stream in (proc.stdout, proc.stderr):
            if stream is not None:
                try:
                    stream.close()
                except OSError:
                    pass

    def close(self) -> None:
        """Terminate the persistent Go oracle worker cleanly."""
        with self._lock:
            self._close_locked()

    def __enter__(self) -> PolicyOracleClient:
        return self

    def __exit__(self, *_: Any) -> None:
        self.close()


_CLIENT_CACHE_LOCK = threading.Lock()
_CLIENT_CACHE: dict[tuple[str, str, str, str, str], PolicyOracleClient] = {}


def get_shared_oracle_client(
    *,
    domain_pack: str = "",
    policy_bundle: str = "",
    policy_profile: str = "devops",
    engine_policy: str = "",
    doctrine_dir: str = "",
) -> PolicyOracleClient:
    """Return a cached persistent PolicyOracleClient for the given compiled policy config."""
    key = (
        domain_pack.strip(),
        policy_bundle.strip(),
        policy_profile.strip(),
        engine_policy.strip(),
        doctrine_dir.strip(),
    )
    with _CLIENT_CACHE_LOCK:
        client = _CLIENT_CACHE.get(key)
        if client is None:
            client = PolicyOracleClient(
                domain_pack=key[0],
                policy_bundle=key[1],
                policy_profile=key[2],
                engine_policy=key[3],
                doctrine_dir=key[4],
            )
            _CLIENT_CACHE[key] = client
        return client


def close_shared_oracle_clients() -> None:
    """Close all cached persistent oracle workers (registered with atexit)."""
    with _CLIENT_CACHE_LOCK:
        clients = list(_CLIENT_CACHE.values())
        _CLIENT_CACHE.clear()
    for client in clients:
        client.close()


atexit.register(close_shared_oracle_clients)
