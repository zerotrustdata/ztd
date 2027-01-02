// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Models: what this Gateway's runs can bind to. The registry is frozen from
// what the Inference Operators serve; the catalog is the checked-in list the
// project knows about.

import { useMemo, useState } from 'react';
import { syncModels } from '../../lib/eval/actions';
import { bytes } from '../../lib/eval/format';
import { modelQuery, modelsQuery, type ModelScope } from '../../lib/eval/queries';
import type { EvalRoute } from '../../lib/eval/route';
import { useEvalData, useEvalQuery } from '../../state/evalData';
import { EvalLink, QueryView, useEvalNav } from './common';

const PROVIDERS = [
  { id: '', label: 'Every Inference Operator' },
  { id: 'ztd-engine', label: 'ZTD Engine' },
  { id: 'llamacpp', label: 'llama.cpp' },
  { id: 'ollama', label: 'Ollama' },
];

export function ModelsPage({ route }: { route: EvalRoute }) {
  return (
    <div className="ev-stack">
      {route.id && <ModelDetail key={route.id} tag={route.id} />}
      <ModelList openTag={route.id} />
    </div>
  );
}

function ModelList({ openTag }: { openTag?: string }) {
  const [scope, setScope] = useState<ModelScope>('all');
  const models = useEvalQuery(modelsQuery(scope));
  const [filter, setFilter] = useState('');
  const visible = useMemo(() => {
    const q = filter.trim().toLowerCase();
    return (models.data ?? []).filter((m) => !q || m.served_model_tag.toLowerCase().includes(q) || (m.model_family ?? '').toLowerCase().includes(q));
  }, [models.data, filter]);

  return (
    <>
      <SyncCard />
      <div className="card">
        <div className="card-head">
          <h2>Models</h2>
          <div className="row">
            <input
              className="input"
              type="search"
              placeholder="Filter by tag or family"
              aria-label="Filter models"
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
            />
            <div className="row" role="group" aria-label="Scope">
              {(['all', 'registry', 'catalog'] as const).map((s) => (
                <button key={s} type="button" className={`btn btn-sm ${scope === s ? 'btn-primary' : 'btn-ghost'}`} aria-pressed={scope === s} onClick={() => setScope(s)}>
                  {s === 'all' ? 'All' : s === 'registry' ? 'Registry' : 'Catalog'}
                </button>
              ))}
            </div>
          </div>
        </div>
        <QueryView result={models} what="models">
          {(data) =>
            data.length === 0 ? (
              <p className="muted">
                {scope === 'catalog'
                  ? 'The catalog is read from eval/base-model-inventory.json in the Gateway project; this Gateway has none.'
                  : 'No models yet. Sync the registry from your Inference Operator above.'}
              </p>
            ) : visible.length === 0 ? (
              <p className="muted">No model matches.</p>
            ) : (
              <div className="table-wrap">
                <table className="table">
                  <thead>
                    <tr>
                      <th>Model</th>
                      <th>Family</th>
                      <th>Size</th>
                      <th>Quantization</th>
                      <th>In</th>
                    </tr>
                  </thead>
                  <tbody>
                    {visible.map((m) => (
                      <tr key={m.served_model_tag} className={m.served_model_tag === openTag ? 'ev-row-open' : ''}>
                        <td>
                          <EvalLink to={{ page: 'models', id: m.served_model_tag }} className="ev-link mono">
                            {m.served_model_tag}
                          </EvalLink>
                        </td>
                        <td>{m.model_family ?? '—'}</td>
                        <td>{m.formatted_parameter_count ?? '—'}</td>
                        <td>{m.quantization ?? '—'}</td>
                        <td>
                          {(m.scopes ?? []).map((s) => (
                            <span key={s} className={`pill ${s === 'registry' ? 'pill-ok' : ''}`}>
                              {s}
                            </span>
                          ))}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )
          }
        </QueryView>
      </div>
    </>
  );
}

function SyncCard() {
  const { perform } = useEvalData();
  const { navigate } = useEvalNav();
  const [provider, setProvider] = useState('');
  const [busy, setBusy] = useState(false);
  return (
    <div className="card">
      <div className="card-head">
        <h2>Sync the registry</h2>
      </div>
      <p className="muted" style={{ marginTop: 0 }}>
        Freezes every model your Inference Operators serve, with its digest, so runs bind to exactly that model.
      </p>
      <form
        className="row"
        onSubmit={(e) => {
          e.preventDefault();
          setBusy(true);
          perform(syncModels({ provider: provider || undefined }))
            .then(() => navigate({ page: 'activity' }))
            .catch(() => {})
            .finally(() => setBusy(false));
        }}
      >
        <select className="input" aria-label="Provider" value={provider} onChange={(e) => setProvider(e.target.value)}>
          {PROVIDERS.map((p) => (
            <option key={p.id} value={p.id}>
              {p.label}
            </option>
          ))}
        </select>
        <button type="submit" className="btn btn-primary" disabled={busy}>
          {busy ? 'Starting…' : 'Sync now'}
        </button>
      </form>
    </div>
  );
}

function ModelDetail({ tag }: { tag: string }) {
  const model = useEvalQuery(modelQuery(tag));
  return (
    <div className="card">
      <div className="card-head">
        <h2 className="mono">{tag}</h2>
        <EvalLink to={{ page: 'models' }} className="btn btn-sm btn-ghost">
          Close
        </EvalLink>
      </div>
      <QueryView result={model} what="the model">
        {(m) => {
          const v = m.variant;
          const size = v.artifactSizeBytes;
          return (
            <>
              {m.digest_drift && (
                <div className="notice notice-warn" style={{ marginBottom: 12 }}>
                  The provider now serves a different digest than the registry froze. Sync the registry before new runs.
                </div>
              )}
              <dl className="kv ev-kv">
                <dt>Provider</dt>
                <dd>{v.providerClass ?? '—'}</dd>
                <dt>Family</dt>
                <dd>{v.modelFamily ?? '—'}</dd>
                <dt>Quantization</dt>
                <dd>{v.quantization ?? '—'}</dd>
                <dt>Context</dt>
                <dd>{v.contextLimit ? Number(v.contextLimit).toLocaleString() + ' tokens' : '—'}</dd>
                <dt>Format</dt>
                <dd>{v.modelFormat ?? '—'}</dd>
                {size !== undefined && (
                  <>
                    <dt>Weights</dt>
                    <dd>{bytes(Number(size))}</dd>
                  </>
                )}
                <dt>Digest</dt>
                <dd className="mono ev-sub">{v.modelDigest ?? '—'}</dd>
                <dt>In</dt>
                <dd>{(m.scopes ?? []).join(', ') || '—'}</dd>
              </dl>
            </>
          );
        }}
      </QueryView>
    </div>
  );
}
