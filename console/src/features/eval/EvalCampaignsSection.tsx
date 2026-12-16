// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { useCallback, useEffect, useState } from 'react';
import { Empty, StatusPill } from '../../components/ui';
import { formatJSONPretty } from '../../lib/evalHelpers';
import type {
  EvalCampaignListPayload,
  EvalCampaignRow,
  EvalCampaignShowPayload,
} from '../../lib/evalTypes';
import { useEval } from '../../state/eval';
import { errorText, useToast } from '../../state/toast';

export function EvalCampaignsSection() {
  const { execCommand, openCommand } = useEval();
  const toast = useToast();

  const [campaigns, setCampaigns] = useState<EvalCampaignRow[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [includeArchived, setIncludeArchived] = useState(false);
  const [statusFilter, setStatusFilter] = useState('');
  const [selectedCampaign, setSelectedCampaign] = useState<EvalCampaignShowPayload | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [busyId, setBusyId] = useState<string | null>(null);

  const loadCampaigns = useCallback(async () => {
    setLoading(true);
    try {
      const flags = [];
      if (includeArchived) flags.push({ name: 'archived', bool: true });
      if (statusFilter.trim()) flags.push({ name: 'status', value: statusFilter.trim() });
      const res = await execCommand<EvalCampaignListPayload>({
        command: ['campaigns', 'list'],
        flags,
        json_output: true,
      });
      if (!res.ok) {
        setError(res.error || 'Failed to load campaigns.');
      } else {
        setCampaigns(res.data?.campaigns ?? []);
        setError(null);
      }
    } catch (err) {
      setError(errorText(err));
    } finally {
      setLoaded(true);
      setLoading(false);
    }
  }, [execCommand, includeArchived, statusFilter]);

  useEffect(() => {
    void loadCampaigns();
  }, [loadCampaigns]);

  const inspectCampaign = async (campaignId: string) => {
    setDetailLoading(true);
    try {
      const res = await execCommand<EvalCampaignShowPayload>({
        command: ['campaigns', 'show'],
        args: [campaignId],
        json_output: true,
      });
      if (!res.ok) throw new Error(res.error || 'Failed to load campaign details.');
      setSelectedCampaign(res.data ?? null);
    } catch (err) {
      toast('error', errorText(err));
    } finally {
      setDetailLoading(false);
    }
  };

  const quickAct = async (campaignId: string, subcmd: string, label: string, confirmMsg?: string) => {
    if (confirmMsg && !window.confirm(confirmMsg)) return;
    setBusyId(campaignId);
    try {
      const res = await execCommand({ command: ['campaigns', subcmd], args: [campaignId], json_output: true });
      if (!res.ok) throw new Error(res.error || `Failed: ${label}`);
      toast('success', label);
      if (selectedCampaign?.campaign_id === campaignId && subcmd === 'delete') {
        setSelectedCampaign(null);
      }
      await loadCampaigns();
    } catch (err) {
      toast('error', errorText(err));
    } finally {
      setBusyId(null);
    }
  };

  return (
    <div>
      <div className="card">
        <div className="card-head">
          <div>
            <h2>Evaluation Campaigns</h2>
            <p className="hint" style={{ margin: '2px 0 0' }}>
              Freeze model-role or formation campaigns, inspect specs, start runs, tag releases, archive, or delete.
            </p>
          </div>
          <div className="row">
            <button
              type="button"
              className="btn btn-sm btn-primary"
              onClick={() => openCommand({ commandKey: 'campaigns create', title: 'Create Evaluation Campaign' })}
            >
              Create campaign
            </button>
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => openCommand({ commandKey: 'campaigns tag', title: 'Tag Campaign Platform Release' })}
            >
              Tag release
            </button>
            <button type="button" className="btn btn-sm btn-ghost" disabled={loading} onClick={() => void loadCampaigns()}>
              {loading ? 'Refreshing…' : 'Refresh'}
            </button>
          </div>
        </div>

        <div className="row" style={{ marginBottom: 14 }}>
          <input
            type="search"
            className="input"
            style={{ maxWidth: 200, padding: '6px 10px' }}
            placeholder="Status filter (e.g. verified, no-runs)…"
            aria-label="Filter campaigns by status"
            value={statusFilter}
            onChange={(e) => setStatusFilter(e.target.value)}
          />
          <label className="toggle">
            <input
              type="checkbox"
              checked={includeArchived}
              onChange={(e) => setIncludeArchived(e.target.checked)}
            />
            Include archived
          </label>
        </div>

        {error && <div className="notice notice-error" style={{ marginBottom: 12 }}>{error}</div>}

        {loaded && campaigns.length === 0 ? (
          <Empty title="No campaigns found">
            Create a frozen model-role or formation campaign to start running evaluations.
          </Empty>
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>Campaign</th>
                  <th>Lane</th>
                  <th>Matrix</th>
                  <th>Release</th>
                  <th>Status</th>
                  <th className="actions">Actions</th>
                </tr>
              </thead>
              <tbody>
                {campaigns.map((c) => {
                  const isBusy = busyId === c.campaign_id;
                  return (
                    <tr
                      key={c.campaign_id}
                      className={selectedCampaign?.campaign_id === c.campaign_id ? 'bound-row' : undefined}
                    >
                      <td>
                        <button
                          type="button"
                          className="api-type-ref mono"
                          onClick={() => void inspectCampaign(c.campaign_id)}
                        >
                          {c.campaign_id}
                        </button>
                        <div className="hint">
                          {c.run_ids?.length ?? 0} run{(c.run_ids?.length ?? 0) === 1 ? '' : 's'}
                          {c.archived ? ' · archived' : ''}
                          {c.hold_context ? ' · held-context' : ''}
                        </div>
                      </td>
                      <td className="text-2">{c.lane}</td>
                      <td className="mono">
                        {c.stack_count ? `${c.stack_count} stacks` : `${c.model_count} model${c.model_count === 1 ? '' : 's'}`}{' '}
                        × {c.scenario_count} scen × {c.repetition_count} rep
                      </td>
                      <td className="text-2">
                        {c.release || '—'} <span className="hint">({c.release_basis})</span>
                      </td>
                      <td>
                        <StatusPill status={c.status} />
                      </td>
                      <td className="actions">
                        <div className="row" style={{ justifyContent: 'flex-end', gap: 4 }}>
                          <button type="button" className="btn btn-sm" onClick={() => void inspectCampaign(c.campaign_id)}>
                            Inspect
                          </button>
                          {!c.archived && (
                            <button
                              type="button"
                              className="btn btn-sm btn-primary"
                              onClick={() =>
                                openCommand({
                                  commandKey: 'runs start',
                                  args: [c.campaign_id],
                                  title: `Start Run for ${c.campaign_id}`,
                                })
                              }
                            >
                              Start run
                            </button>
                          )}
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() =>
                              openCommand({
                                commandKey: 'campaigns tag',
                                args: [c.campaign_id],
                                title: `Tag Release for ${c.campaign_id}`,
                              })
                            }
                          >
                            Tag
                          </button>
                          {c.archived ? (
                            <button
                              type="button"
                              className="btn btn-sm"
                              disabled={isBusy}
                              onClick={() => void quickAct(c.campaign_id, 'unarchive', `Unarchived ${c.campaign_id}.`)}
                            >
                              Unarchive
                            </button>
                          ) : (
                            <button
                              type="button"
                              className="btn btn-sm"
                              disabled={isBusy}
                              onClick={() => void quickAct(c.campaign_id, 'archive', `Archived ${c.campaign_id}.`)}
                            >
                              Archive
                            </button>
                          )}
                          <button
                            type="button"
                            className="btn btn-sm btn-danger"
                            disabled={isBusy}
                            onClick={() =>
                              void quickAct(
                                c.campaign_id,
                                'delete',
                                `Deleted ${c.campaign_id}.`,
                                `Permanently delete campaign ${c.campaign_id} and all of its runs?`,
                              )
                            }
                          >
                            Delete
                          </button>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {(detailLoading || selectedCampaign) && (
        <div className="card" style={{ marginTop: 16 }}>
          <div className="card-head">
            <h2 className="mono">{selectedCampaign?.campaign_id ?? 'Loading campaign…'}</h2>
            <button type="button" className="btn btn-sm btn-ghost" onClick={() => setSelectedCampaign(null)}>
              Close
            </button>
          </div>
          {detailLoading ? (
            <div className="row">
              <div className="spinner" />
              <span className="muted">Loading campaign spec…</span>
            </div>
          ) : (
            selectedCampaign && (
              <div>
                <dl className="kv" style={{ marginBottom: 14 }}>
                  <dt>Suite</dt>
                  <dd className="mono">{selectedCampaign.suite || '—'}</dd>
                  <dt>Condition</dt>
                  <dd>{selectedCampaign.condition || '—'}</dd>
                  <dt>Models</dt>
                  <dd className="mono">{(selectedCampaign.models ?? []).join(', ') || '—'}</dd>
                  <dt>Judge</dt>
                  <dd className="mono">{selectedCampaign.judge || '—'}</dd>
                  <dt>Cells / Run</dt>
                  <dd className="mono">
                    {selectedCampaign.cells_per_run} (L2 enforced: {selectedCampaign.cells_per_run_l2_enforced})
                  </dd>
                  <dt>Investigation</dt>
                  <dd className="mono">
                    {selectedCampaign.investigation_mode || 'fresh'}
                    {selectedCampaign.investigation_id ? `:${selectedCampaign.investigation_id}` : ''}
                    {selectedCampaign.data_operator_id ? ` on ${selectedCampaign.data_operator_id}` : ''}
                  </dd>
                </dl>
                <details>
                  <summary className="hint">Raw campaign JSON</summary>
                  <pre className="eval-pre" style={{ marginTop: 8 }}>
                    {formatJSONPretty(selectedCampaign)}
                  </pre>
                </details>
              </div>
            )
          )}
        </div>
      )}
    </div>
  );
}
