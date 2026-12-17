// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { useCallback, useEffect, useState } from 'react';
import { Empty } from '../../components/ui';
import { formatJSONPretty } from '../../lib/evalHelpers';
import type {
  EvalFormationListPayload,
  EvalFormationShowPayload,
  EvalFormationSummary,
  EvalModelListPayload,
  EvalModelRow,
  EvalSuiteListPayload,
  EvalSuiteShowPayload,
  EvalSuiteSummary,
} from '../../lib/evalTypes';
import { useEval } from '../../state/eval';
import { errorText, useToast } from '../../state/toast';

type CatalogTab = 'models' | 'suites' | 'formations';

export function EvalCatalogSection() {
  const { execCommand, openCommand } = useEval();
  const toast = useToast();
  const [tab, setTab] = useState<CatalogTab>('models');

  /* ---- Models state ---- */
  const [models, setModels] = useState<EvalModelRow[]>([]);
  const [modelScope, setModelScope] = useState('all');
  const [modelFamily, setModelFamily] = useState('');
  const [modelProvider, setModelProvider] = useState('');
  const [modelMaxParams, setModelMaxParams] = useState('');
  const [modelsLoaded, setModelsLoaded] = useState(false);
  const [modelsError, setModelsError] = useState<string | null>(null);
  const [modelDetail, setModelDetail] = useState<unknown>(null);

  /* ---- Suites state ---- */
  const [suites, setSuites] = useState<EvalSuiteSummary[]>([]);
  const [suitesLoaded, setSuitesLoaded] = useState(false);
  const [suitesError, setSuitesError] = useState<string | null>(null);
  const [suiteDetail, setSuiteDetail] = useState<EvalSuiteShowPayload | null>(null);
  const [suiteExportText, setSuiteExportText] = useState<string | null>(null);

  /* ---- Formations state ---- */
  const [formations, setFormations] = useState<EvalFormationSummary[]>([]);
  const [formationsLoaded, setFormationsLoaded] = useState(false);
  const [formationsError, setFormationsError] = useState<string | null>(null);
  const [formationDetail, setFormationDetail] = useState<EvalFormationShowPayload | null>(null);

  const loadModels = useCallback(async () => {
    try {
      const flags: { name: string; value?: string; values?: string[]; bool?: boolean }[] = [
        { name: 'scope', value: modelScope },
        { name: 'detailed', bool: true },
      ];
      if (modelFamily.trim()) flags.push({ name: 'family', values: [modelFamily.trim()] });
      if (modelProvider.trim()) flags.push({ name: 'provider', values: [modelProvider.trim()] });
      if (modelMaxParams.trim()) flags.push({ name: 'max-params', value: modelMaxParams.trim() });
      const res = await execCommand<EvalModelListPayload>({
        command: ['models', 'list'],
        flags,
        json_output: true,
      });
      if (!res.ok) setModelsError(res.error || 'Failed to load models.');
      else {
        setModels(res.data?.variants ?? []);
        setModelsError(null);
      }
    } catch (err) {
      setModelsError(errorText(err));
    } finally {
      setModelsLoaded(true);
    }
  }, [execCommand, modelScope, modelFamily, modelProvider, modelMaxParams]);

  const loadSuites = useCallback(async () => {
    try {
      const res = await execCommand<EvalSuiteListPayload>({ command: ['suites', 'list'], json_output: true });
      if (!res.ok) setSuitesError(res.error || 'Failed to load suites.');
      else {
        setSuites(res.data?.suites ?? []);
        setSuitesError(null);
      }
    } catch (err) {
      setSuitesError(errorText(err));
    } finally {
      setSuitesLoaded(true);
    }
  }, [execCommand]);

  const loadFormations = useCallback(async () => {
    try {
      const res = await execCommand<EvalFormationListPayload>({ command: ['formations', 'list'], json_output: true });
      if (!res.ok) setFormationsError(res.error || 'Failed to load formations.');
      else {
        setFormations(res.data?.formations ?? []);
        setFormationsError(null);
      }
    } catch (err) {
      setFormationsError(errorText(err));
    } finally {
      setFormationsLoaded(true);
    }
  }, [execCommand]);

  useEffect(() => {
    if (tab === 'models') void loadModels();
    else if (tab === 'suites') void loadSuites();
    else void loadFormations();
  }, [tab, loadModels, loadSuites, loadFormations]);

  const openSuiteUpdateWithExport = async (suiteId: string) => {
    try {
      const res = await execCommand({ command: ['suites', 'export'], args: [suiteId], json_output: false });
      if (!res.ok) throw new Error(res.error || 'Failed to export suite definition.');
      openCommand({
        commandKey: 'suites update',
        inlineFiles: { 'arg:0': { name: `${suiteId}.json`, content: res.stdout || '' } },
        title: `Update Suite ${suiteId}`,
      });
    } catch (err) {
      toast('error', errorText(err));
    }
  };

  const inspectSuiteExport = async (suiteId: string, subcmd: 'export' | 'web-replay') => {
    try {
      const res = await execCommand({ command: ['suites', subcmd], args: [suiteId], json_output: false });
      if (!res.ok) throw new Error(res.error || `Failed to run suites ${subcmd}.`);
      setSuiteExportText(res.stdout || '');
    } catch (err) {
      toast('error', errorText(err));
    }
  };

  return (
    <div>
      <div className="row" style={{ marginBottom: 14 }}>
        <button type="button" className="chip" aria-pressed={tab === 'models'} onClick={() => setTab('models')}>
          Models
        </button>
        <button type="button" className="chip" aria-pressed={tab === 'suites'} onClick={() => setTab('suites')}>
          Suites
        </button>
        <button type="button" className="chip" aria-pressed={tab === 'formations'} onClick={() => setTab('formations')}>
          Formations
        </button>
      </div>

      {tab === 'models' && (
        <div className="card">
          <div className="card-head">
            <div>
              <h2>Model Catalog & Frozen Registry</h2>
              <p className="hint" style={{ margin: '2px 0 0' }}>
                Add, import, freeze from live provider, pull, diff, check hosted drift, train LoRA, or remove models.
              </p>
            </div>
            <div className="row">
              <button type="button" className="btn btn-sm btn-primary" onClick={() => openCommand({ commandKey: 'models add', title: 'Add Model' })}>
                Add
              </button>
              <button type="button" className="btn btn-sm" onClick={() => openCommand({ commandKey: 'models freeze', title: 'Freeze Live Provider Inventory' })}>
                Freeze
              </button>
              <button type="button" className="btn btn-sm" onClick={() => openCommand({ commandKey: 'models pull', title: 'Pull Models to Inference Provider' })}>
                Pull
              </button>
              <button type="button" className="btn btn-sm" onClick={() => openCommand({ commandKey: 'models import', title: 'Import Catalog Models to Registry' })}>
                Import
              </button>
              <button type="button" className="btn btn-sm" onClick={() => openCommand({ commandKey: 'models diff', title: 'Diff Catalog, Registry, and Provider' })}>
                Diff
              </button>
              <button type="button" className="btn btn-sm" onClick={() => openCommand({ commandKey: 'models drift', title: 'Check Hosted-Provider Snapshot Drift' })}>
                Drift
              </button>
              <button type="button" className="btn btn-sm" onClick={() => openCommand({ commandKey: 'models train', title: 'Train LoRA Adapter' })}>
                Train LoRA
              </button>
              <button type="button" className="btn btn-sm btn-ghost" onClick={() => void loadModels()}>
                Refresh
              </button>
            </div>
          </div>

          <div className="row" style={{ marginBottom: 14 }}>
            <select
              className="input"
              style={{ maxWidth: 140, padding: '6px 10px' }}
              aria-label="Model scope"
              value={modelScope}
              onChange={(e) => setModelScope(e.target.value)}
            >
              <option value="all">Scope: all</option>
              <option value="registry">Scope: registry</option>
              <option value="catalog">Scope: catalog</option>
            </select>
            <input
              type="text"
              className="input"
              style={{ maxWidth: 160, padding: '6px 10px' }}
              placeholder="Family (e.g. gemma4)"
              value={modelFamily}
              onChange={(e) => setModelFamily(e.target.value)}
            />
            <input
              type="text"
              className="input"
              style={{ maxWidth: 160, padding: '6px 10px' }}
              placeholder="Provider (e.g. ollama)"
              value={modelProvider}
              onChange={(e) => setModelProvider(e.target.value)}
            />
            <input
              type="text"
              className="input"
              style={{ maxWidth: 140, padding: '6px 10px' }}
              placeholder="Max params (12b)"
              value={modelMaxParams}
              onChange={(e) => setModelMaxParams(e.target.value)}
            />
          </div>

          {modelsError && <div className="notice notice-error" style={{ marginBottom: 12 }}>{modelsError}</div>}

          {modelsLoaded && models.length === 0 ? (
            <Empty title="No models matched">Adjust filters, import from catalog, or freeze from your live provider.</Empty>
          ) : (
            <div className="table-wrap">
              <table className="table">
                <thead>
                  <tr>
                    <th>Served Tag</th>
                    <th>Family</th>
                    <th>Params / Quant</th>
                    <th>Scopes</th>
                    <th className="actions">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {models.map((m) => (
                    <tr key={`${m.variant_id}-${m.served_model_tag}`}>
                      <td>
                        <button
                          type="button"
                          className="api-type-ref mono"
                          onClick={async () => {
                            const res = await execCommand({ command: ['models', 'show'], args: [m.served_model_tag], json_output: true });
                            setModelDetail(res.ok ? res.data ?? res.stdout : { error: res.error });
                          }}
                        >
                          {m.served_model_tag}
                        </button>
                        <div className="hint mono">{m.variant_id}</div>
                      </td>
                      <td className="text-2">{m.model_family || '—'}</td>
                      <td className="mono">
                        {m.formatted_parameter_count || '—'} {m.quantization ? `· ${m.quantization}` : ''}
                      </td>
                      <td>
                        <div className="row" style={{ gap: 4 }}>
                          {(m.scopes ?? []).map((sc) => (
                            <span key={sc} className={`pill ${sc === 'registry' ? 'pill-ok' : 'pill-accent'}`}>
                              {sc}
                            </span>
                          ))}
                        </div>
                      </td>
                      <td className="actions">
                        <div className="row" style={{ justifyContent: 'flex-end', gap: 4 }}>
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() => openCommand({ commandKey: 'models pull', args: [m.served_model_tag], title: `Pull ${m.served_model_tag}` })}
                          >
                            Pull
                          </button>
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() => openCommand({ commandKey: 'gates probe', args: [m.served_model_tag], title: `Probe ${m.served_model_tag}` })}
                          >
                            Probe
                          </button>
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() => openCommand({ commandKey: 'models train', args: [m.served_model_tag], title: `Train LoRA for ${m.served_model_tag}` })}
                          >
                            Train
                          </button>
                          <button
                            type="button"
                            className="btn btn-sm btn-danger"
                            onClick={() => openCommand({ commandKey: 'models remove', args: [m.served_model_tag], title: `Remove ${m.served_model_tag}` })}
                          >
                            Remove
                          </button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}

          {modelDetail !== null && (
            <div style={{ marginTop: 14 }}>
              <div className="row" style={{ justifyContent: 'space-between', marginBottom: 6 }}>
                <strong className="hint">Model details</strong>
                <button type="button" className="btn btn-sm btn-ghost" onClick={() => setModelDetail(null)}>
                  Close
                </button>
              </div>
              <pre className="eval-pre">{formatJSONPretty(modelDetail)}</pre>
            </div>
          )}
        </div>
      )}

      {tab === 'suites' && (
        <div className="card">
          <div className="card-head">
            <div>
              <h2>Evaluation Suites</h2>
              <p className="hint" style={{ margin: '2px 0 0' }}>
                Inspect built-in suites, export definitions or web-replay fixtures, and create, update, or delete custom suites.
              </p>
            </div>
            <div className="row">
              <button
                type="button"
                className="btn btn-sm btn-primary"
                onClick={() => openCommand({ commandKey: 'suites create', title: 'Create Custom Suite' })}
              >
                Create suite
              </button>
              <button type="button" className="btn btn-sm btn-ghost" onClick={() => void loadSuites()}>
                Refresh
              </button>
            </div>
          </div>

          {suitesError && <div className="notice notice-error" style={{ marginBottom: 12 }}>{suitesError}</div>}

          {suitesLoaded && suites.length === 0 ? (
            <Empty title="No suites found" />
          ) : (
            <div className="table-wrap">
              <table className="table">
                <thead>
                  <tr>
                    <th>Suite ID</th>
                    <th>Version</th>
                    <th>Kind</th>
                    <th>Scenarios</th>
                    <th className="actions">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {suites.map((s) => {
                    const isBuiltin = s.builtin ?? s.source === 'builtin';
                    return (
                      <tr key={s.id}>
                        <td>
                          <button
                            type="button"
                            className="api-type-ref mono"
                            onClick={async () => {
                              const res = await execCommand<EvalSuiteShowPayload>({
                                command: ['suites', 'show'],
                                args: [s.id],
                                json_output: true,
                              });
                              if (res.ok && res.data) setSuiteDetail(res.data);
                              else toast('error', res.error || 'Failed to inspect suite.');
                            }}
                          >
                            {s.id}
                          </button>
                          {s.description && <div className="hint">{s.description}</div>}
                        </td>
                        <td className="mono">{s.version}</td>
                        <td>
                          <span className={`pill ${isBuiltin ? 'pill-accent' : 'pill-ok'}`}>
                            {isBuiltin ? 'built-in' : 'custom'}
                          </span>
                        </td>
                        <td className="mono">{s.scenario_count}</td>
                        <td className="actions">
                          <div className="row" style={{ justifyContent: 'flex-end', gap: 4 }}>
                            <button type="button" className="btn btn-sm" onClick={() => void inspectSuiteExport(s.id, 'export')}>
                              Export
                            </button>
                            {isBuiltin && (
                              <button type="button" className="btn btn-sm" onClick={() => void inspectSuiteExport(s.id, 'web-replay')}>
                                Web replay
                              </button>
                            )}
                            {!isBuiltin && (
                              <>
                                <button type="button" className="btn btn-sm" onClick={() => void openSuiteUpdateWithExport(s.id)}>
                                  Edit
                                </button>
                                <button
                                  type="button"
                                  className="btn btn-sm btn-danger"
                                  onClick={async () => {
                                    if (!window.confirm(`Delete custom suite ${s.id}?`)) return;
                                    const res = await execCommand({ command: ['suites', 'delete'], args: [s.id], json_output: true });
                                    if (res.ok) {
                                      toast('success', `Deleted suite ${s.id}.`);
                                      await loadSuites();
                                    } else {
                                      toast('error', res.error || 'Delete failed.');
                                    }
                                  }}
                                >
                                  Delete
                                </button>
                              </>
                            )}
                          </div>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}

          {suiteDetail && (
            <div style={{ marginTop: 16 }}>
              <div className="row" style={{ justifyContent: 'space-between', marginBottom: 8 }}>
                <strong className="mono">
                  {suiteDetail.id} ({suiteDetail.version}) · {suiteDetail.scenarios?.length ?? 0} scenarios
                </strong>
                <button type="button" className="btn btn-sm btn-ghost" onClick={() => setSuiteDetail(null)}>
                  Close
                </button>
              </div>
              <div className="table-wrap">
                <table className="table">
                  <thead>
                    <tr>
                      <th>Scenario ID</th>
                      <th>Category</th>
                      <th>Grading</th>
                      <th>Trajectory</th>
                      <th>Eligible Roles</th>
                    </tr>
                  </thead>
                  <tbody>
                    {(suiteDetail.scenarios ?? []).map((sc) => (
                      <tr key={sc.scenario_id}>
                        <td className="mono">{sc.scenario_id}</td>
                        <td className="text-2">{sc.category}</td>
                        <td className="mono">{sc.grading_method}</td>
                        <td className="mono">{sc.trajectory_policy}</td>
                        <td className="mono">{(sc.eligible_roles ?? []).join(', ')}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </div>
          )}

          {suiteExportText !== null && (
            <div style={{ marginTop: 16 }}>
              <div className="row" style={{ justifyContent: 'space-between', marginBottom: 6 }}>
                <strong className="hint">Exported JSON</strong>
                <div className="row">
                  <button
                    type="button"
                    className="btn btn-sm"
                    onClick={() => void navigator.clipboard.writeText(suiteExportText).then(() => toast('info', 'Copied JSON.'))}
                  >
                    Copy
                  </button>
                  <button type="button" className="btn btn-sm btn-ghost" onClick={() => setSuiteExportText(null)}>
                    Close
                  </button>
                </div>
              </div>
              <pre className="eval-pre">{suiteExportText}</pre>
            </div>
          )}
        </div>
      )}

      {tab === 'formations' && (
        <div className="card">
          <div className="card-head">
            <div>
              <h2>Execution-Topology Formations</h2>
              <p className="hint" style={{ margin: '2px 0 0' }}>
                Heterogeneous Primary / Assistant / Lite model sets with VRAM budgets and trust classes.
              </p>
            </div>
            <div className="row">
              <button
                type="button"
                className="btn btn-sm btn-primary"
                onClick={() => openCommand({ commandKey: 'formations create', title: 'Create or Update Formation' })}
              >
                Create formation
              </button>
              <button type="button" className="btn btn-sm btn-ghost" onClick={() => void loadFormations()}>
                Refresh
              </button>
            </div>
          </div>

          {formationsError && <div className="notice notice-error" style={{ marginBottom: 12 }}>{formationsError}</div>}

          {formationsLoaded && formations.length === 0 ? (
            <Empty title="No formations found" />
          ) : (
            <div className="table-wrap">
              <table className="table">
                <thead>
                  <tr>
                    <th>Formation</th>
                    <th>VRAM (Est / Max)</th>
                    <th>Trust Profile</th>
                    <th className="actions">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {formations.map((f) => (
                    <tr key={f.id}>
                      <td>
                        <button
                          type="button"
                          className="api-type-ref mono"
                          onClick={async () => {
                            const res = await execCommand<EvalFormationShowPayload>({
                              command: ['formations', 'show'],
                              args: [f.id],
                              json_output: true,
                            });
                            if (res.ok && res.data) setFormationDetail(res.data);
                            else toast('error', res.error || 'Failed to inspect formation.');
                          }}
                        >
                          {f.id}
                        </button>
                        <div className="hint">{f.description || f.display_name}</div>
                      </td>
                      <td className="mono">
                        {f.estimated_vram_mib} / {f.max_vram_mib} MiB
                      </td>
                      <td>
                        <span className={`pill ${f.delegated_primary ? 'pill-warn' : 'pill-ok'}`}>
                          {f.delegated_primary ? 'delegated primary' : 'sovereign'} ({f.sovereign_model_count} local)
                        </span>
                      </td>
                      <td className="actions">
                        <div className="row" style={{ justifyContent: 'flex-end', gap: 4 }}>
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() =>
                              openCommand({
                                commandKey: 'campaigns create',
                                flags: { formations: [f.id] },
                                title: `Create System Campaign for ${f.id}`,
                              })
                            }
                          >
                            New campaign
                          </button>
                          <button
                            type="button"
                            className="btn btn-sm btn-danger"
                            onClick={async () => {
                              if (!window.confirm(`Remove formation ${f.id}?`)) return;
                              const res = await execCommand({ command: ['formations', 'remove'], args: [f.id], json_output: true });
                              if (res.ok) {
                                toast('success', `Removed formation ${f.id}.`);
                                await loadFormations();
                              } else {
                                toast('error', res.error || 'Remove failed.');
                              }
                            }}
                          >
                            Remove
                          </button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}

          {formationDetail && (
            <div style={{ marginTop: 16 }}>
              <div className="row" style={{ justifyContent: 'space-between', marginBottom: 8 }}>
                <strong className="mono">{formationDetail.id} — Role Bindings</strong>
                <button type="button" className="btn btn-sm btn-ghost" onClick={() => setFormationDetail(null)}>
                  Close
                </button>
              </div>
              <div className="table-wrap">
                <table className="table">
                  <thead>
                    <tr>
                      <th>Role</th>
                      <th>Served Tag</th>
                      <th>Provider / Family</th>
                      <th>Trust</th>
                      <th>VRAM MiB</th>
                    </tr>
                  </thead>
                  <tbody>
                    {(formationDetail.roles ?? []).map((r) => (
                      <tr key={r.role}>
                        <td className="mono">{r.role}</td>
                        <td className="mono">{r.served_model_tag}</td>
                        <td className="text-2">
                          {r.provider} · {r.family}
                        </td>
                        <td>
                          <span className={`pill ${r.trust === 'sovereign' ? 'pill-ok' : 'pill-warn'}`}>{r.trust}</span>
                        </td>
                        <td className="mono">{r.estimated_vram_mib}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
