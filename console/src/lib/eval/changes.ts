// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

// What can change under an evaluation screen. Every read names the topics it
// shows and every action names the topics it touches, so a change refreshes
// exactly the screens that show it. The Gateway announces changes made
// elsewhere with ztd.v1.platform.evaluations.changed.

export type Topic =
  | 'runs'
  | 'campaigns'
  | 'models'
  | 'suites'
  | 'formations'
  | 'rollouts'
  | 'training'
  | 'missions'
  | 'backups'
  | `run:${string}`
  | `campaign:${string}`
  | `mission:${string}`;

export type EvaluationsChange = { subject: 'tasks'; taskId?: string } | { subject: 'runs'; campaignId: string };

/** Reads an evaluations.changed payload (models.EvaluationsChangedPayload), or null when it is not one. */
export function parseEvaluationsChange(data: Record<string, unknown>): EvaluationsChange | null {
  const { subject, task_id, campaign_id } = data;
  if (subject === 'tasks') return { subject, taskId: typeof task_id === 'string' ? task_id : undefined };
  if (subject === 'runs' && typeof campaign_id === 'string' && campaign_id) return { subject, campaignId: campaign_id };
  return null;
}
