// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { useMemo, useState } from 'react';
import { Empty } from '../../components/ui';
import { filterCommands } from '../../lib/evalHelpers';
import type { EvalCommandSpec } from '../../lib/evalTypes';
import { useEval } from '../../state/eval';
import { CommandRunner } from './CommandRunner';

export function EvalAllCommandsSection({ onTaskStarted }: { onTaskStarted: (taskId: string) => void }) {
  const { catalog } = useEval();
  const [query, setQuery] = useState('');
  const [group, setGroup] = useState('all');
  const [selected, setSelected] = useState<EvalCommandSpec | null>(null);

  const commands = useMemo(() => filterCommands(catalog, query, group), [catalog, query, group]);

  return (
    <div className="eval-all-layout">
      <div className="card">
        <div className="card-head">
          <div>
            <h2>All `ztd eval` Commands ({commands.length})</h2>
            <p className="hint" style={{ margin: '2px 0 0' }}>
              Every command group, subcommand, and flag exposed by `ztd eval`, served live from the Gateway.
            </p>
          </div>
        </div>

        <div className="api-filters">
          <input
            type="search"
            className="input"
            placeholder="Search commands, descriptions, or flags (e.g. runs compare, --require-witness, smpo)…"
            aria-label="Search all eval commands"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
          <div className="row api-tags">
            <button type="button" className="chip" aria-pressed={group === 'all'} onClick={() => setGroup('all')}>
              All ({catalog?.groups.reduce((acc, g) => acc + g.commands.length, 0) ?? 0})
            </button>
            {(catalog?.groups ?? []).map((g) => (
              <button
                key={g.name}
                type="button"
                className="chip"
                aria-pressed={group === g.name}
                onClick={() => setGroup(g.name)}
              >
                {g.name} ({g.commands.length})
              </button>
            ))}
          </div>
        </div>

        {commands.length === 0 ? (
          <Empty title="No matching commands">Try a different search keyword or clear the group filter.</Empty>
        ) : (
          <div className="eval-cmd-list">
            {commands.map((c) => (
              <button
                key={c.key}
                type="button"
                className={`eval-cmd-row ${selected?.key === c.key ? 'eval-cmd-row-active' : ''}`}
                onClick={() => setSelected(c)}
              >
                <div className="row" style={{ justifyContent: 'space-between', width: '100%' }}>
                  <span className="mono" style={{ fontWeight: 600 }}>
                    {c.key}
                  </span>
                  <div className="row" style={{ gap: 4 }}>
                    {c.long_running && <span className="pill pill-warn">async</span>}
                    {c.destructive && <span className="pill pill-bad">destructive</span>}
                    {(c.flags?.length ?? 0) > 0 && <span className="hint">{c.flags?.length} flags</span>}
                  </div>
                </div>
                <span className="hint">{c.short}</span>
              </button>
            ))}
          </div>
        )}
      </div>

      {selected && (
        <div className="card" style={{ marginTop: 16 }}>
          <CommandRunner
            spec={selected}
            onTaskStarted={onTaskStarted}
            onClose={() => setSelected(null)}
          />
        </div>
      )}
    </div>
  );
}
