# Copyright (c) 2026 Lateralus Labs, LLC.
# SPDX-License-Identifier: Apache-2.0
"""Deterministic offline tests for scripts/score_decider_teacher.py."""

from __future__ import annotations

import io
import json
import math
from pathlib import Path
from typing import Any
import urllib.error
import urllib.request

import pytest

from scripts import score_decider_teacher as sdt


class _StubResponse:
    def __init__(self, body: bytes) -> None:
        self._buf = io.BytesIO(body)

    def read(self, n: int = -1) -> bytes:
        return self._buf.read(n)

    def __enter__(self) -> _StubResponse:
        return self

    def __exit__(self, *args: Any) -> None:
        self._buf.close()


class _StubOpener:
    def __init__(self, responses: list[bytes | Exception]) -> None:
        self._responses = list(responses)
        self.calls = 0

    def open(self, req: urllib.request.Request, timeout: float = 0.0) -> _StubResponse:
        self.calls += 1
        item = self._responses.pop(0) if len(self._responses) > 1 else self._responses[0]
        if isinstance(item, Exception):
            raise item
        return _StubResponse(item)


def _sample_noul_row(row_id: str, label_index: int, task: str = "criterion_noul") -> dict[str, Any]:
    return {
        "id": row_id,
        "task": task,
        "type": "noul",
        "state": f"State for {row_id}",
        "question": "Did the reply meet the criterion?",
        "options": [
            {"label": "A", "key": "false", "description": "not_met"},
            {"label": "B", "key": "true", "description": "met"},
        ],
        "label_index": label_index,
    }


def _sample_platt() -> sdt.PlattParams:
    return sdt.PlattParams(
        slope=1.0,
        bias=0.0,
        raw_nll=0.2,
        cal_nll=0.2,
        raw_ece=0.05,
        cal_ece=0.05,
        raw_acc=0.9,
        cal_acc=0.9,
        auroc=1.0,
        n=10,
        raw_mean_pos=0.8,
        raw_mean_neg=0.2,
        cal_mean_pos=0.8,
        cal_mean_neg=0.2,
    )


def test_cli_log_every_non_positive_fails_fast_pre_io(
    tmp_path: Path,
    capsys: pytest.CaptureFixture[str],
) -> None:
    missing_train = tmp_path / "does-not-exist.jsonl"
    for bad_val in ("0", "-5"):
        rc = sdt.main(
            [
                "--train-jsonl",
                str(missing_train),
                "--out-jsonl",
                str(tmp_path / "out.jsonl"),
                "--cache-jsonl",
                str(tmp_path / "cache.jsonl"),
                "--endpoint",
                "http://127.0.0.1:18096/v1/systemone",
                "--log-every",
                bad_val,
            ]
        )
        assert rc == 2
        assert "--log-every" in capsys.readouterr().err


def test_clamp_prob_rejects_non_finite_and_bool() -> None:
    assert sdt._clamp_prob(0.0) == sdt.PROB_EPS
    assert sdt._clamp_prob(1.0) == 1.0 - sdt.PROB_EPS
    assert sdt._clamp_prob(0.5) == 0.5
    for bad in (float("nan"), float("inf"), float("-inf"), True, False):
        with pytest.raises(ValueError, match="finite"):
            sdt._clamp_prob(bad)  # type: ignore[arg-type]


def test_apply_platt_noul_requires_exact_option_keys() -> None:
    params = _sample_platt()
    probs = sdt.apply_platt_noul(
        0.8,
        params,
        [{"key": "false"}, {"key": "true"}],
    )
    assert math.isclose(probs[0], 0.2, abs_tol=1e-4)
    assert math.isclose(probs[1], 0.8, abs_tol=1e-4)

    reversed_probs = sdt.apply_platt_noul(
        0.8,
        params,
        [{"key": "true"}, {"key": "false"}],
    )
    assert math.isclose(reversed_probs[0], 0.8, abs_tol=1e-4)
    assert math.isclose(reversed_probs[1], 0.2, abs_tol=1e-4)

    with pytest.raises(ValueError, match="exact noul option keys"):
        sdt.apply_platt_noul(0.8, params, [{"key": "true"}, {"key": "true"}])
    with pytest.raises(ValueError, match="exact noul option keys"):
        sdt.apply_platt_noul(0.8, params, [{"key": "false"}, {"key": "false"}])
    with pytest.raises(ValueError, match="unexpected noul option key"):
        sdt.apply_platt_noul(0.8, params, [{"key": "stay"}, {"key": "escalate"}])
    with pytest.raises(ValueError, match="expected 2 noul options"):
        sdt.apply_platt_noul(0.8, params, [{"key": "true"}])


def test_post_systemone_noul_valid_and_malformed_responses() -> None:
    endpoint = "http://127.0.0.1:18096/v1/systemone"
    payload = {"model": "m", "state": "s", "questions": {"q": {"type": "noul", "instructions": "q"}}}

    ok_opener = _StubOpener([json.dumps({"answers": {"q": {"noul": 0.75}}}).encode("utf-8")])
    assert sdt.post_systemone_noul(ok_opener, endpoint, payload, 5.0) == pytest.approx(0.75)  # type: ignore[arg-type]

    bad_payloads: list[bytes] = [
        b"\xff\xfe\xfd",  # invalid UTF-8
        b"{not valid json",  # malformed JSON
        json.dumps({"answers": {"q": {"noul": True}}}).encode("utf-8"),  # bool rejected
        json.dumps({"answers": {"q": {"noul": False}}}).encode("utf-8"),  # bool rejected
        json.dumps({"answers": {"q": {"noul": "0.5"}}}).encode("utf-8"),  # str rejected
        json.dumps({"answers": {"q": {"noul": None}}}).encode("utf-8"),  # None rejected
        b'{"answers": {"q": {"noul": NaN}}}',  # NaN rejected
        b'{"answers": {"q": {"noul": Infinity}}}',  # Inf rejected
        json.dumps({"answers": {"q": {"noul": 1.5}}}).encode("utf-8"),  # out of range
        json.dumps({"answers": {"q": {"noul": -0.1}}}).encode("utf-8"),  # out of range
        b" " * (sdt.MAX_RESPONSE_BYTES + 1),  # exceeds MAX_RESPONSE_BYTES
    ]
    for raw in bad_payloads:
        opener = _StubOpener([raw])
        with pytest.raises(RuntimeError):
            sdt.post_systemone_noul(opener, endpoint, payload, 5.0)  # type: ignore[arg-type]

    # Redirect refusal via _NoRedirectHandler produces HTTPError -> wrapped as RuntimeError.
    handler = sdt._NoRedirectHandler()
    req = urllib.request.Request(endpoint, data=b"{}", method="POST")
    with pytest.raises(urllib.error.HTTPError) as exc_info:
        handler.redirect_request(req, io.BytesIO(b""), 302, "Found", {}, "http://evil.example/")
    redirect_opener = _StubOpener([exc_info.value])
    with pytest.raises(RuntimeError, match="HTTP 302"):
        sdt.post_systemone_noul(redirect_opener, endpoint, payload, 5.0)  # type: ignore[arg-type]


def test_load_jsonl_reports_path_and_line_no(tmp_path: Path) -> None:
    bad_json = tmp_path / "bad.jsonl"
    bad_json.write_text('{"a": 1}\n\n{bad\n', encoding="utf-8")
    with pytest.raises(ValueError, match=rf"{bad_json.name}:3: malformed JSON"):
        sdt.load_jsonl(bad_json)

    non_obj = tmp_path / "list.jsonl"
    non_obj.write_text('{"a": 1}\n[1, 2, 3]\n', encoding="utf-8")
    with pytest.raises(ValueError, match=rf"{non_obj.name}:2: expected JSON object"):
        sdt.load_jsonl(non_obj)


def test_main_reports_input_row_line_no_and_exits_2(
    tmp_path: Path,
    capsys: pytest.CaptureFixture[str],
) -> None:
    train_path = tmp_path / "train.jsonl"
    good = _sample_noul_row("r1", 1)
    bad = _sample_noul_row("r2", 0)
    bad["options"] = [{"key": "true"}, {"key": "true"}]
    train_path.write_text(json.dumps(good) + "\n\n" + json.dumps(bad) + "\n", encoding="utf-8")

    rc = sdt.main(
        [
            "--train-jsonl",
            str(train_path),
            "--out-jsonl",
            str(tmp_path / "out.jsonl"),
            "--cache-jsonl",
            str(tmp_path / "cache.jsonl"),
            "--endpoint",
            "http://127.0.0.1:18096/v1/systemone",
        ]
    )
    assert rc == 2
    err = capsys.readouterr().err
    assert f"{train_path}:3:" in err


def test_main_rejects_malformed_cache_without_overwriting_output(
    tmp_path: Path,
    capsys: pytest.CaptureFixture[str],
) -> None:
    train_path = tmp_path / "train.jsonl"
    out_path = tmp_path / "out.jsonl"
    cache_path = tmp_path / "cache.jsonl"
    train_path.write_text(json.dumps(_sample_noul_row("r1", 1)) + "\n", encoding="utf-8")
    out_path.write_text("KEEP-EXISTING-OUTPUT\n", encoding="utf-8")

    for bad_cache_row in (
        {"row_idx": 99, "raw_prob_true": 0.5},  # out of range
        {"row_idx": True, "raw_prob_true": 0.5},  # bool row_idx
        {"row_idx": 0, "raw_prob_true": None},  # null raw_prob_true
        {"row_idx": 0, "raw_prob_true": 1.5},  # out of [0, 1]
    ):
        cache_path.write_text(json.dumps(bad_cache_row) + "\n", encoding="utf-8")
        rc = sdt.main(
            [
                "--train-jsonl",
                str(train_path),
                "--out-jsonl",
                str(out_path),
                "--cache-jsonl",
                str(cache_path),
                "--endpoint",
                "http://127.0.0.1:18096/v1/systemone",
            ]
        )
        assert rc == 1
        capsys.readouterr()
        assert out_path.read_text(encoding="utf-8") == "KEEP-EXISTING-OUTPUT\n"


def test_main_fails_closed_on_scoring_error_and_preserves_existing_output(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    train_path = tmp_path / "train.jsonl"
    out_path = tmp_path / "out.jsonl"
    cache_path = tmp_path / "cache.jsonl"
    summary_path = tmp_path / "summary.json"
    rows = [_sample_noul_row("r0", 1), _sample_noul_row("r1", 0)]
    train_path.write_text("\n".join(json.dumps(r) for r in rows) + "\n", encoding="utf-8")
    out_path.write_text("ORIGINAL-OUT\n", encoding="utf-8")

    # First row succeeds, second row fails with bad JSON -> skipped_errors=1 -> exit 1!
    stub = _StubOpener(
        [
            json.dumps({"answers": {"q": {"noul": 0.9}}}).encode("utf-8"),
            b"{broken-json",
        ]
    )
    monkeypatch.setattr(urllib.request, "build_opener", lambda *args, **kwargs: stub)

    rc = sdt.main(
        [
            "--train-jsonl",
            str(train_path),
            "--out-jsonl",
            str(out_path),
            "--cache-jsonl",
            str(cache_path),
            "--summary-json",
            str(summary_path),
            "--endpoint",
            "http://127.0.0.1:18096/v1/systemone",
            "--max-retries",
            "0",
        ]
    )
    assert rc == 1
    captured = capsys.readouterr()
    assert captured.out == ""
    assert "refusing to write" in captured.err
    assert out_path.read_text(encoding="utf-8") == "ORIGINAL-OUT\n"
    assert not summary_path.exists()


def test_main_happy_path_writes_atomic_outputs_and_json_summary(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    train_path = tmp_path / "train.jsonl"
    out_path = tmp_path / "out.jsonl"
    cache_path = tmp_path / "cache.jsonl"
    summary_path = tmp_path / "summary.json"
    rows = [
        _sample_noul_row("r0", 1),
        _sample_noul_row("r1", 1),
        _sample_noul_row("r2", 0),
        _sample_noul_row("r3", 0),
    ]
    train_path.write_text("\n".join(json.dumps(r) for r in rows) + "\n", encoding="utf-8")

    stub = _StubOpener(
        [
            json.dumps({"answers": {"q": {"noul": 0.92}}}).encode("utf-8"),
            json.dumps({"answers": {"q": {"noul": 0.85}}}).encode("utf-8"),
            json.dumps({"answers": {"q": {"noul": 0.25}}}).encode("utf-8"),
            json.dumps({"answers": {"q": {"noul": 0.15}}}).encode("utf-8"),
        ]
    )
    monkeypatch.setattr(urllib.request, "build_opener", lambda *args, **kwargs: stub)

    rc = sdt.main(
        [
            "--train-jsonl",
            str(train_path),
            "--out-jsonl",
            str(out_path),
            "--cache-jsonl",
            str(cache_path),
            "--summary-json",
            str(summary_path),
            "--endpoint",
            "http://127.0.0.1:18096/v1/systemone",
            "--max-retries",
            "0",
            "--log-every",
            "2",
        ]
    )
    assert rc == 0
    captured = capsys.readouterr()
    summary = json.loads(captured.out)
    assert summary["teacher_probs_attached"] == 4
    assert summary["skipped_errors"] == 0
    assert "[teacher-score]" in captured.err
    assert "[platt]" in captured.err
    assert summary_path.is_file()
    assert json.loads(summary_path.read_text(encoding="utf-8")) == summary

    written = sdt.load_jsonl(out_path)
    assert len(written) == 4
    for row in written:
        tp = row["teacher_probs"]
        assert len(tp) == 2
        assert math.isclose(sum(tp), 1.0, abs_tol=1e-4)
    assert not list(tmp_path.glob("*.tmp"))
