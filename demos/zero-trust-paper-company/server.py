# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Loopback-only stdlib HTTP host for one or all of the business systems."""

from __future__ import annotations

from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import sqlite3
import sys
from typing import Any
from urllib.parse import urlsplit

from api import Request, parse_json
from core import APIError, require
from office_ui import fetch_public_snapshot, render_office_ui

MAX_BODY = 65536
UI_CSP = "default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; frame-ancestors 'none'"


def _is_loopback_origin(origin: str) -> bool:
    if not origin or any(ch.isspace() for ch in origin):
        return False
    parsed = urlsplit(origin)
    if parsed.scheme not in ("http", "https"):
        return False
    if parsed.hostname not in ("localhost", "127.0.0.1"):
        return False
    if parsed.username is not None or parsed.password is not None or "@" in parsed.netloc:
        return False
    if parsed.path or parsed.query or parsed.fragment:
        return False
    try:
        port = parsed.port
    except ValueError:
        return False
    canonical = f"{parsed.scheme}://{parsed.hostname}"
    if port is not None:
        canonical = f"{canonical}:{port}"
    return origin == canonical


def make_server(application: Any, port: int) -> ThreadingHTTPServer:
    class Handler(BaseHTTPRequestHandler):
        # HTTP/1.0 closes each request, including rejected/unread request bodies.
        server_version = "FictionalPaper/1"
        sys_version = ""

        def setup(self) -> None:
            super().setup()
            self.connection.settimeout(10)

        def respond(self, status: int, payload: dict[str, Any], cors_origin: str = "") -> None:
            data = json.dumps({"fictional": True, **payload}, ensure_ascii=False).encode("utf-8")
            self.send_response(status)
            self.send_header("Content-Type", "application/json; charset=utf-8")
            self.send_header("Content-Length", str(len(data)))
            self.send_header("Cache-Control", "no-store")
            self.send_header("Referrer-Policy", "no-referrer")
            self.send_header("X-Content-Type-Options", "nosniff")
            if cors_origin:
                self.send_header("Access-Control-Allow-Origin", cors_origin)
                self.send_header("Vary", "Origin")
            self.end_headers()
            self.wfile.write(data)

        def respond_html(self, status: int, html_doc: str) -> None:
            data = html_doc.encode("utf-8")
            self.send_response(status)
            self.send_header("Content-Type", "text/html; charset=utf-8")
            self.send_header("Content-Length", str(len(data)))
            self.send_header("Cache-Control", "no-store")
            self.send_header("Content-Security-Policy", UI_CSP)
            self.send_header("Referrer-Policy", "no-referrer")
            self.send_header("X-Content-Type-Options", "nosniff")
            self.send_header("X-Frame-Options", "DENY")
            self.end_headers()
            self.wfile.write(data)

        def dispatch(self) -> None:
            try:
                require(not self.headers.get("Transfer-Encoding"), "Transfer encoding is unsupported", 400, "invalid_request")
                require(len(self.headers.get_all("Content-Length", [])) <= 1, "Duplicate content length", 400, "invalid_request")
                try:
                    length = int(self.headers.get("Content-Length", "0"))
                except ValueError as exc:
                    raise APIError(400, "invalid_request", "Invalid content length") from exc
                require(0 <= length <= MAX_BODY, "Request body exceeds 64 KiB", 413, "body_too_large")

                path_only = self.path.split("?", 1)[0]
                if self.command == "GET" and path_only == "/ui/snapshot.json":
                    require(length == 0, "This method takes no request body", 400, "invalid_request")
                    origin = self.headers.get("Origin", "")
                    cors = origin if _is_loopback_origin(origin) else ""
                    self.respond(200, {"data": fetch_public_snapshot(application.state_dir)}, cors_origin=cors)
                    return
                if self.command == "GET" and path_only in ("/ui", "/ui/"):
                    require(length == 0, "This method takes no request body", 400, "invalid_request")
                    html_doc = render_office_ui(application.state_dir, self.path)
                    self.respond_html(200, html_doc)
                    return

                body = None
                if self.command in ("POST", "PATCH"):
                    require(self.headers.get_content_type() == "application/json", "Use application/json", 415, "unsupported_media_type")
                    body = parse_json(self.rfile.read(length))
                else:
                    require(length == 0, "This method takes no request body", 400, "invalid_request")
                result = application.handle(Request(self.command, self.path, self.headers.get("Authorization", ""), body, self.headers.get("Idempotency-Key", "")))
                self.respond(result.status, {"data": result.data})
            except APIError as exc:
                self.respond(exc.status, {"error": {"code": exc.code, "message": exc.message}})
            except sqlite3.IntegrityError:
                self.respond(409, {"error": {"code": "constraint_conflict", "message": "Change conflicts with a business constraint"}})
            except sqlite3.OperationalError:
                self.respond(503, {"error": {"code": "database_unavailable", "message": "Database unavailable; check initialization, schema and write contention"}})
            except Exception:
                # Never put exception strings (possibly containing sensitive rows) into responses.
                print("Unhandled demo request failure; inspect the service and run make demos-test", file=sys.stderr)
                self.respond(500, {"error": {"code": "internal_error", "message": "Unexpected demo service error"}})

        do_GET = dispatch
        do_POST = dispatch
        do_PATCH = dispatch
        do_DELETE = dispatch
        do_PUT = dispatch

        def log_message(self, format: str, *args: Any) -> None:
            # Paths/queries and auth headers can contain confidential demo material.
            pass

    return ThreadingHTTPServer(("127.0.0.1", port), Handler)
