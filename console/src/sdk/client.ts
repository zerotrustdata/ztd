// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

// Model-friendly browser SDK built directly on console/src/lib/.
// Served by the Gateway at /.well-known/ztd/client.js so any user- or
// model-built UI (hosted same-origin under /apps/<name>/ or connected via
// `ztd gw connect`) gets audited WebAuthn passkeys, L3 Notary approvals,
// Operator liveness, live SSE, and audit chain verification with zero
// hand-rolled cryptography or transport plumbing.

import { api, ApiError, onUnauthorized } from '../lib/api';
import {
  applyOperatorHeartbeat,
  nextStaleAt,
  operatorStatusAt,
  parseOperatorHeartbeat,
  type OperatorHeartbeat,
} from '../lib/liveness';
import { Paths } from '../lib/paths';
import { GatewayStream, type ConnectionState, type StreamEvent } from '../lib/sse';
import type { Operator, OperatorStatus, SuspendedTransaction, User } from '../lib/types';
import {
  approveTransaction,
  authenticatePasskey,
  registerBootstrapPasskey,
  registerEnrollmentPasskey,
  webAuthnAvailable,
  type ApprovalOutcome,
} from '../lib/webauthn';

export {
  ApiError,
  GatewayStream,
  applyOperatorHeartbeat,
  nextStaleAt,
  operatorStatusAt,
  parseOperatorHeartbeat,
  webAuthnAvailable,
};
export type {
  ApprovalOutcome,
  ConnectionState,
  Operator,
  OperatorHeartbeat,
  OperatorStatus,
  StreamEvent,
  SuspendedTransaction,
  User,
};

export interface BootstrapStatus {
  bootstrapped: boolean;
  version?: string;
}

export interface WebSession {
  success?: boolean;
  web_session_id?: string;
  user_id?: string;
  [key: string]: unknown;
}

export interface ZtdClientOptions {
  /** Gateway origin for cross-origin apps (empty string = same origin, the default for /apps/). */
  baseUrl?: string;
}

export interface AuditEventsQuery {
  limit?: number;
  offset?: number;
  operatorSessionId?: string;
  actingAppId?: string;
}

export interface AuditVerifyResult {
  success?: boolean;
  ok?: boolean;
  verified_from_seq?: number;
  head_seq?: number;
  head_hash?: string;
  error?: string;
  [key: string]: unknown;
}

export interface ZtdClient {
  readonly baseUrl: string;
  readonly webAuthnSupported: boolean;
  onUnauthorized(listener: () => void): () => void;

  health(): Promise<Record<string, unknown>>;
  bootstrapStatus(): Promise<BootstrapStatus>;
  me(): Promise<User | null>;
  session(): Promise<WebSession | null>;

  registerBootstrap(displayName: string): Promise<User | null>;
  signIn(userId: string): Promise<User | null>;
  enroll(token: string): Promise<User | null>;
  logout(): Promise<void>;

  operators(): Promise<Operator[]>;
  bindOperators(operatorIds: string[]): Promise<void>;
  unbindOperators(operatorIds: string[]): Promise<void>;

  approvals(): Promise<SuspendedTransaction[]>;
  approve(txHash: string, onSigned?: () => void): Promise<ApprovalOutcome>;
  deny(approvalId: string): Promise<void>;

  auditSummary(): Promise<Record<string, unknown>>;
  auditEvents(query?: AuditEventsQuery): Promise<Record<string, unknown>>;
  auditConsensusVotes(txId: string): Promise<Record<string, unknown>>;
  auditVerify(fromSeq?: number): Promise<AuditVerifyResult>;

  stream(onEvent: (ev: StreamEvent) => void, onState?: (state: ConnectionState) => void): GatewayStream;
}

function normalizeBaseUrl(raw?: string): string {
  const trimmed = (raw ?? '').trim().replace(/\/+$/, '');
  if (!trimmed) return '';
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    throw new Error(`Invalid ztd Gateway baseUrl: ${trimmed}`);
  }
  if (parsed.protocol !== 'https:' && parsed.protocol !== 'http:') {
    throw new Error(`Gateway baseUrl must use https or http: ${trimmed}`);
  }
  if (parsed.username || parsed.password) {
    throw new Error('Gateway baseUrl must not include credentials');
  }
  return parsed.origin;
}

export function createZtdClient(opts: ZtdClientOptions = {}): ZtdClient {
  const baseUrl = normalizeBaseUrl(opts.baseUrl);
  const reqOpts = { baseUrl };
  const publicOpts = { baseUrl, sessionBound: false };

  async function me(): Promise<User | null> {
    try {
      const res = await api.get<User | { user: User }>(Paths.usersMe, publicOpts);
      if (res && typeof res === 'object' && 'user' in res && res.user) return res.user;
      return (res as User) ?? null;
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) return null;
      throw err;
    }
  }

  async function session(): Promise<WebSession | null> {
    try {
      const res = await api.get<WebSession | { session: WebSession }>(Paths.sessionsMe, publicOpts);
      if (res && typeof res === 'object' && 'session' in res && res.session) return res.session as WebSession;
      return (res as WebSession) ?? null;
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) return null;
      throw err;
    }
  }

  return {
    baseUrl,
    webAuthnSupported: webAuthnAvailable(),
    onUnauthorized,

    health: () => api.get<Record<string, unknown>>(Paths.health, publicOpts),
    bootstrapStatus: () => api.get<BootstrapStatus>(Paths.bootstrapStatus, publicOpts),
    me,
    session,

    async registerBootstrap(displayName: string): Promise<User | null> {
      await registerBootstrapPasskey(displayName, baseUrl);
      return me();
    },

    async signIn(userId: string): Promise<User | null> {
      await authenticatePasskey(userId, baseUrl);
      return me();
    },

    async enroll(token: string): Promise<User | null> {
      await registerEnrollmentPasskey(token, baseUrl);
      return me();
    },

    async logout(): Promise<void> {
      await api.post(Paths.logout, {}, publicOpts);
    },

    async operators(): Promise<Operator[]> {
      const res = await api.get<{ operators?: Operator[] } | Operator[]>(Paths.operators, reqOpts);
      if (Array.isArray(res)) return res;
      return Array.isArray(res?.operators) ? res.operators : [];
    },

    async bindOperators(operatorIds: string[]): Promise<void> {
      await api.post(Paths.operatorsBind, { operator_ids: operatorIds }, reqOpts);
    },

    async unbindOperators(operatorIds: string[]): Promise<void> {
      await api.post(Paths.operatorsUnbind, { operator_ids: operatorIds }, reqOpts);
    },

    async approvals(): Promise<SuspendedTransaction[]> {
      const res = await api.get<
        { transactions?: SuspendedTransaction[]; pending?: SuspendedTransaction[]; approvals?: SuspendedTransaction[] } | SuspendedTransaction[]
      >(Paths.approvals, reqOpts);
      if (Array.isArray(res)) return res;
      if (Array.isArray(res?.transactions)) return res.transactions;
      if (Array.isArray(res?.pending)) return res.pending;
      return Array.isArray(res?.approvals) ? res.approvals : [];
    },

    approve: (txHash: string, onSigned?: () => void) => approveTransaction(txHash, onSigned, baseUrl),

    async deny(approvalId: string): Promise<void> {
      await api.post(Paths.approvalsRespond, { approval_id: approvalId, approved: false }, reqOpts);
    },

    auditSummary: () => api.get<Record<string, unknown>>(Paths.auditSummary, reqOpts),

    auditEvents(query: AuditEventsQuery = {}): Promise<Record<string, unknown>> {
      const params = new URLSearchParams();
      if (query.limit !== undefined) params.set('limit', String(query.limit));
      if (query.offset !== undefined) params.set('offset', String(query.offset));
      if (query.operatorSessionId) params.set('operator_session_id', query.operatorSessionId);
      if (query.actingAppId) params.set('acting_app_id', query.actingAppId);
      const qs = params.toString();
      return api.get<Record<string, unknown>>(qs ? `${Paths.auditEvents}?${qs}` : Paths.auditEvents, reqOpts);
    },

    auditConsensusVotes(txId: string): Promise<Record<string, unknown>> {
      const trimmed = txId.trim();
      if (!trimmed) {
        return Promise.reject(new Error('txId is required for auditConsensusVotes'));
      }
      return api.get<Record<string, unknown>>(`${Paths.auditConsensusVotes}?tx_id=${encodeURIComponent(trimmed)}`, reqOpts);
    },

    auditVerify(fromSeq?: number): Promise<AuditVerifyResult> {
      const qs = fromSeq !== undefined ? `?from_seq=${encodeURIComponent(String(fromSeq))}` : '';
      return api.get<AuditVerifyResult>(`${Paths.auditVerify}${qs}`, reqOpts);
    },

    stream(onEvent: (ev: StreamEvent) => void, onState?: (state: ConnectionState) => void): GatewayStream {
      const gs = new GatewayStream({
        baseUrl,
        onEvent,
        onState: onState ?? (() => {}),
      });
      gs.start();
      return gs;
    },
  };
}
