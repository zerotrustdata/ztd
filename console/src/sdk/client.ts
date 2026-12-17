// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

// Model-friendly browser SDK built directly on console/src/lib/.
// Served by the Gateway at /.well-known/ztd/client.js so any user- or
// model-built UI (hosted same-origin under /apps/<name>/ or connected via
// `ztd gw connect`) gets audited WebAuthn passkeys, L3 Notary approvals,
// Operator liveness, live SSE, and audit chain verification with zero
// hand-rolled cryptography or transport plumbing.

import { api, ApiError, onUnauthorized, setApiBaseUrl } from '../lib/api';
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
  id?: string;
  user_id?: string;
  expires_at?: string;
  [key: string]: unknown;
}

export interface ZtdClientOptions {
  /** Gateway origin for cross-origin apps (empty string = same origin, the default for /apps/). */
  baseUrl?: string;
}

export interface AuditEventsQuery {
  limit?: number;
  offset?: number;
  eventType?: string;
}

export interface AuditVerifyResult {
  valid?: boolean;
  ok?: boolean;
  checked_count?: number;
  head_seq?: number;
  head_hash?: string;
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
  auditConsensusVotes(txId?: string): Promise<Record<string, unknown>>;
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
  setApiBaseUrl(baseUrl);

  async function me(): Promise<User | null> {
    try {
      const res = await api.get<User | { user: User }>(Paths.usersMe, { sessionBound: false });
      if (res && typeof res === 'object' && 'user' in res && res.user) return res.user;
      return (res as User) ?? null;
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) return null;
      throw err;
    }
  }

  async function session(): Promise<WebSession | null> {
    try {
      const res = await api.get<WebSession | { session: WebSession }>(Paths.sessionsMe, { sessionBound: false });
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

    health: () => api.get<Record<string, unknown>>(Paths.health, { sessionBound: false }),
    bootstrapStatus: () => api.get<BootstrapStatus>(Paths.bootstrapStatus, { sessionBound: false }),
    me,
    session,

    async registerBootstrap(displayName: string): Promise<User | null> {
      await registerBootstrapPasskey(displayName);
      return me();
    },

    async signIn(userId: string): Promise<User | null> {
      await authenticatePasskey(userId);
      return me();
    },

    async enroll(token: string): Promise<User | null> {
      await registerEnrollmentPasskey(token);
      return me();
    },

    async logout(): Promise<void> {
      await api.post(Paths.logout, {}, { sessionBound: false });
    },

    async operators(): Promise<Operator[]> {
      const res = await api.get<{ operators?: Operator[] } | Operator[]>(Paths.operators);
      if (Array.isArray(res)) return res;
      return Array.isArray(res?.operators) ? res.operators : [];
    },

    async bindOperators(operatorIds: string[]): Promise<void> {
      await api.post(Paths.operatorsBind, { operator_ids: operatorIds });
    },

    async unbindOperators(operatorIds: string[]): Promise<void> {
      await api.post(Paths.operatorsUnbind, { operator_ids: operatorIds });
    },

    async approvals(): Promise<SuspendedTransaction[]> {
      const res = await api.get<
        { transactions?: SuspendedTransaction[]; pending?: SuspendedTransaction[]; approvals?: SuspendedTransaction[] } | SuspendedTransaction[]
      >(Paths.approvals);
      if (Array.isArray(res)) return res;
      if (Array.isArray(res?.transactions)) return res.transactions;
      if (Array.isArray(res?.pending)) return res.pending;
      return Array.isArray(res?.approvals) ? res.approvals : [];
    },

    approve: (txHash: string, onSigned?: () => void) => approveTransaction(txHash, onSigned),

    async deny(approvalId: string): Promise<void> {
      await api.post(Paths.approvalsRespond, { approval_id: approvalId, approved: false });
    },

    auditSummary: () => api.get<Record<string, unknown>>(Paths.auditSummary),

    auditEvents(query: AuditEventsQuery = {}): Promise<Record<string, unknown>> {
      const params = new URLSearchParams();
      if (query.limit !== undefined) params.set('limit', String(query.limit));
      if (query.offset !== undefined) params.set('offset', String(query.offset));
      if (query.eventType) params.set('event_type', query.eventType);
      const qs = params.toString();
      return api.get<Record<string, unknown>>(qs ? `${Paths.auditEvents}?${qs}` : Paths.auditEvents);
    },

    auditConsensusVotes(txId?: string): Promise<Record<string, unknown>> {
      const qs = txId ? `?transaction_id=${encodeURIComponent(txId)}` : '';
      return api.get<Record<string, unknown>>(`${Paths.auditConsensusVotes}${qs}`);
    },

    auditVerify(fromSeq?: number): Promise<AuditVerifyResult> {
      const qs = fromSeq !== undefined ? `?from_seq=${encodeURIComponent(String(fromSeq))}` : '';
      return api.get<AuditVerifyResult>(`${Paths.auditVerify}${qs}`);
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
