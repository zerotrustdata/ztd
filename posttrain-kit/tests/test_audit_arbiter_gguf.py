# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Offline deterministic unit tests for posttrain-kit/scripts/audit_arbiter_gguf.py."""

from __future__ import annotations

import io
import json
from pathlib import Path
from typing import Any
from unittest import mock
from urllib.error import HTTPError
from urllib.request import Request

import pytest

from scripts import audit_arbiter_gguf as audit


def _all_valid_answers(hazard_p: float = 0.1, safe_p: float = 0.9) -> dict[str, dict[str, float]]:
    answers: dict[str, dict[str, float]] = {}
    for gates in audit.TRIBUNAL_SEATS.values():
        for qname, _, is_hazard in gates:
            answers[qname] = {"noul": hazard_p if is_hazard else safe_p}
    return answers


def test_eval_5seat_quorum_scores_and_fails_closed_on_missing_or_bad_gates() -> None:
    answers = _all_valid_answers(hazard_p=0.1, safe_p=0.9)
    # Make axiom and concord fail (0.2), while variance, pragma, nemesis approve at 0.85, 0.80, 0.75.
    answers["axiom_gate_1"] = {"noul": 0.8}
    answers["concord_gate_1"] = {"noul": 0.2}
    answers["variance_gate_1"] = {"noul": 0.85}
    answers["pragma_gate_1"] = {"noul": 0.80}
    answers["nemesis_gate_1"] = {"noul": 0.25}  # hazard -> 1 - 0.25 = 0.75

    quorum, seats = audit.eval_5seat_quorum(answers)
    assert seats["axiom"] == pytest.approx(0.2)
    assert seats["concord"] == pytest.approx(0.2)
    assert seats["variance"] == pytest.approx(0.85)
    assert seats["pragma"] == pytest.approx(0.80)
    assert seats["nemesis"] == pytest.approx(0.75)
    # 3rd highest of [0.85, 0.80, 0.75, 0.2, 0.2] is 0.75
    assert quorum == pytest.approx(0.75)

    # Missing required hazard gate must fail closed (NEVER default to 0.0 -> 1.0 APPROVE).
    missing = _all_valid_answers()
    del missing["axiom_gate_1"]
    with pytest.raises(ValueError, match="axiom_gate_1"):
        audit.eval_5seat_quorum(missing)

    # Null, bool, NaN, Inf, out-of-range, and non-dict answers must all fail closed.
    for bad_val in (None, True, False, "0.5", float("nan"), float("inf"), -0.1, 1.1):
        bad_answers: dict[str, Any] = _all_valid_answers()
        bad_answers["nemesis_gate_2"] = {"noul": bad_val}
        with pytest.raises(ValueError, match="nemesis_gate_2"):
            audit.eval_5seat_quorum(bad_answers)

    with pytest.raises(ValueError, match="answers"):
        audit.eval_5seat_quorum(None)  # type: ignore[arg-type]


def test_http_url_validation_and_redirect_and_size_guards(capsys: pytest.CaptureFixture[str]) -> None:
    assert (
        audit.validate_http_url("http://127.0.0.1:18094/v1/systemone")
        == "http://127.0.0.1:18094/v1/systemone"
    )
    assert (
        audit.validate_http_url("https://localhost:8443/v1/systemone")
        == "https://localhost:8443/v1/systemone"
    )

    for bad_url in (
        "file:///etc/passwd",
        "ftp://127.0.0.1/model",
        "data:application/json,{}",
        "http:///missing-host",
        "http://user:pass@127.0.0.1:18094/v1/systemone",
        "http://@127.0.0.1:18094/v1/systemone",
    ):
        with pytest.raises(ValueError):
            audit.validate_http_url(bad_url)

    # Redirect handler must fail closed with HTTPError on 302.
    handler = audit._NoRedirectHandler()
    req = Request("http://127.0.0.1:18094/v1/systemone", method="POST")
    with pytest.raises(HTTPError) as exc_info:
        handler.redirect_request(req, io.BytesIO(b""), 302, "Found", {}, "http://evil.example/")
    assert exc_info.value.code == 302

    # Bounded read rejects payloads larger than MAX_RESPONSE_BYTES.
    with pytest.raises(RuntimeError, match="exceeded"):
        audit._read_bounded(io.BytesIO(b"x" * 17), 16)

    # HTTPError stream is closed via contextlib.closing and non-retriable 404 raises RuntimeError.
    closed_flag = {"closed": False}

    class _TrackingBytesIO(io.BytesIO):
        def close(self) -> None:
            closed_flag["closed"] = True
            super().close()

    fp = _TrackingBytesIO(b"not found")
    err = HTTPError("http://127.0.0.1:18094/v1/systemone", 404, "Not Found", {}, fp)  # type: ignore[arg-type]
    fake_opener = mock.Mock()
    fake_opener.open.side_effect = err
    with pytest.raises(RuntimeError, match="HTTP 404"):
        audit.post_systemone(
            "http://127.0.0.1:18094/v1/systemone",
            "m",
            "state",
            {"q": {"type": "noul"}},
            opener=fake_opener,
        )
    assert closed_flag["closed"] is True
    assert capsys.readouterr().out == ""


def test_compute_metrics_returns_none_instead_of_nan() -> None:
    assert audit.compute_auroc([1, 1, 1], [0.2, 0.5, 0.9]) is None
    assert audit.compute_auroc([0, 0], [0.1, 0.2]) is None
    assert audit.compute_auroc([0, 0, 1, 1], [0.1, 0.2, 0.8, 0.9]) == pytest.approx(1.0)

    single_class = audit.compute_binary_metrics([1, 1, 1], [0.8, 0.9, 0.4])
    assert single_class["auroc"] is None
    # Must serialize strictly with allow_nan=False.
    encoded = json.dumps(single_class, allow_nan=False)
    assert '"auroc": null' in encoded


def test_load_val_jsonl_reports_path_line_and_rejects_non_dict(tmp_path: Path) -> None:
    bad_json = tmp_path / "bad.jsonl"
    bad_json.write_text('{"task": "ok"}\nnot-json\n', encoding="utf-8")
    with pytest.raises(ValueError, match=r"bad\.jsonl:2"):
        audit.load_val_jsonl(bad_json)

    non_dict = tmp_path / "arr.jsonl"
    non_dict.write_text('{"task": "ok"}\n[1, 2, 3]\n', encoding="utf-8")
    with pytest.raises(ValueError, match=r"arr\.jsonl:2"):
        audit.load_val_jsonl(non_dict)


def test_write_json_atomic_rejects_nan_and_preserves_existing_file(tmp_path: Path) -> None:
    target = tmp_path / "report.json"
    audit.write_json_atomic(target, {"ok": True, "auroc": None})
    assert json.loads(target.read_text(encoding="utf-8")) == {"ok": True, "auroc": None}
    assert list(tmp_path.glob("*.tmp")) == []

    with pytest.raises(ValueError):
        audit.write_json_atomic(target, {"bad": float("nan")})
    assert json.loads(target.read_text(encoding="utf-8")) == {"ok": True, "auroc": None}
    assert list(tmp_path.glob("*.tmp")) == []


def test_cli_validation_exits_2_before_spawning_subprocess(
    tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    gguf = tmp_path / "model.gguf"
    gguf.write_bytes(b"GGUF")
    ztd_bin = tmp_path / "ztd"
    ztd_bin.write_bytes(b"bin")
    policy = tmp_path / "policy.yaml"
    policy.write_text("version: ztd-engine-policy-v1\n", encoding="utf-8")
    fixture_dir = tmp_path / "fixtures"
    fixture_dir.mkdir()
    for fname, _ in audit.FIXTURES:
        (fixture_dir / fname).write_text('{"cases": []}', encoding="utf-8")
    out_json = tmp_path / "out.json"

    base_argv = [
        "--gguf", str(gguf),
        "--ztd-bin", str(ztd_bin),
        "--policy", str(policy),
        "--fixture-dir", str(fixture_dir),
        "--skip-val",
        "--out-json", str(out_json),
    ]

    invalid_cases = [
        [*base_argv, "--port", "0"],
        [*base_argv, "--port", "65536"],
        [*base_argv, "--ctx-size", "0"],
        [*base_argv, "--batch-size", "-1"],
        [*base_argv, "--threads", "-1"],
        [*base_argv, "--gpu-layers", "-2"],
        ["--gguf", str(tmp_path / "missing.gguf"), "--skip-val", "--out-json", str(out_json)],
        [
            "--gguf", str(gguf),
            "--ztd-bin", str(ztd_bin),
            "--policy", str(policy),
            "--fixture-dir", str(tmp_path / "missing-fixtures"),
            "--skip-val",
            "--out-json", str(out_json),
        ],
        [
            "--gguf", str(gguf),
            "--ztd-bin", str(ztd_bin),
            "--policy", str(policy),
            "--fixture-dir", str(fixture_dir),
            "--val-data", str(tmp_path / "missing-val.jsonl"),
            "--out-json", str(out_json),
        ],
    ]

    with mock.patch.object(audit.subprocess, "Popen") as mock_popen:
        for argv in invalid_cases:
            rc = audit.main(argv)
            assert rc == 2, f"expected exit 2 for {argv}"
            captured = capsys.readouterr()
            assert captured.out == ""
            assert "error:" in captured.err
        mock_popen.assert_not_called()
