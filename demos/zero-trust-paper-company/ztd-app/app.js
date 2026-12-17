// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import {
  applyOperatorHeartbeat,
  createZtdClient,
  operatorStatusAt,
  parseOperatorHeartbeat,
} from '/.well-known/ztd/client.js';

const params = new URLSearchParams(window.location.search);
const hashParams = new URLSearchParams(window.location.hash.replace(/^#/, ''));
const paperBaseUrl = resolvePaperBaseUrl(params.get('paper_url'));
const focusId = (params.get('focus') || '').trim();
const initialView = (params.get('view') || 'dispatch').trim().toLowerCase();
let enrollToken = (hashParams.get('enroll_token') || params.get('enroll_token') || '').trim();
if (enrollToken) {
  const cleanUrl = new URL(window.location.href);
  cleanUrl.searchParams.delete('enroll_token');
  hashParams.delete('enroll_token');
  cleanUrl.hash = hashParams.toString() ? `#${hashParams.toString()}` : '';
  window.history.replaceState({}, '', cleanUrl.toString());
}

const ztd = createZtdClient();

const state = {
  bootstrapped: false,
  user: null,
  posture: 'unknown',
  operators: [],
  approvals: [],
  stream: null,
  streamEvents: [],
  snapshot: null,
  previousStock: new Map(),
  view: ['dispatch', 'warehouse', 'finance', 'support', 'procurement', 'activity'].includes(initialView)
    ? initialView
    : 'dispatch',
};

const el = {
  posturePill: document.getElementById('posture-pill'),
  ssePill: document.getElementById('sse-pill'),
  opsPill: document.getElementById('ops-pill'),
  userPill: document.getElementById('user-pill'),
  authActionBtn: document.getElementById('auth-action-btn'),
  logoutBtn: document.getElementById('logout-btn'),
  banner: document.getElementById('banner'),
  viewTitle: document.getElementById('view-title'),
  viewSubtitle: document.getElementById('view-subtitle'),
  kpiRow: document.getElementById('kpi-row'),
  tableTitle: document.getElementById('table-title'),
  tableHost: document.getElementById('table-host'),
  secondaryCard: document.getElementById('secondary-card'),
  secondaryTitle: document.getElementById('secondary-title'),
  secondaryHost: document.getElementById('secondary-host'),
  paperStatus: document.getElementById('paper-status'),
  refreshPaperBtn: document.getElementById('refresh-paper-btn'),
  approvalsList: document.getElementById('approvals-list'),
  approvalCount: document.getElementById('approval-count'),
  verifyAuditBtn: document.getElementById('verify-audit-btn'),
  auditResult: document.getElementById('audit-result'),
  streamList: document.getElementById('stream-list'),
  eventCount: document.getElementById('event-count'),
  authDialog: document.getElementById('auth-dialog'),
  authForm: document.getElementById('auth-form'),
  authDialogTitle: document.getElementById('auth-dialog-title'),
  authDialogDesc: document.getElementById('auth-dialog-desc'),
  authFieldLabel: document.getElementById('auth-field-label'),
  authInput: document.getElementById('auth-input'),
  authCancelBtn: document.getElementById('auth-cancel-btn'),
  authSubmitBtn: document.getElementById('auth-submit-btn'),
};

function resolvePaperBaseUrl(raw) {
  const candidate = (raw || 'http://127.0.0.1:9100').trim().replace(/\/+$/, '');
  try {
    const u = new URL(candidate);
    if ((u.protocol === 'http:' || u.protocol === 'https:') && (u.hostname === '127.0.0.1' || u.hostname === 'localhost')) {
      return u.origin;
    }
  } catch {
    // Fall through to default loopback endpoint.
  }
  return 'http://127.0.0.1:9100';
}

function showBanner(message, tone = 'success') {
  el.banner.textContent = message;
  el.banner.classList.remove('hidden', 'banner-error', 'banner-info');
  if (tone === 'error') el.banner.classList.add('banner-error');
  if (tone === 'info') el.banner.classList.add('banner-info');
}

function clearBanner() {
  el.banner.classList.add('hidden');
  el.banner.textContent = '';
}

function formatDollars(cents) {
  return `$${(Number(cents || 0) / 100).toLocaleString('en-US', {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  })}`;
}

function shortHash(hash) {
  if (!hash || hash.length <= 20) return hash || '—';
  return `${hash.slice(0, 12)}…${hash.slice(-8)}`;
}

function setPill(node, text, tone) {
  node.textContent = text;
  node.className = `pill pill-${tone}`;
}

function formatUserLabel(user) {
  if (!user) return '';
  if (user.display_name) return user.display_name;
  if (user.name) return user.name;
  if (user.id && user.id.length > 12) return `Owner (${user.id.slice(0, 8)})`;
  return user.id || 'Owner';
}

function renderAuthState() {
  if (state.user) {
    el.userPill.textContent = formatUserLabel(state.user);
    el.userPill.classList.remove('hidden');
    el.authActionBtn.classList.add('hidden');
    el.logoutBtn.classList.remove('hidden');
  } else {
    el.userPill.classList.add('hidden');
    el.logoutBtn.classList.add('hidden');
    el.authActionBtn.classList.remove('hidden');
    if (enrollToken) {
      el.authActionBtn.textContent = 'Enroll Passkey';
    } else {
      el.authActionBtn.textContent = state.bootstrapped ? 'Sign In with Passkey' : 'Register Passkey';
    }
  }
}

function renderOperatorsPill() {
  const now = Date.now();
  const total = state.operators.length;
  const active = state.operators.filter((op) => operatorStatusAt(op, now) === 'active').length;
  if (total === 0) {
    setPill(el.opsPill, 'OPERATORS: 0', 'muted');
  } else if (active === total) {
    setPill(el.opsPill, `OPERATORS: ${active}/${total} ONLINE`, 'acid');
  } else {
    setPill(el.opsPill, `OPERATORS: ${active}/${total} ONLINE`, 'amber');
  }
}

function renderApprovals() {
  const list = state.approvals;
  setPill(el.approvalCount, `${list.length} PENDING`, list.length > 0 ? 'amber' : 'acid');
  el.approvalsList.replaceChildren();

  if (!state.user) {
    const msg = document.createElement('div');
    msg.className = 'empty-state';
    msg.textContent = 'Register or sign in with your WebAuthn passkey to ratify L3 Notary approvals.';
    el.approvalsList.appendChild(msg);
    return;
  }

  if (list.length === 0) {
    const msg = document.createElement('div');
    msg.className = 'empty-state';
    msg.textContent = 'No pending L3 approvals. New agent mutations appear here automatically via SSE.';
    el.approvalsList.appendChild(msg);
    return;
  }

  for (const item of list) {
    const card = document.createElement('div');
    card.className = 'approval-item';
    card.dataset.txHash = item.transaction_hash;

    const meta = document.createElement('div');
    meta.className = 'approval-meta';

    const tool = document.createElement('span');
    tool.className = 'approval-tool mono';
    tool.textContent = item.tool_name || 'governed_action';

    const badge = document.createElement('span');
    badge.className = 'pill pill-amber';
    badge.textContent = 'L3 NOTARY';

    meta.append(tool, badge);

    const hashLine = document.createElement('div');
    hashLine.className = 'approval-hash mono';
    hashLine.textContent = `tx: ${shortHash(item.transaction_hash)}`;

    const actions = document.createElement('div');
    actions.className = 'approval-actions';

    const approveBtn = document.createElement('button');
    approveBtn.type = 'button';
    approveBtn.className = 'btn btn-acid btn-sm';
    approveBtn.dataset.action = 'approve';
    approveBtn.textContent = 'Approve with Passkey';
    approveBtn.addEventListener('click', () => handleApprove(item.transaction_hash, approveBtn));

    const denyBtn = document.createElement('button');
    denyBtn.type = 'button';
    denyBtn.className = 'btn btn-danger btn-sm';
    denyBtn.dataset.action = 'deny';
    denyBtn.textContent = 'Deny';
    denyBtn.addEventListener('click', () => handleDeny(item.transaction_hash, denyBtn));

    actions.append(approveBtn, denyBtn);
    card.append(meta, hashLine, actions);
    el.approvalsList.appendChild(card);
  }
}

function appendStreamEvent(ev) {
  const timeStr = new Date().toLocaleTimeString('en-US', { hour12: false });
  state.streamEvents.unshift({ type: ev.type || 'event', time: timeStr });
  if (state.streamEvents.length > 20) state.streamEvents.length = 20;

  setPill(el.eventCount, `${state.streamEvents.length} EVENTS`, 'cyan');
  el.streamList.replaceChildren();

  for (const entry of state.streamEvents) {
    const li = document.createElement('li');
    li.className = 'stream-item';
    const typeSpan = document.createElement('span');
    typeSpan.className = 'stream-type mono';
    typeSpan.textContent = entry.type;
    const timeSpan = document.createElement('span');
    timeSpan.className = 'stream-time mono';
    timeSpan.textContent = entry.time;
    li.append(typeSpan, timeSpan);
    el.streamList.appendChild(li);
  }
}

function buildTable(headers, rows) {
  const table = document.createElement('table');
  const thead = document.createElement('thead');
  const headRow = document.createElement('tr');
  for (const label of headers) {
    const th = document.createElement('th');
    th.textContent = label;
    headRow.appendChild(th);
  }
  thead.appendChild(headRow);
  table.appendChild(thead);

  const tbody = document.createElement('tbody');
  for (const row of rows) {
    const tr = document.createElement('tr');
    if (row.highlight) tr.classList.add('row-highlight');
    if (row.updated) tr.classList.add('row-updated');
    for (const cell of row.cells) {
      const td = document.createElement('td');
      if (cell && typeof cell === 'object' && cell.kind === 'chip') {
        const chip = document.createElement('span');
        chip.className = `status-chip ${cell.tone || ''}`;
        chip.textContent = cell.text;
        td.appendChild(chip);
      } else if (cell && typeof cell === 'object' && cell.mono) {
        td.className = 'mono';
        td.textContent = String(cell.text);
      } else {
        td.textContent = String(cell ?? '');
      }
      tr.appendChild(td);
    }
    tbody.appendChild(tr);
  }
  table.appendChild(tbody);
  return table;
}

function statusChip(raw) {
  const text = String(raw || '').toUpperCase();
  let tone = 'info';
  if (['SHIPPED', 'DELIVERED', 'PAID', 'LOADED', 'RESOLVED', 'RECEIVED'].includes(text)) {
    tone = 'good';
  } else if (['OPEN', 'PLANNED', 'PENDING', 'CONFIRMED', 'ORDERED'].includes(text)) {
    tone = 'warn';
  }
  return { kind: 'chip', text, tone };
}

function renderKpis(snap) {
  const totalUnits = (snap.products || []).reduce((acc, p) => acc + Number(p.on_hand || 0), 0);
  const openOrders = (snap.orders || []).filter((o) => o.status !== 'delivered').length;
  const openInvoices = (snap.invoices || []).filter((i) => i.status !== 'paid').length;
  const activeRoutes = (snap.routes || []).length;

  const items = [
    { label: 'Warehouse Stock', value: String(totalUnits), tone: '' },
    { label: 'Active Orders', value: String(openOrders), tone: 'kpi-acid' },
    { label: 'Open Invoices', value: String(openInvoices), tone: 'kpi-amber' },
    { label: 'Dispatch Routes', value: String(activeRoutes), tone: '' },
  ];

  el.kpiRow.replaceChildren();
  for (const item of items) {
    const div = document.createElement('div');
    div.className = `kpi ${item.tone}`.trim();
    const span = document.createElement('span');
    span.textContent = item.label;
    const strong = document.createElement('strong');
    strong.textContent = item.value;
    div.append(span, strong);
    el.kpiRow.appendChild(div);
  }
}

function renderPaperView() {
  for (const tab of document.querySelectorAll('.tab')) {
    tab.classList.toggle('active', tab.dataset.view === state.view);
  }

  const snap = state.snapshot;
  if (!snap) {
    el.tableHost.replaceChildren();
    const empty = document.createElement('div');
    empty.className = 'empty-state';
    empty.textContent = `Connecting to Paper Company API at ${paperBaseUrl}/ui/snapshot.json…`;
    el.tableHost.appendChild(empty);
    el.secondaryCard.classList.add('hidden');
    return;
  }

  renderKpis(snap);
  el.secondaryCard.classList.add('hidden');

  if (state.view === 'dispatch') {
    el.viewTitle.textContent = 'Dispatch & Delivery Routes';
    el.viewSubtitle.textContent = 'Drew Lane & Alex Chen — Loading trucks deducts reserved cartons and ships customer orders';
    el.tableTitle.textContent = 'Delivery Routes & Orders';
    const routeRows = (snap.routes || []).map((r) => ({
      highlight: focusId === r.id,
      updated: r.status === 'loaded',
      cells: [
        { mono: true, text: r.id },
        r.name,
        r.truck_name,
        r.driver_name,
        r.delivery_date,
        statusChip(r.status),
      ],
    }));
    el.tableHost.replaceChildren(
      buildTable(['Route', 'Run Name', 'Truck', 'Driver', 'Date', 'Status'], routeRows),
    );

    el.secondaryCard.classList.remove('hidden');
    el.secondaryTitle.textContent = 'Customer Orders & Primary Paper Stock';
    const orderRows = (snap.orders || []).map((o) => ({
      updated: o.status === 'shipped',
      cells: [
        { mono: true, text: o.id },
        o.customer_name,
        formatDollars(o.total_cents),
        statusChip(o.status),
      ],
    }));
    const copyA4 = (snap.products || []).find((p) => p.sku === 'COPY-A4') || (snap.products || [])[0];
    if (copyA4) {
      const prev = state.previousStock.get(copyA4.sku);
      orderRows.push({
        updated: prev !== undefined && prev !== copyA4.on_hand,
        cells: [
          { mono: true, text: copyA4.sku },
          `${copyA4.name} (${copyA4.location})`,
          `On Hand: ${copyA4.on_hand} · Reserved: ${copyA4.reserved}`,
          statusChip(prev !== undefined && prev !== copyA4.on_hand ? 'UPDATED' : 'IN STOCK'),
        ],
      });
    }
    el.secondaryHost.replaceChildren(
      buildTable(['Record', 'Account / Item', 'Amount / Stock', 'Status'], orderRows),
    );
    return;
  }

  if (state.view === 'warehouse') {
    el.viewTitle.textContent = 'Warehouse Inventory';
    el.viewSubtitle.textContent = 'Alex Chen — Live SKU stock levels, reservations, and reorder thresholds';
    el.tableTitle.textContent = 'SKU Inventory';
    const rows = (snap.products || []).map((p) => {
      const prev = state.previousStock.get(p.sku);
      return {
        highlight: focusId === p.sku,
        updated: prev !== undefined && prev !== p.on_hand,
        cells: [
          { mono: true, text: p.sku },
          p.name,
          p.location,
          p.on_hand,
          p.reserved,
          formatDollars(p.price_cents),
        ],
      };
    });
    el.tableHost.replaceChildren(
      buildTable(['SKU', 'Product', 'Bay', 'On Hand', 'Reserved', 'Unit Price'], rows),
    );
    return;
  }

  if (state.view === 'finance') {
    el.viewTitle.textContent = 'Finance & Accounts Receivable';
    el.viewSubtitle.textContent = 'Priya Shah — Invoices and payment reconciliation (payroll rows excluded)';
    el.tableTitle.textContent = 'Customer Invoices';
    const rows = (snap.invoices || []).map((inv) => ({
      highlight: focusId === inv.id,
      cells: [
        { mono: true, text: inv.id },
        inv.customer_name,
        { mono: true, text: inv.order_id },
        inv.due_date,
        formatDollars(inv.total_cents),
        formatDollars(inv.paid_cents),
        statusChip(inv.status),
      ],
    }));
    el.tableHost.replaceChildren(
      buildTable(['Invoice', 'Customer', 'Order', 'Due', 'Total', 'Paid', 'Status'], rows),
    );
    return;
  }

  if (state.view === 'support') {
    el.viewTitle.textContent = 'Customer Support Desk';
    el.viewSubtitle.textContent = 'Sam Rivera — Open customer delivery and fulfillment inquiries';
    el.tableTitle.textContent = 'Support Tickets';
    const rows = (snap.tickets || []).map((t) => ({
      highlight: focusId === t.id,
      cells: [
        { mono: true, text: t.id },
        t.customer_name,
        { mono: true, text: t.order_id },
        t.subject,
        t.assignee,
        statusChip(t.status),
      ],
    }));
    el.tableHost.replaceChildren(
      buildTable(['Ticket', 'Customer', 'Order', 'Subject', 'Assignee', 'Status'], rows),
    );
    return;
  }

  if (state.view === 'procurement') {
    el.viewTitle.textContent = 'Procurement & Mill Orders';
    el.viewSubtitle.textContent = 'Jamie Park — Supplier purchase orders awaiting receiving dock sign-off';
    el.tableTitle.textContent = 'Purchase Orders';
    const rows = (snap.pos || []).map((po) => ({
      highlight: focusId === po.id,
      cells: [
        { mono: true, text: po.id },
        po.supplier_name,
        { mono: true, text: po.sku },
        po.quantity,
        formatDollars(po.unit_cost_cents),
        po.expected_date,
        statusChip(po.status),
      ],
    }));
    el.tableHost.replaceChildren(
      buildTable(['PO', 'Supplier', 'SKU', 'Qty', 'Unit Cost', 'Expected', 'Status'], rows),
    );
    return;
  }

  el.viewTitle.textContent = 'Company Business Events';
  el.viewSubtitle.textContent = 'Morgan Reed — Recent state mutations recorded in Paper Company SQLite';
  el.tableTitle.textContent = 'Latest Business Mutations';
  const evRows = (snap.events || []).map((ev) => ({
    cells: [
      { mono: true, text: `#${ev.sequence}` },
      ev.actor,
      { mono: true, text: `${ev.method} ${ev.path}` },
      { mono: true, text: ev.entity_id || '—' },
      ev.created_at,
    ],
  }));
  el.tableHost.replaceChildren(
    buildTable(['Seq', 'Actor', 'Operation', 'Entity', 'Timestamp'], evRows),
  );
}

let snapshotReqSeq = 0;
let sseRefreshTimer = null;

function scheduleSseRefresh() {
  if (sseRefreshTimer !== null) return;
  sseRefreshTimer = window.setTimeout(() => {
    sseRefreshTimer = null;
    void refreshAuthenticatedData();
    void loadPaperSnapshot();
  }, 200);
}

async function loadPaperSnapshot() {
  const reqSeq = ++snapshotReqSeq;
  try {
    const res = await fetch(`${paperBaseUrl}/ui/snapshot.json`, { cache: 'no-store' });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const body = await res.json();
    if (reqSeq !== snapshotReqSeq) return;
    const next = body.data || body;
    if (state.snapshot && Array.isArray(state.snapshot.products)) {
      for (const p of state.snapshot.products) {
        if (!state.previousStock.has(p.sku)) {
          state.previousStock.set(p.sku, p.on_hand);
        }
      }
    }
    state.snapshot = next;
    setPill(el.paperStatus, 'PAPER API: LIVE', 'acid');
    renderPaperView();
  } catch {
    if (reqSeq !== snapshotReqSeq) return;
    setPill(el.paperStatus, 'PAPER API: OFFLINE', 'red');
    renderPaperView();
  }
}

async function refreshAuthenticatedData() {
  if (!state.user) return;
  try {
    const [ops, approvals] = await Promise.all([ztd.operators(), ztd.approvals()]);
    state.operators = ops;
    state.approvals = approvals;
    renderOperatorsPill();
    renderApprovals();
  } catch (err) {
    showBanner(`Gateway refresh error: ${err.message}`, 'error');
  }
}

function startStream() {
  if (state.stream) {
    state.stream.stop();
    state.stream = null;
  }
  state.stream = ztd.stream(
    (ev) => {
      appendStreamEvent(ev);
      if (ev.type === 'ztd.v1.operator.heartbeat.received' && ev.data) {
        const hb = parseOperatorHeartbeat(ev.data);
        if (hb) {
          state.operators = applyOperatorHeartbeat(state.operators, hb);
          renderOperatorsPill();
        }
        return;
      }
      if (ev.type === 'ztd.v1.platform.approvals.changed') {
        void refreshAuthenticatedData();
        void loadPaperSnapshot();
        return;
      }
      if (ev.type && (ev.type.includes('receipt') || ev.type.includes('completed') || ev.type.includes('operator'))) {
        scheduleSseRefresh();
      }
    },
    (connState) => {
      if (connState === 'open') {
        setPill(el.ssePill, 'SSE: LIVE', 'acid');
      } else if (connState === 'connecting') {
        setPill(el.ssePill, 'SSE: CONNECTING', 'amber');
      } else {
        setPill(el.ssePill, 'SSE: OFFLINE', 'muted');
      }
    },
  );
}

async function handleApprove(txHash, btn) {
  btn.disabled = true;
  btn.textContent = 'Signing passkey…';
  try {
    const outcome = await ztd.approve(txHash, () => {
      btn.textContent = 'Executing…';
    });
    if (!outcome.ok) {
      showBanner(`Approval rejected (${outcome.status}): ${outcome.message}`, 'error');
      btn.disabled = false;
      btn.textContent = 'Approve with Passkey';
      await refreshAuthenticatedData();
      return;
    }
    showBanner(`L3 Notary passkey approved ${shortHash(txHash)} — Operator executing governed action`, 'success');
    await Promise.all([refreshAuthenticatedData(), loadPaperSnapshot()]);
    window.setTimeout(() => {
      void loadPaperSnapshot();
      void refreshAuthenticatedData();
    }, 900);
  } catch (err) {
    showBanner(`Approval failed: ${err.message}`, 'error');
    btn.disabled = false;
    btn.textContent = 'Approve with Passkey';
  }
}

async function handleDeny(txHash, btn) {
  btn.disabled = true;
  try {
    await ztd.deny(txHash);
    showBanner(`Denied transaction ${shortHash(txHash)}`, 'info');
    await refreshAuthenticatedData();
  } catch (err) {
    showBanner(`Deny failed: ${err.message}`, 'error');
    btn.disabled = false;
  }
}

async function handleVerifyAudit() {
  el.verifyAuditBtn.disabled = true;
  el.verifyAuditBtn.textContent = 'Verifying…';
  try {
    const res = await ztd.auditVerify();
    el.auditResult.replaceChildren();
    el.auditResult.classList.remove('ok', 'fail');

    const title = document.createElement('div');
    title.className = 'audit-title';

    const detail = document.createElement('div');
    detail.className = 'mono';

    if (res.ok || res.valid) {
      el.auditResult.classList.add('ok');
      title.textContent = 'AUDIT CHAIN INTACT · CRYPTOGRAPHICALLY VERIFIED';
      detail.textContent = `Head seq=${res.head_seq ?? 0} · hash=${shortHash(res.head_hash || '')}`;
    } else {
      el.auditResult.classList.add('fail');
      title.textContent = 'AUDIT CHAIN VERIFICATION FAILED';
      detail.textContent = String(res.error || 'Unknown error');
    }
    el.auditResult.append(title, detail);
  } catch (err) {
    el.auditResult.replaceChildren();
    el.auditResult.classList.remove('ok');
    el.auditResult.classList.add('fail');
    el.auditResult.textContent = `Verify error: ${err.message}`;
  } finally {
    el.verifyAuditBtn.disabled = false;
    el.verifyAuditBtn.textContent = 'Verify Chain';
  }
}

async function handleAuthButtonClick() {
  if (enrollToken) {
    el.authActionBtn.disabled = true;
    el.authActionBtn.textContent = 'Enrolling Passkey…';
    try {
      const user = await ztd.enroll(enrollToken);
      enrollToken = '';
      state.bootstrapped = true;
      state.user = user;
      renderAuthState();
      showBanner(`Passkey enrolled & signed in as ${formatUserLabel(user)} via WebAuthn`, 'success');
      await refreshAuthenticatedData();
      startStream();
    } catch (err) {
      showBanner(`Passkey enrollment failed: ${err.message}`, 'error');
      el.authActionBtn.textContent = 'Enroll Passkey';
    } finally {
      el.authActionBtn.disabled = false;
    }
    return;
  }
  openAuthDialog();
}

function openAuthDialog() {
  if (state.bootstrapped) {
    el.authDialogTitle.textContent = 'Sign In with Passkey';
    el.authDialogDesc.textContent = 'Authenticate with your Gateway passkey to unlock L3 Notary approvals and live SSE.';
    el.authFieldLabel.textContent = 'User ID';
    el.authInput.value = '';
    el.authInput.placeholder = 'user_...';
    el.authSubmitBtn.textContent = 'Sign In with Passkey';
  } else {
    el.authDialogTitle.textContent = 'Register First Passkey';
    el.authDialogDesc.textContent = 'Bootstrap this ztd Gateway with a WebAuthn passkey (same-origin HTTPS).';
    el.authFieldLabel.textContent = 'Display Name';
    el.authInput.value = 'Morgan Reed';
    el.authSubmitBtn.textContent = 'Register Passkey';
  }
  el.authDialog.showModal();
}

async function submitAuthForm(ev) {
  ev.preventDefault();
  const value = el.authInput.value.trim();
  if (!value) return;
  el.authSubmitBtn.disabled = true;
  el.authSubmitBtn.textContent = 'Touch Passkey…';
  try {
    const user = state.bootstrapped
      ? await ztd.signIn(value)
      : await ztd.registerBootstrap(value);
    state.bootstrapped = true;
    state.user = user;
    el.authDialog.close();
    renderAuthState();
    showBanner(`Authenticated as ${formatUserLabel(user)} via WebAuthn passkey`, 'success');
    await refreshAuthenticatedData();
    startStream();
  } catch (err) {
    showBanner(`Passkey ceremony failed: ${err.message}`, 'error');
  } finally {
    el.authSubmitBtn.disabled = false;
    el.authSubmitBtn.textContent = state.bootstrapped ? 'Sign In with Passkey' : 'Register Passkey';
  }
}

async function handleLogout() {
  try {
    await ztd.logout();
  } catch {
    // Ignore logout errors when session already expired.
  }
  if (state.stream) {
    state.stream.stop();
    state.stream = null;
  }
  state.user = null;
  state.approvals = [];
  state.operators = [];
  setPill(el.ssePill, 'SSE: IDLE', 'muted');
  renderAuthState();
  renderOperatorsPill();
  renderApprovals();
  clearBanner();
}

async function init() {
  for (const tab of document.querySelectorAll('.tab')) {
    tab.addEventListener('click', () => {
      state.view = tab.dataset.view;
      renderPaperView();
    });
  }
  el.refreshPaperBtn.addEventListener('click', () => void loadPaperSnapshot());
  el.authActionBtn.addEventListener('click', () => void handleAuthButtonClick());
  el.authCancelBtn.addEventListener('click', () => el.authDialog.close());
  el.authForm.addEventListener('submit', (ev) => void submitAuthForm(ev));
  el.logoutBtn.addEventListener('click', () => void handleLogout());
  el.verifyAuditBtn.addEventListener('click', () => void handleVerifyAudit());

  ztd.onUnauthorized(() => {
    if (state.stream) {
      state.stream.stop();
      state.stream = null;
    }
    state.user = null;
    state.approvals = [];
    state.operators = [];
    setPill(el.ssePill, 'SSE: IDLE', 'muted');
    renderAuthState();
    renderOperatorsPill();
    renderApprovals();
  });

  await loadPaperSnapshot();

  try {
    const [health, boot, me] = await Promise.all([
      ztd.health().catch(() => ({})),
      ztd.bootstrapStatus(),
      ztd.me(),
    ]);
    state.bootstrapped = Boolean(boot.bootstrapped);
    state.user = me;
    const posture = String(health.posture || health.governance_posture || 'unknown').toUpperCase();
    state.posture = posture;
    setPill(el.posturePill, `POSTURE: ${posture}`, 'cyan');
    renderAuthState();
    renderApprovals();

    if (state.user) {
      await refreshAuthenticatedData();
      startStream();
    }
  } catch (err) {
    setPill(el.posturePill, 'GATEWAY: ERROR', 'red');
    showBanner(`Could not reach ztd Gateway: ${err.message}`, 'error');
  }

  window.setInterval(() => {
    renderOperatorsPill();
  }, 15000);
}

void init();
