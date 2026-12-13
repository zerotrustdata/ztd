// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { useState } from 'react';
import { CodeLine } from '../../components/ui';
import { api } from '../../lib/api';
import { Paths } from '../../lib/paths';
import type { DeviceLinkKeyCreateResponse } from '../../lib/types';
import { errorText, useToast } from '../../state/toast';

// Binaries download from this console's own HTTPS origin; the Operator
// defaults to the Gateway's standard HTTPS port, so only a non-default one
// needs -p.
const DEFAULT_HTTPS_PORT = '8443';

interface Binary {
  label: string;
  filename: string;
  os: 'linux' | 'darwin' | 'windows';
  fips?: boolean;
}

export const OPERATOR_BINARIES: Binary[] = [
  { label: 'Linux x86_64', filename: 'ztd-linux-amd64', os: 'linux', fips: true },
  { label: 'Linux ARM64', filename: 'ztd-linux-arm64', os: 'linux' },
  { label: 'Linux i386', filename: 'ztd-linux-386', os: 'linux' },
  { label: 'macOS Apple Silicon', filename: 'ztd-darwin-arm64', os: 'darwin' },
  { label: 'macOS Intel', filename: 'ztd-darwin-amd64', os: 'darwin' },
  { label: 'Windows x86_64', filename: 'ztd-windows-amd64.exe', os: 'windows' },
  { label: 'Windows ARM64', filename: 'ztd-windows-arm64.exe', os: 'windows' },
];

export function deployCommands(loc: Pick<Location, 'hostname' | 'port' | 'origin'>, linkKey?: string) {
  const host = loc.hostname || '127.0.0.1';
  const portFlag = loc.port && loc.port !== DEFAULT_HTTPS_PORT ? ` -p ${loc.port}` : '';
  const linkKeyFlag = linkKey ? ` --link-key ${linkKey}` : '';
  const downloadURL = (b: Binary) => `${loc.origin}${Paths.operatorBinary(b.filename)}`;
  const binary = (b: Binary) => {
    const url = downloadURL(b);
    if (b.os === 'windows') {
      return `Invoke-WebRequest -Uri "${url}" -OutFile "ztd.exe"; .\\ztd.exe operator start -e ${host}${portFlag}${linkKeyFlag}`;
    }
    return `curl -fsSL ${url} -o ztd && chmod +x ztd && ./ztd operator start -e ${host}${portFlag}${linkKeyFlag}`;
  };
  return { downloadURL, binary };
}

export function DeployPanel() {
  const toast = useToast();
  const [selected, setSelected] = useState(OPERATOR_BINARIES[0]!.filename);
  const [linkKey, setLinkKey] = useState<DeviceLinkKeyCreateResponse | null>(null);
  const [busy, setBusy] = useState(false);
  const bin = OPERATOR_BINARIES.find((b) => b.filename === selected) ?? OPERATOR_BINARIES[0]!;
  const cmds = deployCommands(window.location, linkKey?.key);

  const generate = async () => {
    setBusy(true);
    try {
      const minted = await api.post<DeviceLinkKeyCreateResponse>(Paths.deviceLinkKeys, {});
      if (!minted.key) throw new Error('The Gateway returned no Device Link Key.');
      setLinkKey(minted);
    } catch (err) {
      toast('error', errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="card">
      <div className="card-head">
        <h2>Deploy an Operator</h2>
      </div>
      <p className="text-2" style={{ marginTop: 0 }}>
        Run the command on the target host. The Operator connects outbound to this Gateway over mTLS as a Policy Execution
        Point and appears in the inventory once it enrolls. A Device Link Key pins this Gateway&apos;s root CA for the first
        TLS 1.3 handshake, so the host needs no prior trust bundle.
      </p>
      <div className="field">
        <label>Device Link Key</label>
        <div className="row" style={{ marginBottom: 8 }}>
          <button type="button" className="btn btn-primary" disabled={busy} onClick={() => void generate()}>
            {linkKey ? 'Generate new Device Link Key' : 'Generate Device Link Key'}
          </button>
        </div>
        {linkKey?.key && (
          <>
            <CodeLine text={linkKey.key} />
            <p className="muted" style={{ marginBottom: 0 }}>
              Single use. Expires {new Date(linkKey.expires_at).toLocaleTimeString()} ({linkKey.ttl_seconds}s TTL).
            </p>
          </>
        )}
      </div>
      <div className="field" style={{ marginBottom: 0 }}>
        <label htmlFor="binary">Platform</label>
        <div className="row" style={{ marginBottom: 8 }}>
          <select id="binary" className="input" style={{ width: 'auto' }} value={selected} onChange={(e) => setSelected(e.target.value)}>
            {OPERATOR_BINARIES.map((b) => (
              <option key={b.filename} value={b.filename}>
                {b.label}
                {b.fips ? ' (FIPS 140-3)' : ''}
              </option>
            ))}
          </select>
          <a className="btn" href={cmds.downloadURL(bin)} download={bin.filename}>
            Download {bin.filename}
          </a>
        </div>
        <CodeLine text={cmds.binary(bin)} />
      </div>
    </div>
  );
}
