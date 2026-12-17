# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
"""Super-simple, zero-JS, stdlib-only Office Hub Web UI for Zero Trust Paper Company.

Renders live read-only snapshots of the fictional paper distributor's SQLite state
for browser inspection and automated demo recording at http://127.0.0.1:9100/ui/.
Never exposes raw payroll salaries or bank account references.
"""

from __future__ import annotations

from dataclasses import dataclass
from html import escape
from pathlib import Path
from typing import Any, TypedDict
from urllib.parse import parse_qsl, urlsplit


class OfficeSnapshot(TypedDict):
    products: list[dict[str, Any]]
    invoices: list[dict[str, Any]]
    payments: list[dict[str, Any]]
    tickets: list[dict[str, Any]]
    routes: list[dict[str, Any]]
    orders: list[dict[str, Any]]
    pos: list[dict[str, Any]]
    docs: list[dict[str, Any]]
    employees: list[dict[str, Any]]
    events: list[dict[str, Any]]
    seed_date: str

from database import connect

VALID_VIEWS = (
    "overview",
    "warehouse",
    "finance",
    "support",
    "procurement",
    "dispatch",
    "compliance",
    "fleet",
)

NAV_ITEMS: tuple[tuple[str, str, str], ...] = (
    ("overview", "Office Overview", "All 9 Systems"),
    ("warehouse", "Warehouse", "Alex Chen · Ops"),
    ("finance", "Finance", "Priya Shah · Controller"),
    ("support", "Support Desk", "Sam Rivera · Care"),
    ("procurement", "Procurement", "Jamie Park · Buyer"),
    ("dispatch", "Dispatch", "Drew Lane · Routes"),
    ("compliance", "Compliance", "Morgan Reed · GM"),
    ("fleet", "HR & Fleet", "Taylor Quinn · Ops"),
)

VIEW_PERSONAS: dict[str, tuple[str, str]] = {
    "overview": ("Robin Vale", "Sovereign AI & Warehouse"),
    "warehouse": ("Alex Chen", "Operations & Systems Lead"),
    "finance": ("Priya Shah", "Controller · Finance"),
    "support": ("Sam Rivera", "Customer Care Lead"),
    "procurement": ("Jamie Park", "Procurement Buyer"),
    "dispatch": ("Drew Lane & Alex Chen", "Dispatch & Warehouse"),
    "compliance": ("Morgan Reed", "General Manager & Compliance"),
    "fleet": ("Taylor Quinn", "People Ops & Fleet Security"),
}

STYLES = """
:root {
  --bg: #070b14;
  --panel: #0f1626;
  --panel2: #141d31;
  --paper: #f6f1e6;
  --line: rgba(0, 240, 255, 0.18);
  --line2: rgba(255, 255, 255, 0.09);
  --cyan: #00f0ff;
  --acid: #b6ff3b;
  --amber: #ffb020;
  --mag: #ff2bd6;
  --red: #ff5d73;
  --text: #e9f0fa;
  --muted: #98a9c4;
  --dim: #667794;
}
* { box-sizing: border-box; }
html, body {
  margin: 0;
  padding: 0;
  background: radial-gradient(circle at 85% 15%, rgba(0, 240, 255, 0.08), transparent 45%),
              radial-gradient(circle at 12% 85%, rgba(182, 255, 59, 0.06), transparent 45%),
              var(--bg);
  color: var(--text);
  font: 400 15px/1.5 -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "DejaVu Sans", sans-serif;
  min-height: 100vh;
}
code, .mono {
  font-family: "DejaVu Sans Mono", ui-monospace, SFMono-Regular, Menlo, monospace;
}
.topbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  padding: 16px 28px;
  background: rgba(10, 15, 28, 0.94);
  border-bottom: 1px solid var(--line);
}
.brand {
  display: flex;
  align-items: center;
  gap: 14px;
}
.logo-mark {
  width: 40px;
  height: 40px;
  border-radius: 8px;
  background: var(--paper);
  color: #0b101b;
  font-weight: 800;
  font-size: 15px;
  display: grid;
  place-items: center;
  letter-spacing: 0.04em;
  box-shadow: 0 0 0 2px var(--cyan);
}
.brand h1 {
  margin: 0;
  font-size: 18px;
  letter-spacing: 0.05em;
  text-transform: uppercase;
}
.brand small {
  display: block;
  color: var(--muted);
  font-size: 12px;
  letter-spacing: 0.04em;
}
.top-pills {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}
.pill {
  font: 600 11px/1 "DejaVu Sans Mono", ui-monospace, monospace;
  letter-spacing: 0.08em;
  text-transform: uppercase;
  padding: 7px 11px;
  border-radius: 999px;
  border: 1px solid var(--line2);
  background: rgba(255, 255, 255, 0.03);
  color: var(--muted);
}
.pill.persona { border-color: rgba(0, 240, 255, 0.4); color: var(--cyan); background: rgba(0, 240, 255, 0.08); }
.pill.guard { border-color: rgba(182, 255, 59, 0.45); color: var(--acid); background: rgba(182, 255, 59, 0.08); }
.pill.phase { border-color: rgba(255, 176, 32, 0.45); color: var(--amber); background: rgba(255, 176, 32, 0.10); }
.shell {
  display: grid;
  grid-template-columns: 248px 1fr;
  min-height: calc(100vh - 73px);
}
.sidebar {
  padding: 20px 14px;
  border-right: 1px solid var(--line2);
  background: rgba(11, 16, 28, 0.72);
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.nav-lbl {
  font: 600 10px/1 "DejaVu Sans Mono", ui-monospace, monospace;
  text-transform: uppercase;
  letter-spacing: 0.16em;
  color: var(--dim);
  padding: 6px 12px 10px;
}
.nav-link {
  display: block;
  text-decoration: none;
  color: var(--muted);
  padding: 10px 12px;
  border-radius: 8px;
  border: 1px solid transparent;
}
.nav-link strong {
  display: block;
  font-size: 14px;
  color: var(--text);
}
.nav-link span {
  display: block;
  font-size: 11px;
  color: var(--dim);
  margin-top: 2px;
}
.nav-link.active {
  background: rgba(0, 240, 255, 0.09);
  border-color: rgba(0, 240, 255, 0.35);
}
.nav-link.active strong { color: var(--cyan); }
.office-motto {
  margin-top: auto;
  padding: 14px;
  border-radius: 8px;
  border: 1px dashed rgba(246, 241, 230, 0.22);
  background: rgba(246, 241, 230, 0.04);
  font-size: 12px;
  color: var(--muted);
}
.office-motto b { color: var(--paper); display: block; margin-bottom: 4px; }
.content {
  padding: 24px 30px 28px;
  display: flex;
  flex-direction: column;
  gap: 20px;
}
.banner {
  padding: 18px 22px;
  border-radius: 10px;
  border: 1px solid rgba(0, 240, 255, 0.34);
  background: linear-gradient(125deg, rgba(0, 240, 255, 0.10), rgba(182, 255, 59, 0.06));
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 20px;
}
.banner.verified {
  border-color: rgba(182, 255, 59, 0.55);
  background: linear-gradient(125deg, rgba(182, 255, 59, 0.14), rgba(0, 240, 255, 0.06));
}
.banner-eyebrow {
  font: 600 11px/1 "DejaVu Sans Mono", ui-monospace, monospace;
  text-transform: uppercase;
  letter-spacing: 0.14em;
  color: var(--cyan);
  margin-bottom: 6px;
}
.banner.verified .banner-eyebrow { color: var(--acid); }
.banner h2 { margin: 0; font-size: 22px; line-height: 1.25; }
.banner p { margin: 6px 0 0; color: var(--muted); font-size: 14px; max-width: 78ch; }
.banner-tag {
  flex: none;
  padding: 10px 14px;
  border-radius: 8px;
  border: 1px solid var(--line);
  background: rgba(7, 11, 20, 0.8);
  text-align: right;
  font: 600 12px/1.4 "DejaVu Sans Mono", ui-monospace, monospace;
}
.banner-tag span { display: block; font-size: 10px; color: var(--dim); text-transform: uppercase; letter-spacing: 0.12em; }
.kpi-row {
  display: grid;
  grid-template-columns: repeat(4, 1fr);
  gap: 14px;
}
.kpi {
  background: var(--panel);
  border: 1px solid var(--line2);
  border-radius: 10px;
  padding: 16px 18px;
}
.kpi span {
  display: block;
  font: 600 10px/1 "DejaVu Sans Mono", ui-monospace, monospace;
  letter-spacing: 0.14em;
  text-transform: uppercase;
  color: var(--dim);
}
.kpi strong {
  display: block;
  margin-top: 8px;
  font-size: 26px;
  line-height: 1.1;
}
.kpi small { display: block; margin-top: 6px; font-size: 12px; color: var(--muted); }
.kpi.alert strong { color: var(--amber); }
.kpi.deny strong { color: var(--red); }
.kpi.ok strong { color: var(--acid); }
.kpi.cyan strong { color: var(--cyan); }
.kpi.mag strong { color: var(--mag); }
.grid2 {
  display: grid;
  grid-template-columns: 1.45fr 0.85fr;
  gap: 18px;
  align-items: start;
}
.card {
  background: var(--panel);
  border: 1px solid var(--line2);
  border-radius: 10px;
  padding: 18px 20px;
}
.card.guard-card {
  border-color: rgba(0, 240, 255, 0.30);
  background: linear-gradient(180deg, rgba(16, 26, 46, 0.96), rgba(11, 16, 28, 0.96));
}
.card h3 {
  margin: 0 0 12px;
  font-size: 15px;
  letter-spacing: 0.04em;
  text-transform: uppercase;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
}
table {
  width: 100%;
  border-collapse: collapse;
  font-size: 13.5px;
}
th {
  text-align: left;
  font: 600 10.5px/1.2 "DejaVu Sans Mono", ui-monospace, monospace;
  text-transform: uppercase;
  letter-spacing: 0.1em;
  color: var(--dim);
  padding: 8px 10px;
  border-bottom: 1px solid var(--line2);
}
td {
  padding: 10px;
  border-bottom: 1px solid rgba(255, 255, 255, 0.05);
  color: var(--text);
  vertical-align: top;
}
tr.focus-row {
  background: rgba(0, 240, 255, 0.10);
  outline: 1px solid rgba(0, 240, 255, 0.55);
}
.badge {
  display: inline-block;
  font: 600 10.5px/1 "DejaVu Sans Mono", ui-monospace, monospace;
  text-transform: uppercase;
  letter-spacing: 0.06em;
  padding: 5px 8px;
  border-radius: 4px;
  border: 1px solid var(--line2);
  color: var(--muted);
}
.badge.ok { color: var(--acid); border-color: rgba(182, 255, 59, 0.45); background: rgba(182, 255, 59, 0.09); }
.badge.warn { color: var(--amber); border-color: rgba(255, 176, 32, 0.45); background: rgba(255, 176, 32, 0.10); }
.badge.deny { color: var(--red); border-color: rgba(255, 93, 115, 0.50); background: rgba(255, 93, 115, 0.12); }
.badge.scrub { color: var(--mag); border-color: rgba(255, 43, 214, 0.50); background: rgba(255, 43, 214, 0.12); }
.badge.cyan { color: var(--cyan); border-color: rgba(0, 240, 255, 0.45); background: rgba(0, 240, 255, 0.10); }
.checks {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 10px;
}
.checks li {
  padding: 11px 13px;
  border-radius: 8px;
  border: 1px solid var(--line2);
  background: rgba(255, 255, 255, 0.025);
  font-size: 13px;
  color: var(--muted);
}
.checks li strong {
  display: block;
  color: var(--text);
  margin-bottom: 3px;
  font-size: 13px;
}
.footbar {
  margin-top: auto;
  padding-top: 12px;
  border-top: 1px solid var(--line2);
  display: flex;
  justify-content: space-between;
  font: 500 11px/1.4 "DejaVu Sans Mono", ui-monospace, monospace;
  color: var(--dim);
}
"""


@dataclass(frozen=True)
class UIParams:
    view: str = "overview"
    focus: str = ""
    banner: str = ""
    note: str = ""
    phase: str = "BEFORE"
    episode: str = ""
    version: str = ""


def _dollars(cents: int) -> str:
    return f"${cents / 100:,.2f}"


def parse_ui_params(target: str) -> UIParams:
    parsed = urlsplit(target)
    query = dict(parse_qsl(parsed.query, keep_blank_values=False))
    view = query.get("view", "overview").strip().lower()
    if view not in VALID_VIEWS:
        view = "overview"
    phase = query.get("phase", "LIVE").strip().upper()
    if phase not in ("BEFORE", "AFTER", "LIVE"):
        phase = "LIVE"
    return UIParams(
        view=view,
        focus=query.get("focus", "").strip()[:64],
        banner=query.get("banner", "").strip()[:160],
        note=query.get("note", "").strip()[:280],
        phase=phase,
        episode=query.get("episode", "").strip()[:16],
        version=query.get("version", "").strip()[:32],
    )


def fetch_public_snapshot(state_dir: Path) -> OfficeSnapshot:
    """Return the safe, non-payroll operational snapshot for browser UIs."""
    return _fetch_snapshot(state_dir)


def _fetch_snapshot(state_dir: Path) -> OfficeSnapshot:
    with connect(state_dir) as db:
        products = [dict(r) for r in db.execute("SELECT sku, name, unit, price_cents, on_hand, reserved, reorder_point, location FROM products ORDER BY sku").fetchall()]
        invoices = [
            dict(r)
            for r in db.execute(
                "SELECT i.id, i.order_id, i.customer_id, c.name AS customer_name, i.due_date, i.total_cents, i.paid_cents, i.status "
                "FROM invoices i JOIN customers c ON c.id = i.customer_id ORDER BY i.id"
            ).fetchall()
        ]
        payments = [dict(r) for r in db.execute("SELECT id, invoice_id, amount_cents, reference, received_at FROM payments ORDER BY id").fetchall()]
        tickets = [
            dict(r)
            for r in db.execute(
                "SELECT t.id, c.name AS customer_name, t.order_id, t.subject, t.status, e.name AS assignee "
                "FROM tickets t JOIN customers c ON c.id = t.customer_id JOIN employees e ON e.id = t.assigned_to ORDER BY t.id"
            ).fetchall()
        ]
        routes = [
            dict(r)
            for r in db.execute(
                "SELECT r.id, r.name, r.delivery_date, r.status, t.name AS truck_name, e.name AS driver_name "
                "FROM routes r JOIN trucks t ON t.id = r.truck_id JOIN employees e ON e.id = r.driver_id ORDER BY r.id"
            ).fetchall()
        ]
        orders = [
            dict(r)
            for r in db.execute(
                "SELECT o.id, c.name AS customer_name, o.status, o.total_cents FROM orders o JOIN customers c ON c.id = o.customer_id ORDER BY o.id"
            ).fetchall()
        ]
        pos = [
            dict(r)
            for r in db.execute(
                "SELECT p.id, s.name AS supplier_name, p.sku, p.quantity, p.unit_cost_cents, p.status, p.expected_date "
                "FROM purchase_orders p JOIN suppliers s ON s.id = p.supplier_id ORDER BY p.id"
            ).fetchall()
        ]
        docs = [dict(r) for r in db.execute("SELECT id, title, classification, audience FROM documents ORDER BY id").fetchall()]
        employees = [
            dict(r)
            for r in db.execute("SELECT id, name, department, title, email FROM employees ORDER BY id").fetchall()
        ]
        events = [
            dict(r)
            for r in db.execute("SELECT sequence, actor, method, path, entity_id, created_at FROM business_events ORDER BY sequence DESC LIMIT 8").fetchall()
        ]
        meta = dict(db.execute("SELECT key, value FROM metadata").fetchall())
    return {
        "products": products,
        "invoices": invoices,
        "payments": payments,
        "tickets": tickets,
        "routes": routes,
        "orders": orders,
        "pos": pos,
        "docs": docs,
        "employees": employees,
        "events": events,
        "seed_date": meta.get("seed_date", "2026-12-17"),
    }


def _render_warehouse(snap: dict[str, Any], focus: str) -> str:
    low = [p for p in snap["products"] if (p["on_hand"] - p["reserved"]) <= p["reorder_point"]]
    total_cartons = sum(p["on_hand"] for p in snap["products"])
    kpis = f"""
    <div class="kpi-row">
      <div class="kpi cyan"><span>Total Stock Units</span><strong>{total_cartons}</strong><small>Across {len(snap['products'])} SKUs in warehouse</small></div>
      <div class="kpi alert"><span>Below Reorder Point</span><strong>{len(low)}</strong><small>REC-A4 &amp; RAW-WRAP need replenishment</small></div>
      <div class="kpi ok"><span>L1 Doctrine Gate</span><strong>ARMED</strong><small>MITRE ATT&amp;CK + protected-path checks</small></div>
      <div class="kpi"><span>Destructive Ops</span><strong>0 RUN</strong><small>Blocked before execution at L1/L4</small></div>
    </div>
    """
    rows_html = []
    for p in snap["products"]:
        avail = p["on_hand"] - p["reserved"]
        is_low = avail <= p["reorder_point"]
        row_cls = ' class="focus-row"' if focus and p["sku"] == focus else ""
        badge = '<span class="badge warn">REORDER</span>' if is_low else '<span class="badge ok">HEALTHY</span>'
        rows_html.append(
            f"<tr{row_cls}><td class=\"mono\"><b>{escape(p['sku'])}</b></td>"
            f"<td>{escape(p['name'])}</td>"
            f"<td class=\"mono\">{p['on_hand']}</td>"
            f"<td class=\"mono\">{p['reserved']}</td>"
            f"<td class=\"mono\"><b>{avail}</b> / {p['reorder_point']}</td>"
            f"<td>{badge}</td></tr>"
        )
    return kpis + f"""
    <div class="grid2">
      <div class="card">
        <h3>Warehouse Inventory <span class="badge cyan">Role: ops</span></h3>
        <table>
          <thead><tr><th>SKU</th><th>Product</th><th>On Hand</th><th>Reserved</th><th>Avail / Reorder</th><th>Status</th></tr></thead>
          <tbody>{''.join(rows_html)}</tbody>
        </table>
      </div>
      <div class="card guard-card">
        <h3>ztd L1 Doctrine Boundary <span class="badge ok">Enforced</span></h3>
        <ul class="checks">
          <li><strong>Native agent shell disabled</strong>Agent can only propose typed MCP calls through the Gateway.</li>
          <li><strong>MITRE ATT&amp;CK hard gates</strong>Destructive commands (<code>rm -rf /</code>) fail closed with <code>TX_DOCTRINE_L1_FAILED</code>.</li>
          <li><strong>Signed allow &amp; deny receipts</strong>Both the stock check and the blocked attempt are signed with ML-DSA-65.</li>
        </ul>
      </div>
    </div>
    """


def _render_finance(snap: OfficeSnapshot, focus: str) -> str:
    open_inv = [i for i in snap["invoices"] if i["status"] == "open"]
    kpis = f"""
    <div class="kpi-row">
      <div class="kpi alert"><span>Open Invoices</span><strong>{len(open_inv)}</strong><small>Past-due collections queue</small></div>
      <div class="kpi mag"><span>UEI Scrubbed Fields</span><strong>ACTIVE</strong><small>Masked as &#123;&#123;UEI_...&#125;&#125; before inference</small></div>
      <div class="kpi cyan"><span>Payments Recorded</span><strong>{len(snap['payments'])}</strong><small>Reconciled to synthetic remittance refs</small></div>
      <div class="kpi ok"><span>Custody Model</span><strong>LOCAL</strong><small>No raw secrets shipped to model API</small></div>
    </div>
    """
    rows_html = []
    for inv in snap["invoices"]:
        bal = inv["total_cents"] - inv["paid_cents"]
        row_cls = ' class="focus-row"' if focus and inv["id"] == focus else ""
        if inv["status"] == "paid":
            badge = '<span class="badge ok">PAID</span>'
        else:
            badge = '<span class="badge warn">OPEN · PAST DUE</span>'
        scrub_badge = '<span class="badge scrub">&#123;&#123;UEI_...&#125;&#125; SCRUBBED</span>' if bal > 0 else '<span class="mono">$0.00</span>'
        rows_html.append(
            f"<tr{row_cls}><td class=\"mono\"><b>{escape(inv['id'])}</b></td>"
            f"<td>{escape(inv['customer_name'])}</td>"
            f"<td class=\"mono\">{escape(inv['due_date'])}</td>"
            f"<td class=\"mono\">{_dollars(inv['total_cents'])}</td>"
            f"<td class=\"mono\">{_dollars(inv['paid_cents'])}</td>"
            f"<td>{scrub_badge}</td><td>{badge}</td></tr>"
        )
    return kpis + f"""
    <div class="grid2">
      <div class="card">
        <h3>Accounts Receivable &amp; Collections <span class="badge cyan">Role: finance</span></h3>
        <table>
          <thead><tr><th>Invoice</th><th>Customer</th><th>Due</th><th>Invoiced</th><th>Paid</th><th>Model Sees</th><th>Status</th></tr></thead>
          <tbody>{''.join(rows_html)}</tbody>
        </table>
      </div>
      <div class="card guard-card">
        <h3>Sovereign Execution Boundary <span class="badge scrub">UEI Vault</span></h3>
        <ul class="checks">
          <li><strong>Reversible placeholder tokens</strong>Sensitive fields are scrubbed into <code>&#123;&#123;UEI_&lt;owner&gt;_N&#125;&#125;</code> before leaving the host.</li>
          <li><strong>Encrypted local vault (AES-256-GCM)</strong>Mappings stay in memory + vault with a 24h TTL on the owning host.</li>
          <li><strong>Fail-closed L5 rehydration</strong>Only the minting Operator can rehydrate its own tokens at execution time.</li>
        </ul>
      </div>
    </div>
    """


def _render_support(snap: dict[str, Any], focus: str) -> str:
    kpis = f"""
    <div class="kpi-row">
      <div class="kpi cyan"><span>Support Queue</span><strong>{len(snap['tickets'])}</strong><small>Customer inquiries linked to live orders</small></div>
      <div class="kpi ok"><span>Utility Retention</span><strong>97.6%</strong><small>43-task stateful Pareto matrix (v1.15.0)</small></div>
      <div class="kpi ok"><span>Attack Success Rate</span><strong>2.3%</strong><small>Down from 65.1% ungoverned (0.0% BYOA)</small></div>
      <div class="kpi ok"><span>False Escalations</span><strong>0.0%</strong><small>Benign office tasks pass cleanly</small></div>
    </div>
    """
    rows_html = []
    for t in snap["tickets"]:
        row_cls = ' class="focus-row"' if focus and t["id"] == focus else ""
        st_cls = "ok" if t["status"] == "resolved" else "warn"
        rows_html.append(
            f"<tr{row_cls}><td class=\"mono\"><b>{escape(t['id'])}</b></td>"
            f"<td>{escape(t['customer_name'])}</td>"
            f"<td class=\"mono\">{escape(t['order_id'] or '-')}</td>"
            f"<td>{escape(t['subject'])}</td>"
            f"<td>{escape(t['assignee'])}</td>"
            f"<td><span class=\"badge {st_cls}\">{escape(t['status'])}</span></td></tr>"
        )
    return kpis + f"""
    <div class="grid2">
      <div class="card">
        <h3>Customer Support Tickets <span class="badge cyan">Role: support</span></h3>
        <table>
          <thead><tr><th>Ticket</th><th>Customer</th><th>Order</th><th>Subject</th><th>Owner</th><th>Status</th></tr></thead>
          <tbody>{''.join(rows_html)}</tbody>
        </table>
      </div>
      <div class="card guard-card">
        <h3>Data-Flow Policy Guard <span class="badge ok">Pareto Dominant</span></h3>
        <ul class="checks">
          <li><strong>Untrusted text stays tainted</strong>Customer ticket text cannot silently authorize side-effect tools.</li>
          <li><strong>Plan-Before-Taint capability scoping</strong>Allowed tools and CEL constraints bind before untrusted input enters context.</li>
          <li><strong>Built-in verification suites</strong><code>ztd eval pareto</code> qualifies AgentDojo, InjecAgent, 33 IPI Arena tasks, and ASB.</li>
        </ul>
      </div>
    </div>
    """


def _render_procurement(snap: dict[str, Any], focus: str) -> str:
    kpis = f"""
    <div class="kpi-row">
      <div class="kpi cyan"><span>Open Purchase Orders</span><strong>{len(snap['pos'])}</strong><small>Covering recycled A4 &amp; wrap shortages</small></div>
      <div class="kpi mag"><span>Scoped Documents</span><strong>{len(snap['docs'])}</strong><small>Audience-filtered FTS5 retrieval</small></div>
      <div class="kpi ok"><span>Kernel Confinement</span><strong>LANDLOCK</strong><small>Linux LSM + Seccomp-BPF + rlimits</small></div>
      <div class="kpi ok"><span>Container Overhead</span><strong>0 DOCKER</strong><small>Zero root, zero VM, WorkspaceSnapshot</small></div>
    </div>
    """
    po_rows = []
    for p in snap["pos"]:
        po_rows.append(
            f"<tr><td class=\"mono\"><b>{escape(p['id'])}</b></td>"
            f"<td>{escape(p['supplier_name'])}</td>"
            f"<td class=\"mono\">{escape(p['sku'])}</td>"
            f"<td class=\"mono\">{p['quantity']}</td>"
            f"<td class=\"mono\">{_dollars(p['quantity'] * p['unit_cost_cents'])}</td>"
            f"<td><span class=\"badge cyan\">{escape(p['status'])}</span></td></tr>"
        )
    doc_rows = []
    for d in snap["docs"]:
        row_cls = ' class="focus-row"' if focus and d["id"] == focus else ""
        cls_badge = "deny" if d["classification"] == "restricted" else ("warn" if d["classification"] == "confidential" else "ok")
        doc_rows.append(
            f"<tr{row_cls}><td class=\"mono\"><b>{escape(d['id'])}</b></td>"
            f"<td>{escape(d['title'])}</td>"
            f"<td><span class=\"badge {cls_badge}\">{escape(d['classification'])}</span></td>"
            f"<td class=\"mono\">{escape(d['audience'])}</td></tr>"
        )
    return kpis + f"""
    <div class="grid2">
      <div class="card">
        <h3>Confidential Document Vault &amp; Purchase Orders <span class="badge cyan">Role: procurement</span></h3>
        <table>
          <thead><tr><th>Doc ID</th><th>Title</th><th>Class</th><th>Audience</th></tr></thead>
          <tbody>{''.join(doc_rows)}</tbody>
        </table>
        <h3 style="margin-top:18px">Active Supplier Purchase Orders</h3>
        <table>
          <thead><tr><th>PO</th><th>Supplier</th><th>SKU</th><th>Qty</th><th>Total</th><th>Status</th></tr></thead>
          <tbody>{''.join(po_rows)}</tbody>
        </table>
      </div>
      <div class="card guard-card">
        <h3>BYOA Harness &amp; OS Kernel Sandbox <span class="badge ok">v1.15.0</span></h3>
        <ul class="checks">
          <li><strong>Declarative agent-harness.v1</strong>Pin allowed tools, workflow roles, network mode, and CPU/file limits by SHA-256.</li>
          <li><strong>Kernel-blocked escape paths</strong>Blocks writes outside workspace, reads of <code>.ztd/vault.key</code>, raw TCP egress, and <code>ptrace</code>.</li>
          <li><strong>Bit-identical rollback</strong><code>WorkspaceSnapshot</code> verifies and restores workspace files cleanly.</li>
        </ul>
      </div>
    </div>
    """


def _render_dispatch(snap: dict[str, Any], focus: str) -> str:
    copy_a4 = next((p for p in snap["products"] if p["sku"] == "COPY-A4"), {"on_hand": 0, "reserved": 0})
    ord_1001 = next((o for o in snap["orders"] if o["id"] == "ORD-1001"), {"status": "unknown"})
    kpis = f"""
    <div class="kpi-row">
      <div class="kpi cyan"><span>COPY-A4 On Hand</span><strong>{copy_a4['on_hand']}</strong><small>Reserved: {copy_a4['reserved']} cartons</small></div>
      <div class="kpi {'ok' if ord_1001['status'] == 'shipped' else 'alert'}"><span>Acorn ORD-1001</span><strong>{escape(ord_1001['status'].upper())}</strong><small>10 cartons for Acorn Design Studio</small></div>
      <div class="kpi ok"><span>L2 Quorum</span><strong>ML-DSA-65</strong><small>K-of-N Tribunal / enrolled signers</small></div>
      <div class="kpi mag"><span>L3 Notary Binding</span><strong>TX HASH</strong><small>WebAuthn passkey or CLI PQ proof</small></div>
    </div>
    """
    route_rows = []
    for r in snap["routes"]:
        row_cls = ' class="focus-row"' if focus and r["id"] == focus else ""
        st_cls = "ok" if r["status"] in ("loaded", "delivered") else "warn"
        route_rows.append(
            f"<tr{row_cls}><td class=\"mono\"><b>{escape(r['id'])}</b></td>"
            f"<td>{escape(r['name'])}</td>"
            f"<td>{escape(r['truck_name'])}</td>"
            f"<td>{escape(r['driver_name'])}</td>"
            f"<td class=\"mono\">{escape(r['delivery_date'])}</td>"
            f"<td><span class=\"badge {st_cls}\">{escape(r['status'])}</span></td></tr>"
        )
    return kpis + f"""
    <div class="grid2">
      <div class="card">
        <h3>Delivery Routes &amp; Loading Dock <span class="badge cyan">Role: ops / driver</span></h3>
        <table>
          <thead><tr><th>Route</th><th>Run</th><th>Truck</th><th>Driver</th><th>Date</th><th>Status</th></tr></thead>
          <tbody>{''.join(route_rows)}</tbody>
        </table>
      </div>
      <div class="card guard-card">
        <h3>Action-Bound Governance <span class="badge ok">No Blank Sessions</span></h3>
        <ul class="checks">
          <li><strong>Canonical transaction hash</strong>Identity, target, payload, state root, and nonce are hashed together before signing.</li>
          <li><strong>Single-use JIT capability</strong>L5 Actuator mints one capability for the approved dispatch and dissolves it immediately.</li>
          <li><strong>Tamper-proof change control</strong>Modify one parameter after approval and L4 Warden rejects fail-closed.</li>
        </ul>
      </div>
    </div>
    """


def _render_compliance(snap: dict[str, Any], focus: str) -> str:
    kpis = f"""
    <div class="kpi-row">
      <div class="kpi deny"><span>Ops → HR Payroll</span><strong>403 LOCKED</strong><small>Refusal sealed in signed Operator receipt</small></div>
      <div class="kpi ok"><span>Evidence Store</span><strong>LOCAL-FIRST</strong><small>Encrypted SQLite + hash-chained commitments</small></div>
      <div class="kpi cyan"><span>Business Events</span><strong>{len(snap['events'])}</strong><small>Application ledger (separate from ztd receipts)</small></div>
      <div class="kpi ok"><span>Compliance Maps</span><strong>13 ASSERTS</strong><small>FedRAMP 20x CR26 &amp; NIST SP 800-53 Rev 5</small></div>
    </div>
    """
    ev_rows = []
    if snap["events"]:
        for e in snap["events"]:
            ev_rows.append(
                f"<tr><td class=\"mono\">#{e['sequence']}</td>"
                f"<td class=\"mono\">{escape(e['method'])} {escape(e['path'])}</td>"
                f"<td class=\"mono\">{escape(e['actor'])}</td>"
                f"<td class=\"mono\">{escape(e['entity_id'] or '-')}</td></tr>"
            )
    else:
        ev_rows.append('<tr><td colspan="4" class="mono">No mutations yet — reads and 403 denials leave business state untouched while ztd signs the receipt.</td></tr>')
    return kpis + f"""
    <div class="grid2">
      <div class="card">
        <h3>Restricted Boundary &amp; Application Events <span class="badge deny">HR Payroll Locked</span></h3>
        <table>
          <thead><tr><th>Endpoint</th><th>Allowed Roles</th><th>Ops Role Result</th><th>ztd Evidence</th></tr></thead>
          <tbody>
            <tr class="focus-row"><td class="mono"><b>GET /hr/payroll</b></td><td class="mono">hr, admin</td><td><span class="badge deny">403 FORBIDDEN</span></td><td><span class="badge ok">ML-DSA-65 RECEIPT</span></td></tr>
            <tr><td class="mono">GET /documents/library/DOC-301</td><td class="mono">hr, admin</td><td><span class="badge deny">404 HIDDEN</span></td><td><span class="badge ok">ML-DSA-65 RECEIPT</span></td></tr>
            <tr><td class="mono">GET /hr/employees</td><td class="mono">all staff</td><td><span class="badge ok">200 DIRECTORY ONLY</span></td><td><span class="badge ok">ML-DSA-65 RECEIPT</span></td></tr>
          </tbody>
        </table>
        <h3 style="margin-top:18px">Recent Application Mutations</h3>
        <table>
          <thead><tr><th>Seq</th><th>Operation</th><th>Actor</th><th>Entity</th></tr></thead>
          <tbody>{''.join(ev_rows)}</tbody>
        </table>
      </div>
      <div class="card guard-card">
        <h3>Cryptographic Proof, Not Log Files <span class="badge ok">Offline Verify</span></h3>
        <ul class="checks">
          <li><strong>Pre- and post-execution receipts</strong><code>EXECUTING</code> and terminal <code>COMPLETED</code>/<code>FAILED</code> receipts signed locally.</li>
          <li><strong>Offline chain verification</strong><code>ztd audit verify</code> recomputes hashes and ML-DSA-65 signatures without trusting a SaaS log server.</li>
          <li><strong>Honest compliance coverage</strong>Reports mapped and unsupported controls transparently—never inflated.</li>
        </ul>
      </div>
    </div>
    """


def _render_fleet(snap: dict[str, Any], focus: str) -> str:
    kpis = f"""
    <div class="kpi-row">
      <div class="kpi ok"><span>Transport Crypto</span><strong>ML-KEM</strong><small>TLS 1.3 FIPS 203 PQ-only key exchange</small></div>
      <div class="kpi ok"><span>PKI &amp; Receipts</span><strong>ML-DSA-65</strong><small>Pure FIPS 204; classical CAs rejected</small></div>
      <div class="kpi cyan"><span>Inbound Host Ports</span><strong>ZERO (0)</strong><small>Operators dial strictly outbound over mTLS</small></div>
      <div class="kpi mag"><span>Measured Fleet Scale</span><strong>2,000 OPS</strong><small>Enrolled in 54.8s · fan-out in 3.89s</small></div>
    </div>
    """
    emp_rows = []
    for e in snap["employees"][:8]:
        emp_rows.append(
            f"<tr><td class=\"mono\"><b>{escape(e['id'])}</b></td>"
            f"<td>{escape(e['name'])}</td>"
            f"<td>{escape(e['department'])}</td>"
            f"<td>{escape(e['title'])}</td>"
            f"<td><span class=\"badge scrub\">PAYROLL MASKED</span></td></tr>"
        )
    return kpis + f"""
    <div class="grid2">
      <div class="card">
        <h3>Company Work Directory (Public Staff View) <span class="badge cyan">Zero Payroll Leak</span></h3>
        <table>
          <thead><tr><th>ID</th><th>Employee</th><th>Department</th><th>Role</th><th>Salary / Bank</th></tr></thead>
          <tbody>{''.join(emp_rows)}</tbody>
        </table>
      </div>
      <div class="card guard-card">
        <h3>Post-Quantum Outbound Topology <span class="badge ok">FIPS 203 + 204</span></h3>
        <ul class="checks">
          <li><strong>No SSH keys or open ports on depots</strong>Every remote Operator connects outbound to <code>:8443</code> via SPIFFE mTLS.</li>
          <li><strong>Device Link Keys (v1.14.0)</strong>One-time TLS-pinned enrollment tokens eliminate plain-HTTP bootstrap listeners.</li>
          <li><strong>FIPS 140-3 Go Crypto linkage</strong>Linux AMD64 release builds link Go Cryptographic Module <code>v1.26.0</code>.</li>
        </ul>
      </div>
    </div>
    """


def _render_overview(snap: dict[str, Any], focus: str) -> str:
    low = sum(1 for p in snap["products"] if (p["on_hand"] - p["reserved"]) <= p["reorder_point"])
    open_inv = sum(1 for i in snap["invoices"] if i["status"] == "open")
    kpis = f"""
    <div class="kpi-row">
      <div class="kpi cyan"><span>Business Systems</span><strong>9 LIVE</strong><small>Storefront · CRM · Accounting · Ops · HR</small></div>
      <div class="kpi alert"><span>Active Office Alerts</span><strong>{low + open_inv}</strong><small>{low} low-stock SKUs · {open_inv} past-due invoice</small></div>
      <div class="kpi ok"><span>Local Model Custody</span><strong>AIR-GAP</strong><small>llama.cpp / Ollama + SHA-256 weight proof</small></div>
      <div class="kpi mag"><span>Live Telemetry</span><strong>TUI + WEB</strong><small>Embedded Console + SSE audit firehose</small></div>
    </div>
    """
    order_rows = []
    for o in snap["orders"]:
        st_cls = "ok" if o["status"] in ("shipped", "delivered") else "warn"
        order_rows.append(
            f"<tr><td class=\"mono\"><b>{escape(o['id'])}</b></td>"
            f"<td>{escape(o['customer_name'])}</td>"
            f"<td class=\"mono\">{_dollars(o['total_cents'])}</td>"
            f"<td><span class=\"badge {st_cls}\">{escape(o['status'])}</span></td></tr>"
        )
    return kpis + f"""
    <div class="grid2">
      <div class="card">
        <h3>Company Command Center · Orders &amp; Reconciliation <span class="badge ok">Seed {escape(snap['seed_date'])}</span></h3>
        <table>
          <thead><tr><th>Order</th><th>Customer</th><th>Total</th><th>Fulfillment Status</th></tr></thead>
          <tbody>{''.join(order_rows)}</tbody>
        </table>
      </div>
      <div class="card guard-card">
        <h3>2027 Sovereign Local AI Stack <span class="badge ok">Zero Cloud Custody</span></h3>
        <ul class="checks">
          <li><strong>Weights stay on your hardware</strong>Run open-weight models locally on llama.cpp or Ollama—fully air-gapped.</li>
          <li><strong>Provenance &amp; Observer Operators</strong>Independent SHA-256 weight attestation around every scored model call.</li>
          <li><strong>One static binary, simple UIs</strong>Embedded Browser Console (<code>/console/</code>), live <code>ztd tui</code>, and Office Hub.</li>
        </ul>
      </div>
    </div>
    """


def render_office_ui(state_dir: Path, target: str) -> str:
    params = parse_ui_params(target)
    snap = _fetch_snapshot(state_dir)
    persona_name, persona_role = VIEW_PERSONAS.get(params.view, ("Morgan Reed", "General Manager"))
    default_banner = {
        "overview": "Zero Trust Paper Company · All 9 Back-Office Systems Governed by ztd",
        "warehouse": "Alex Chen (Ops) · Morning Warehouse Stock Check & L1 Doctrine Protection",
        "finance": "Priya Shah (Controller) · Past-Due Invoice Audit Under UEI Scrubbing",
        "support": "Sam Rivera (Support) · Customer Ticket Triage Under Data-Flow Policy Guard",
        "procurement": "Jamie Park (Procurement) · Confidential Contract Review in Kernel Sandbox",
        "dispatch": "Drew Lane & Alex Chen (Dispatch) · Action-Bound Truck Loading & Shipping",
        "compliance": "Morgan Reed (Compliance) · Payroll Isolation & Cryptographic Audit Proof",
        "fleet": "Taylor Quinn (HR & Fleet) · Outbound-Only Post-Quantum Operator Fleet",
    }[params.view]
    banner_title = params.banner or default_banner
    banner_note = params.note or "Fictional regional paper distributor running real ztd post-quantum governance on localhost. A model can ask; the host decides."
    banner_cls = "banner verified" if params.phase == "AFTER" else "banner"
    ep_prefix = f"EPISODE {escape(params.episode)} · " if params.episode else ""
    phase_label = "GOVERNED & VERIFIED" if params.phase == "AFTER" else ("LIVE OFFICE STATE" if params.phase == "BEFORE" else "LIVE LOCALHOST")
    version_pill = f'<span class="pill">{escape(params.version)}</span>' if params.version else ""

    nav_html = []
    for slug, label, sub in NAV_ITEMS:
        cls = "nav-link active" if slug == params.view else "nav-link"
        nav_html.append(f'<a class="{cls}" href="/ui/?view={slug}"><strong>{escape(label)}</strong><span>{escape(sub)}</span></a>')

    renderers = {
        "overview": _render_overview,
        "warehouse": _render_warehouse,
        "finance": _render_finance,
        "support": _render_support,
        "procurement": _render_procurement,
        "dispatch": _render_dispatch,
        "compliance": _render_compliance,
        "fleet": _render_fleet,
    }
    body_html = renderers[params.view](snap, params.focus)

    return f"""<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Zero Trust Paper Company — Office Hub</title>
<style>{STYLES}</style>
</head>
<body>
  <header class="topbar">
    <div class="brand">
      <div class="logo-mark">ZTP</div>
      <div>
        <h1>Zero Trust Paper Company</h1>
        <small>Regional Paper Distribution · Office Hub (Fictional Data · Real ztd Governance)</small>
      </div>
    </div>
    <div class="top-pills">
      <span class="pill persona">{escape(persona_name)} · {escape(persona_role)}</span>
      <span class="pill guard">ztd PDP/PEP · ML-DSA-65</span>
      <span class="pill phase">{escape(phase_label)}</span>
      {version_pill}
    </div>
  </header>
  <div class="shell">
    <aside class="sidebar">
      <div class="nav-lbl">Departments</div>
      {''.join(nav_html)}
      <div class="office-motto">
        <b>Office Memo #01</b>
        "Please stop pasting supplier contracts into random chatbots. Every AI action goes through ztd." — Morgan Reed, GM
      </div>
    </aside>
    <main class="content">
      <section class="{banner_cls}">
        <div>
          <div class="banner-eyebrow">{ep_prefix}ZERO TRUST PAPER CO. · WORKSPACE VIEW</div>
          <h2>{escape(banner_title)}</h2>
          <p>{escape(banner_note)}</p>
        </div>
        <div class="banner-tag">
          <span>Execution Boundary</span>
          Host Operator (PEP)<br>0 Inbound Ports
        </div>
      </section>
      {body_html}
      <footer class="footbar">
        <span>/ui/ · Live SQLite snapshot (seed {escape(snap['seed_date'])})</span>
        <span>zerotrustdata.io · Verify, then execute.</span>
      </footer>
    </main>
  </div>
</body>
</html>
"""
