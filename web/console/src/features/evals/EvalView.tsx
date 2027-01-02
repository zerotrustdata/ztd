// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react';
import { findCommand } from '../../lib/eval/evalHelpers';
import { useEval } from '../../state/eval';
import { CommandRunner } from './CommandRunner';
import { EvalAllCommandsSection } from './EvalAllCommandsSection';
import { EvalCampaignsSection } from './EvalCampaignsSection';
import { EvalCatalogSection } from './EvalCatalogSection';
import { EvalOpsSection } from './EvalOpsSection';
import { EvalRunsSection } from './EvalRunsSection';
import { EvalTasksSection } from './EvalTasksSection';
import { EvalWorkflowsSection } from './EvalWorkflowsSection';

export type EvalSection = 'runs' | 'campaigns' | 'catalog' | 'workflows' | 'ops' | 'tasks' | 'commands';

const SECTIONS: { id: EvalSection; label: string }[] = [
  { id: 'runs', label: 'Runs' },
  { id: 'campaigns', label: 'Campaigns' },
  { id: 'catalog', label: 'Models & Suites' },
  { id: 'workflows', label: 'Rollouts, Missions & Jobs' },
  { id: 'ops', label: 'Query, Gates & Evidence' },
  { id: 'tasks', label: 'Tasks' },
  { id: 'commands', label: 'All Commands' },
];

export interface EvalViewProps {
  /** The tab to open first (default Runs). */
  initialSection?: EvalSection;
  /** Shown inside another page: no page heading of its own. */
  embedded?: boolean;
}

export function EvalView({ initialSection = 'runs', embedded = false }: EvalViewProps = {}) {
  const {
    catalog,
    catalogLoaded,
    catalogError,
    tasks,
    runningCount,
    commandDrawer,
    closeCommand,
    selectTask,
    reloadCatalog,
  } = useEval();
  const [section, setSection] = useState<EvalSection>(initialSection);

  const drawerSpec = commandDrawer ? findCommand(catalog, commandDrawer.commandKey) : undefined;
  const totalCommands = catalog?.groups.reduce((acc, g) => acc + g.commands.length, 0) ?? 0;

  const handleTaskStarted = (taskId: string) => {
    closeCommand();
    selectTask(taskId);
    setSection('tasks');
  };

  return (
    <div className={embedded ? 'eval-page' : 'page eval-page'}>
      {embedded ? (
        <p className="muted" style={{ marginTop: 0 }}>
          Every <code className="mono">ztd eval</code> command the Gateway allows
          {totalCommands > 0 ? ` (${catalog?.groups.length} groups, ${totalCommands} commands)` : ''}, with red-team
          missions, rollouts, training, traces and evidence.
        </p>
      ) : (
      <div className="page-head">
        <div>
          <h1>Evaluations</h1>
          <p>
            Full `ztd eval` management from the Gateway console
            {totalCommands > 0 ? ` · ${catalog?.groups.length} groups · ${totalCommands} commands` : ''}.
          </p>
        </div>
        <div className="row">
          {runningCount > 0 && (
            <button type="button" className="btn btn-sm" onClick={() => setSection('tasks')}>
              <span className="spinner" /> {runningCount} running task{runningCount === 1 ? '' : 's'}
            </button>
          )}
        </div>
      </div>
      )}

      {catalogError && (
        <div className="notice notice-error" style={{ marginBottom: 16 }}>
          <div className="row" style={{ justifyContent: 'space-between' }}>
            <span>Unable to load eval management catalog: {catalogError}</span>
            <button type="button" className="btn btn-sm" onClick={() => void reloadCatalog()}>
              Retry
            </button>
          </div>
        </div>
      )}

      <div className="eval-tabs" role="tablist" aria-label="Evaluation management sections">
        {SECTIONS.map((s) => (
          <button
            key={s.id}
            type="button"
            role="tab"
            aria-selected={section === s.id}
            className={`eval-tab ${section === s.id ? 'eval-tab-active' : ''}`}
            onClick={() => setSection(s.id)}
          >
            {s.label}
            {s.id === 'tasks' && tasks.length > 0 && (
              <span className={`nav-count ${runningCount > 0 ? '' : 'eval-count-idle'}`}>{tasks.length}</span>
            )}
          </button>
        ))}
      </div>

      {commandDrawer && (
        <div className="card eval-drawer" style={{ marginBottom: 16 }}>
          {drawerSpec ? (
            <CommandRunner
              spec={drawerSpec}
              prefill={commandDrawer}
              onTaskStarted={handleTaskStarted}
              onClose={closeCommand}
            />
          ) : (
            <div className="row" style={{ justifyContent: 'space-between' }}>
              <span className="muted">
                Command <code className="mono">{commandDrawer.commandKey}</code> is not available in the Gateway eval catalog.
              </span>
              <button type="button" className="btn btn-sm btn-ghost" onClick={closeCommand}>
                Close
              </button>
            </div>
          )}
        </div>
      )}

      {!catalogLoaded ? (
        <div className="card">
          <div className="row">
            <div className="spinner" />
            <span className="muted">Loading evaluation catalog…</span>
          </div>
        </div>
      ) : (
        <>
          {section === 'runs' && <EvalRunsSection />}
          {section === 'campaigns' && <EvalCampaignsSection />}
          {section === 'catalog' && <EvalCatalogSection />}
          {section === 'workflows' && <EvalWorkflowsSection />}
          {section === 'ops' && <EvalOpsSection />}
          {section === 'tasks' && <EvalTasksSection />}
          {section === 'commands' && <EvalAllCommandsSection onTaskStarted={handleTaskStarted} />}
        </>
      )}
    </div>
  );
}
