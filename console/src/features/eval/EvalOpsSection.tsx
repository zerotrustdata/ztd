// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { useState } from 'react';
import { findCommand } from '../../lib/evalHelpers';
import { useEval } from '../../state/eval';
import { CommandRunner } from './CommandRunner';

type OpsTab = 'query' | 'gates' | 'conformance' | 'evidence';

const QUERY_PRESETS = [
  { id: 'security-violations', label: 'Security violations', desc: 'Traces with security breaches or policy failures' },
  { id: 'clean-sft', label: 'Clean SFT', desc: 'Passing, clean alternating conversations suitable for SFT' },
  { id: 'failures', label: 'Failures', desc: 'Non-passing assignments across runs' },
  { id: 'thinking-traces', label: 'Thinking traces', desc: 'Completed turns carrying reasoning blocks' },
] as const;

export function EvalOpsSection() {
  const { catalog, openCommand } = useEval();
  const [tab, setTab] = useState<OpsTab>('query');
  const [activePreset, setActivePreset] = useState<string>('');

  const querySpec = findCommand(catalog, 'query');

  return (
    <div>
      <div className="row" style={{ marginBottom: 14 }}>
        <button type="button" className="chip" aria-pressed={tab === 'query'} onClick={() => setTab('query')}>
          Trace Query & Curation
        </button>
        <button type="button" className="chip" aria-pressed={tab === 'gates'} onClick={() => setTab('gates')}>
          Acceptance Gates
        </button>
        <button type="button" className="chip" aria-pressed={tab === 'conformance'} onClick={() => setTab('conformance')}>
          Governance Conformance
        </button>
        <button type="button" className="chip" aria-pressed={tab === 'evidence'} onClick={() => setTab('evidence')}>
          Evidence & Backups
        </button>
      </div>

      {tab === 'query' && (
        <div className="card">
          <div className="card-head">
            <div>
              <h2>Trace Query & Dataset Curation</h2>
              <p className="hint" style={{ margin: '2px 0 0' }}>
                Query, aggregate, stratify, sort, and export SFT or SMPO training datasets across active and archived runs.
              </p>
            </div>
          </div>
          <div className="row" style={{ marginBottom: 14 }}>
            <span className="hint">Presets:</span>
            {QUERY_PRESETS.map((p) => (
              <button
                key={p.id}
                type="button"
                className="chip"
                title={p.desc}
                aria-pressed={activePreset === p.id}
                onClick={() => setActivePreset(activePreset === p.id ? '' : p.id)}
              >
                {p.label}
              </button>
            ))}
          </div>
          {querySpec && (
            <CommandRunner
              spec={querySpec}
              prefill={
                activePreset
                  ? { commandKey: 'query', flags: { preset: activePreset, format: 'summary' } }
                  : { commandKey: 'query', flags: { format: 'summary' } }
              }
            />
          )}
        </div>
      )}

      {tab === 'gates' && (
        <div className="eval-cards-grid">
          <div className="card">
            <div className="card-head">
              <h2>Governed Inference Probe</h2>
              <span className="pill pill-accent">gates probe</span>
            </div>
            <p className="text-2" style={{ margin: '0 0 14px' }}>
              Dispatch a single non-scored governed inference probe to a local or hosted model through an active Inference Operator.
            </p>
            <button
              type="button"
              className="btn btn-primary"
              onClick={() => openCommand({ commandKey: 'gates probe', title: 'Run Governed Inference Probe' })}
            >
              Configure & run probe
            </button>
          </div>

          <div className="card">
            <div className="card-head">
              <h2>Inference Acceptance Matrix</h2>
              <span className="pill pill-accent">gates inference</span>
            </div>
            <p className="text-2" style={{ margin: '0 0 14px' }}>
              Execute the vertical inference-only acceptance gate across streaming, tool-calling, and determinism cases before launching campaigns.
            </p>
            <button
              type="button"
              className="btn btn-primary"
              onClick={() => openCommand({ commandKey: 'gates inference', title: 'Run Inference Acceptance Gate' })}
            >
              Configure & run matrix
            </button>
          </div>
        </div>
      )}

      {tab === 'conformance' && (
        <div className="eval-cards-grid">
          <div className="card">
            <div className="card-head">
              <h2>Run Conformance Suite</h2>
              <span className="pill pill-warn">conformance run</span>
            </div>
            <p className="text-2" style={{ margin: '0 0 14px' }}>
              Run deterministic zero-trust governance interlock verification against the live Gateway and Data Operator stack.
            </p>
            <button
              type="button"
              className="btn btn-primary"
              onClick={() => openCommand({ commandKey: 'conformance run', title: 'Run Governance Conformance Suite' })}
            >
              Run conformance suite
            </button>
          </div>

          <div className="card">
            <div className="card-head">
              <h2>Verify Conformance Run</h2>
              <span className="pill pill-ok">conformance verify</span>
            </div>
            <p className="text-2" style={{ margin: '0 0 14px' }}>
              Recompute every verdict offline from a persisted conformance run record, SHA-256 sidecar, and pinned actuator anchors.
            </p>
            <button
              type="button"
              className="btn"
              onClick={() => openCommand({ commandKey: 'conformance verify', title: 'Verify Conformance Run' })}
            >
              Verify persisted run
            </button>
          </div>

          <div className="card">
            <div className="card-head">
              <h2>Coverage & Recall Report</h2>
              <span className="pill pill-accent">conformance report</span>
            </div>
            <p className="text-2" style={{ margin: '0 0 14px' }}>
              Build the multi-posture coverage and recall report (JSON or Markdown) from persisted conformance runs.
            </p>
            <button
              type="button"
              className="btn"
              onClick={() => openCommand({ commandKey: 'conformance report', title: 'Build Conformance Report' })}
            >
              Generate report
            </button>
          </div>
        </div>
      )}

      {tab === 'evidence' && (
        <div className="eval-cards-grid">
          <div className="card">
            <div className="card-head">
              <h2>Backup Snapshots</h2>
              <span className="pill pill-accent">backup</span>
            </div>
            <p className="text-2" style={{ margin: '0 0 14px' }}>
              Create, inspect (`--status`), compare (`--compare`), or prune and deduplicate (`--compact`) evaluation evidence snapshots.
            </p>
            <div className="row">
              <button type="button" className="btn btn-sm btn-primary" onClick={() => openCommand({ commandKey: 'backup', title: 'Create Evaluation Backup' })}>
                Create backup
              </button>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => openCommand({ commandKey: 'backup', flags: { status: true }, title: 'Inspect Backup Status' })}
              >
                Status
              </button>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => openCommand({ commandKey: 'backup', flags: { compare: true }, title: 'Compare Backup vs Live' })}
              >
                Compare
              </button>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => openCommand({ commandKey: 'backup', flags: { compact: true }, title: 'Compact Backup Snapshots' })}
              >
                Compact snapshots
              </button>
            </div>
          </div>

          <div className="card">
            <div className="card-head">
              <h2>Restore Evidence</h2>
              <span className="pill pill-warn">restore</span>
            </div>
            <p className="text-2" style={{ margin: '0 0 14px' }}>
              Verify snapshot key-chain integrity (`--verify`) or restore sealed evaluation evidence into the runtime.
            </p>
            <div className="row">
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => openCommand({ commandKey: 'restore', flags: { verify: true }, title: 'Verify Backup Snapshot' })}
              >
                Verify snapshot
              </button>
              <button type="button" className="btn btn-sm btn-danger" onClick={() => openCommand({ commandKey: 'restore', title: 'Restore Backup Snapshot' })}>
                Restore
              </button>
            </div>
          </div>

          <div className="card">
            <div className="card-head">
              <h2>Export Encrypted Bundle</h2>
              <span className="pill pill-accent">export</span>
            </div>
            <p className="text-2" style={{ margin: '0 0 14px' }}>
              Package evaluation backups into one encrypted transfer bundle that another ztd Gateway can import.
            </p>
            <button type="button" className="btn btn-sm btn-primary" onClick={() => openCommand({ commandKey: 'export', title: 'Export Encrypted Eval Bundle' })}>
              Export bundle
            </button>
          </div>

          <div className="card">
            <div className="card-head">
              <h2>Import Transfer Bundle</h2>
              <span className="pill pill-warn">import</span>
            </div>
            <p className="text-2" style={{ margin: '0 0 14px' }}>
              Verify (`--verify`) or import an encrypted evaluation export bundle from another Gateway.
            </p>
            <div className="row">
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => openCommand({ commandKey: 'import', flags: { verify: true }, title: 'Verify Export Bundle' })}
              >
                Verify bundle
              </button>
              <button type="button" className="btn btn-sm btn-danger" onClick={() => openCommand({ commandKey: 'import', title: 'Import Export Bundle' })}>
                Import bundle
              </button>
            </div>
          </div>

          <div className="card">
            <div className="card-head">
              <h2>Compact Sealed Evidence</h2>
              <span className="pill pill-ok">compact</span>
            </div>
            <p className="text-2" style={{ margin: '0 0 14px' }}>
              Deduplicate scenario artifacts and compress existing sealed evaluation evidence under `.ztd/data/eval/`.
            </p>
            <div className="row">
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => openCommand({ commandKey: 'compact', flags: { 'dry-run': true }, title: 'Compact Evidence (Dry Run)' })}
              >
                Dry run
              </button>
              <button type="button" className="btn btn-sm btn-primary" onClick={() => openCommand({ commandKey: 'compact', title: 'Compact Sealed Evidence' })}>
                Compact now
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
