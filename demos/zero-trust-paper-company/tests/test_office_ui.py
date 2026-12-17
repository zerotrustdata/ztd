# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Deterministic tests for the Zero Trust Paper Company Office Hub Web UI."""

from __future__ import annotations

from datetime import date
from pathlib import Path
import sys
import tempfile
import threading
import unittest
from urllib.request import ProxyHandler, Request as HTTPRequest, build_opener

DEMO_ROOT = Path(__file__).resolve().parents[1]
if str(DEMO_ROOT) not in sys.path:
    sys.path.insert(0, str(DEMO_ROOT))

from api import Application, Request
from database import initialize
from office_ui import VALID_VIEWS, render_office_ui
from server import make_server


class OfficeHubUITests(unittest.TestCase):
    def setUp(self) -> None:
        self._tmp = tempfile.TemporaryDirectory(dir=DEMO_ROOT)
        self.addCleanup(self._tmp.cleanup)
        self.state_dir = Path(self._tmp.name) / "state"
        initialize(self.state_dir, date(2026, 12, 17))

    def test_all_views_render_without_leaking_payroll_secrets(self) -> None:
        for view in VALID_VIEWS:
            html_doc = render_office_ui(self.state_dir, f"/ui/?view={view}")
            self.assertIn("Zero Trust Paper Company", html_doc)
            self.assertNotIn("FICTIONAL-PAYROLL", html_doc)
            self.assertNotIn("<script", html_doc.lower())

    def test_query_parameters_are_html_escaped(self) -> None:
        html_doc = render_office_ui(
            self.state_dir,
            "/ui/?view=warehouse&banner=%3Cscript%3Ealert(1)%3C/script%3E&note=%3Cimg%20src=x%3E",
        )
        self.assertNotIn("<script>alert(1)</script>", html_doc)
        self.assertIn("&lt;script&gt;alert(1)&lt;/script&gt;", html_doc)

    def test_http_ui_serves_csp_headers_and_reflects_live_mutations(self) -> None:
        app = Application(self.state_dir)
        server = make_server(app, 0)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        self.addCleanup(server.shutdown)
        self.addCleanup(server.server_close)

        opener = build_opener(ProxyHandler({}))
        url = f"http://127.0.0.1:{server.server_port}/ui/?view=dispatch&focus=RTE-1003"
        with opener.open(HTTPRequest(url), timeout=5) as resp:
            self.assertEqual(resp.status, 200)
            self.assertIn("text/html", resp.headers.get("Content-Type", ""))
            self.assertEqual(resp.headers.get("X-Frame-Options"), "DENY")
            self.assertIn("default-src 'none'", resp.headers.get("Content-Security-Policy", ""))
            before_html = resp.read().decode("utf-8")
        self.assertIn("CONFIRMED", before_html)
        self.assertIn("240", before_html)

        # Perform a real mutation and confirm live SQLite state updates in the UI.
        res = app.handle(
            Request(
                "POST",
                "/dispatch/routes/RTE-1003/load",
                "Bearer demo-ops",
                {"order_id": "ORD-1001"},
                "test-ui-load-1",
            )
        )
        self.assertEqual(res.status, 201)
        with opener.open(HTTPRequest(url), timeout=5) as resp:
            after_html = resp.read().decode("utf-8")
        self.assertIn("SHIPPED", after_html)
        self.assertIn("230", after_html)

    def test_snapshot_json_loopback_cors_and_no_payroll_leak(self) -> None:
        app = Application(self.state_dir, "all")
        server = make_server(app, 0)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)

        opener = build_opener(ProxyHandler({}))
        snap_url = f"http://127.0.0.1:{server.server_port}/ui/snapshot.json"
        req = HTTPRequest(snap_url, headers={"Origin": "https://localhost:8443"})
        with opener.open(req, timeout=5) as resp:
            self.assertEqual(resp.status, 200)
            self.assertEqual(resp.headers.get("Access-Control-Allow-Origin"), "https://localhost:8443")
            raw = resp.read().decode("utf-8")
        self.assertIn("CARD-A3", raw)
        self.assertIn("RTE-1003", raw)
        self.assertNotIn("bank_account", raw)
        self.assertNotIn("salary", raw.lower())

        evil_req = HTTPRequest(snap_url, headers={"Origin": "https://evil.example"})
        with opener.open(evil_req, timeout=5) as resp:
            self.assertIsNone(resp.headers.get("Access-Control-Allow-Origin"))


if __name__ == "__main__":
    unittest.main()
