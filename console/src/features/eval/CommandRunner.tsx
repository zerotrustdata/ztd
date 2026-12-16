// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { useEffect, useMemo, useState } from 'react';
import { CodeLine, StatusPill } from '../../components/ui';
import {
  buildFlagInputs,
  formatCliPreview,
  formatDurationMS,
  formatJSONPretty,
  parsePositionalArgs,
  type FlagFormState,
} from '../../lib/evalHelpers';
import type {
  CommandPrefill,
  EvalCommandSpec,
  EvalExecResponse,
  EvalInlineFile,
} from '../../lib/evalTypes';
import { useEval } from '../../state/eval';
import { errorText, useToast } from '../../state/toast';

interface CommandRunnerProps {
  spec: EvalCommandSpec;
  prefill?: CommandPrefill;
  onSuccess?: (res: EvalExecResponse) => void;
  onTaskStarted?: (taskId: string) => void;
  onClose?: () => void;
}

function initialFlagState(spec: EvalCommandSpec, prefill?: CommandPrefill): FlagFormState {
  const state: FlagFormState = {};
  for (const f of spec.flags ?? []) {
    if (f.type === 'bool') {
      state[f.name] = f.default === 'true';
    } else if (f.default) {
      state[f.name] = f.default;
    } else {
      state[f.name] = '';
    }
  }
  if (prefill?.flags) {
    for (const [k, v] of Object.entries(prefill.flags)) {
      state[k] = v;
    }
  }
  return state;
}

export function CommandRunner({ spec, prefill, onSuccess, onTaskStarted, onClose }: CommandRunnerProps) {
  const { execCommand, startTask } = useEval();
  const toast = useToast();

  const argSlots = useMemo(() => parsePositionalArgs(spec.use), [spec.use]);
  const [argValues, setArgValues] = useState<string[]>(() => {
    const count = Math.max(argSlots.length, prefill?.args?.length ?? 0);
    return Array.from({ length: count }, (_, i) => prefill?.args?.[i] ?? '');
  });
  const [extraArgsText, setExtraArgsText] = useState('');
  const [flagState, setFlagState] = useState<FlagFormState>(() => initialFlagState(spec, prefill));
  const [flagFilter, setFlagFilter] = useState('');
  const [jsonOutput, setJsonOutput] = useState<boolean>(spec.json_supported);
  const [stdin, setStdin] = useState(prefill?.stdin ?? '');
  const [inlineContents, setInlineContents] = useState<Record<string, { name: string; content: string }>>(() => {
    const init: Record<string, { name: string; content: string }> = {};
    for (const slot of spec.inline_files ?? []) {
      const pre = prefill?.inlineFiles?.[slot.target];
      init[slot.target] = {
        name: pre?.name ?? slot.default_name,
        content: pre?.content ?? '',
      };
    }
    return init;
  });

  const [busy, setBusy] = useState<'sync' | 'task' | null>(null);
  const [result, setResult] = useState<EvalExecResponse | null>(null);
  const [runError, setRunError] = useState<string | null>(null);

  // Reset form when switching to a different command spec.
  useEffect(() => {
    const slots = parsePositionalArgs(spec.use);
    const count = Math.max(slots.length, prefill?.args?.length ?? 0);
    setArgValues(Array.from({ length: count }, (_, i) => prefill?.args?.[i] ?? ''));
    setExtraArgsText('');
    setFlagState(initialFlagState(spec, prefill));
    setFlagFilter('');
    setJsonOutput(spec.json_supported);
    setStdin(prefill?.stdin ?? '');
    const initInline: Record<string, { name: string; content: string }> = {};
    for (const slot of spec.inline_files ?? []) {
      const pre = prefill?.inlineFiles?.[slot.target];
      initInline[slot.target] = {
        name: pre?.name ?? slot.default_name,
        content: pre?.content ?? '',
      };
    }
    setInlineContents(initInline);
    setResult(null);
    setRunError(null);
  }, [spec, prefill]);

  const inlineFiles = useMemo<EvalInlineFile[]>(() => {
    const out: EvalInlineFile[] = [];
    for (const slot of spec.inline_files ?? []) {
      const entry = inlineContents[slot.target];
      if (entry && entry.content.trim().length > 0) {
        out.push({ target: slot.target, name: entry.name || slot.default_name, content: entry.content });
      }
    }
    return out;
  }, [spec.inline_files, inlineContents]);

  const computedArgs = useMemo(() => {
    const out = argValues.map((a) => a.trim()).filter((a) => a.length > 0);
    if (extraArgsText.trim()) {
      for (const tok of extraArgsText.trim().split(/\s+/)) {
        if (tok) out.push(tok);
      }
    }
    return out;
  }, [argValues, extraArgsText]);

  const computedFlags = useMemo(() => buildFlagInputs(spec.flags, flagState), [spec.flags, flagState]);

  const preview = useMemo(
    () => formatCliPreview(spec, computedArgs, computedFlags, jsonOutput, inlineFiles),
    [spec, computedArgs, computedFlags, jsonOutput, inlineFiles],
  );

  const visibleFlags = useMemo(() => {
    const all = spec.flags ?? [];
    const q = flagFilter.trim().toLowerCase();
    if (!q) return all;
    return all.filter(
      (f) => f.name.toLowerCase().includes(q) || (f.description ?? '').toLowerCase().includes(q),
    );
  }, [spec.flags, flagFilter]);

  const buildRequest = () => ({
    command: spec.path,
    args: computedArgs,
    flags: computedFlags,
    json_output: spec.json_supported ? jsonOutput : false,
    stdin: stdin || undefined,
    inline_files: inlineFiles.length > 0 ? inlineFiles : undefined,
  });

  const confirmIfDestructive = () => {
    if (!spec.destructive) return true;
    return window.confirm(`Run destructive command "${preview}"?`);
  };

  const runSync = async () => {
    if (!confirmIfDestructive()) return;
    setBusy('sync');
    setRunError(null);
    try {
      const res = await execCommand(buildRequest());
      setResult(res);
      if (res.ok) {
        toast('success', `ztd eval ${spec.key} completed (${formatDurationMS(res.duration_ms)}).`);
        onSuccess?.(res);
      } else {
        toast('error', res.error || `Exited with code ${res.exit_code}`);
      }
    } catch (err) {
      const msg = errorText(err);
      setRunError(msg);
      toast('error', msg);
    } finally {
      setBusy(null);
    }
  };

  const runBackground = async () => {
    if (!confirmIfDestructive()) return;
    setBusy('task');
    setRunError(null);
    try {
      const sum = await startTask(buildRequest());
      onTaskStarted?.(sum.id);
    } catch (err) {
      const msg = errorText(err);
      setRunError(msg);
      toast('error', msg);
    } finally {
      setBusy(null);
    }
  };

  const inlineArgTargets = new Set(
    (spec.inline_files ?? []).filter((s) => s.target.startsWith('arg:')).map((s) => s.target),
  );
  const hasVariadicSlot = argSlots.some((s) => s.variadic);

  return (
    <div className="eval-runner">
      <div className="card-head">
        <div>
          <div className="row">
            <h2 className="mono">ztd eval {spec.key}</h2>
            {spec.long_running && <span className="pill pill-warn">Long-running</span>}
            {spec.destructive && <span className="pill pill-bad">Destructive</span>}
            {spec.json_supported && <span className="pill pill-accent">JSON</span>}
          </div>
          <p className="text-2" style={{ margin: '4px 0 0' }}>
            {prefill?.title ? `${prefill.title} — ${spec.short}` : spec.short}
          </p>
        </div>
        {onClose && (
          <button type="button" className="btn btn-sm btn-ghost" onClick={onClose}>
            Close
          </button>
        )}
      </div>

      {spec.long && (
        <details className="eval-details" style={{ marginBottom: 12 }}>
          <summary className="hint">Command documentation & usage ({spec.use})</summary>
          <pre className="eval-pre" style={{ marginTop: 8 }}>
            {spec.long}
          </pre>
        </details>
      )}

      <div style={{ marginBottom: 14 }}>
        <div className="hint" style={{ marginBottom: 4 }}>
          CLI Preview
        </div>
        <CodeLine text={preview} />
      </div>

      {argSlots.length > 0 && (
        <div className="eval-section-box">
          <h3 className="eval-subhead">Positional Arguments</h3>
          <div className="eval-form-grid">
            {argSlots.map((slot, idx) => {
              const targetKey = `arg:${idx}`;
              const hasInline = inlineArgTargets.has(targetKey) && (inlineContents[targetKey]?.content.trim().length ?? 0) > 0;
              return (
                <div className="field" key={`${slot.name}-${idx}`}>
                  <label htmlFor={`arg-${spec.key}-${idx}`}>
                    {slot.name}
                    {slot.required && !hasInline ? <span className="api-req">required</span> : <span className="hint"> optional</span>}
                    {slot.variadic && <span className="hint"> (repeatable)</span>}
                  </label>
                  <input
                    id={`arg-${spec.key}-${idx}`}
                    type="text"
                    className="input mono"
                    placeholder={hasInline ? 'Supplied by inline file below' : slot.name}
                    disabled={hasInline}
                    value={argValues[idx] ?? ''}
                    onChange={(e) => {
                      const next = [...argValues];
                      next[idx] = e.target.value;
                      setArgValues(next);
                    }}
                  />
                </div>
              );
            })}
            {hasVariadicSlot && (
              <div className="field">
                <label htmlFor={`extra-args-${spec.key}`}>Additional positional arguments (space-separated)</label>
                <input
                  id={`extra-args-${spec.key}`}
                  type="text"
                  className="input mono"
                  placeholder="arg2 arg3 ..."
                  value={extraArgsText}
                  onChange={(e) => setExtraArgsText(e.target.value)}
                />
              </div>
            )}
          </div>
        </div>
      )}

      {(spec.inline_files?.length ?? 0) > 0 && (
        <div className="eval-section-box">
          <h3 className="eval-subhead">Inline File Content (staged in .ztd/tmp/ and cleaned up automatically)</h3>
          {spec.inline_files?.map((slot) => {
            const entry = inlineContents[slot.target] ?? { name: slot.default_name, content: '' };
            return (
              <div className="field" key={slot.target}>
                <div className="row" style={{ justifyContent: 'space-between' }}>
                  <label htmlFor={`inline-${spec.key}-${slot.target}`}>
                    {slot.label} <span className="mono hint">({slot.target})</span>
                  </label>
                  <input
                    type="file"
                    aria-label={`Load file for ${slot.label}`}
                    onChange={(e) => {
                      const file = e.target.files?.[0];
                      if (!file) return;
                      void file.text().then((text) => {
                        setInlineContents((prev) => ({
                          ...prev,
                          [slot.target]: { name: file.name, content: text },
                        }));
                      });
                    }}
                  />
                </div>
                <textarea
                  id={`inline-${spec.key}-${slot.target}`}
                  className="textarea mono"
                  rows={6}
                  placeholder={`Paste ${slot.format ?? 'file'} content here or load a local file above...`}
                  value={entry.content}
                  onChange={(e) =>
                    setInlineContents((prev) => ({
                      ...prev,
                      [slot.target]: { name: entry.name || slot.default_name, content: e.target.value },
                    }))
                  }
                />
              </div>
            );
          })}
        </div>
      )}

      {spec.accepts_stdin && (
        <div className="eval-section-box">
          <div className="field" style={{ marginBottom: 0 }}>
            <label htmlFor={`stdin-${spec.key}`}>Standard input (optional — e.g. transfer key or system prompt when using `-`)</label>
            <textarea
              id={`stdin-${spec.key}`}
              className="textarea mono"
              rows={2}
              placeholder="Optional stdin content..."
              value={stdin}
              onChange={(e) => setStdin(e.target.value)}
            />
          </div>
        </div>
      )}

      {(spec.flags?.length ?? 0) > 0 && (
        <div className="eval-section-box">
          <div className="row" style={{ justifyContent: 'space-between', marginBottom: 10 }}>
            <h3 className="eval-subhead" style={{ margin: 0 }}>
              Flags ({spec.flags?.length})
            </h3>
            {(spec.flags?.length ?? 0) > 8 && (
              <input
                type="search"
                className="input"
                style={{ maxWidth: 260, padding: '5px 10px' }}
                placeholder="Filter flags..."
                aria-label="Filter flags"
                value={flagFilter}
                onChange={(e) => setFlagFilter(e.target.value)}
              />
            )}
          </div>
          <div className="eval-flags-grid">
            {visibleFlags.map((flag) => {
              const id = `flag-${spec.key}-${flag.name}`;
              if (flag.type === 'bool') {
                return (
                  <label className="eval-flag-bool" key={flag.name} htmlFor={id}>
                    <input
                      id={id}
                      type="checkbox"
                      checked={Boolean(flagState[flag.name])}
                      onChange={(e) => setFlagState((prev) => ({ ...prev, [flag.name]: e.target.checked }))}
                    />
                    <div>
                      <span className="mono">--{flag.name}</span>
                      {flag.default && <span className="hint"> (default {flag.default})</span>}
                      {flag.description && <div className="hint">{flag.description}</div>}
                    </div>
                  </label>
                );
              }
              const rawVal = flagState[flag.name];
              const textVal = Array.isArray(rawVal) ? rawVal.join(', ') : String(rawVal ?? '');
              return (
                <div className="field" key={flag.name} style={{ marginBottom: 4 }}>
                  <label htmlFor={id}>
                    <span className="mono">--{flag.name}</span>{' '}
                    <span className="hint">
                      ({flag.type}
                      {flag.repeatable ? ', comma/newline separated' : ''}
                      {flag.default ? `, default ${flag.default}` : ''})
                    </span>
                  </label>
                  <input
                    id={id}
                    type="text"
                    className="input mono"
                    placeholder={flag.default || flag.type}
                    value={textVal}
                    onChange={(e) => setFlagState((prev) => ({ ...prev, [flag.name]: e.target.value }))}
                  />
                  {flag.description && <span className="hint">{flag.description}</span>}
                </div>
              );
            })}
          </div>
        </div>
      )}

      <div className="row" style={{ justifyContent: 'space-between', marginTop: 14 }}>
        <div className="row">
          {spec.json_supported && (
            <label className="toggle">
              <input type="checkbox" checked={jsonOutput} onChange={(e) => setJsonOutput(e.target.checked)} />
              Structured JSON output (`--json`)
            </label>
          )}
        </div>
        <div className="row">
          <button
            type="button"
            className={`btn ${spec.long_running ? '' : 'btn-primary'}`}
            disabled={busy !== null}
            onClick={() => void runSync()}
          >
            {busy === 'sync' ? 'Running…' : 'Run now'}
          </button>
          <button
            type="button"
            className={`btn ${spec.long_running ? 'btn-primary' : ''}`}
            disabled={busy !== null}
            onClick={() => void runBackground()}
          >
            {busy === 'task' ? 'Launching…' : 'Run in background'}
          </button>
        </div>
      </div>

      {runError && (
        <div className="notice notice-error" style={{ marginTop: 14 }}>
          {runError}
        </div>
      )}

      {result && (
        <div className="eval-output-box" style={{ marginTop: 16 }}>
          <div className="row" style={{ justifyContent: 'space-between', marginBottom: 8 }}>
            <div className="row">
              <StatusPill status={result.ok ? 'completed' : 'failed'} label={result.ok ? 'OK' : `Exit ${result.exit_code}`} />
              <span className="hint">{formatDurationMS(result.duration_ms)}</span>
              {(result.stdout_truncated || result.stderr_truncated) && (
                <span className="pill pill-warn">Output truncated at 2 MiB</span>
              )}
            </div>
            <button
              type="button"
              className="btn btn-sm btn-ghost"
              onClick={() => {
                const payload = result.data !== undefined ? formatJSONPretty(result.data) : result.stdout || result.stderr || '';
                void navigator.clipboard.writeText(payload).then(() => toast('info', 'Output copied.'));
              }}
            >
              Copy output
            </button>
          </div>
          {result.error && !result.ok && (
            <div className="notice notice-error" style={{ marginBottom: 8 }}>
              {result.error}
            </div>
          )}
          {result.data !== undefined ? (
            <pre className="eval-pre">{formatJSONPretty(result.data)}</pre>
          ) : result.stdout ? (
            <pre className="eval-pre">{result.stdout}</pre>
          ) : null}
          {result.stderr && (
            <details open={!result.ok} style={{ marginTop: 8 }}>
              <summary className="hint">Stderr</summary>
              <pre className="eval-pre eval-pre-err">{result.stderr}</pre>
            </details>
          )}
        </div>
      )}
    </div>
  );
}
