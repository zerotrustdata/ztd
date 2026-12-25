// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { Link } from 'react-router-dom';
import { MODEL_ROLES } from '../content/roles';
import { useStoreState } from '../state/store';
import {
  activeCampaignsEqual,
  resolveActiveCampaigns,
  type ActiveCampaignSummary,
  type CampaignRoleIndicator,
} from '../views/campaign-activity';
import { roleLabel } from '../views/derived';
import { formatNumber } from './shared';

/** Minimum width (px) per campaign tile when rendered inline inside the primary header row. */
export const MIN_INLINE_CAMPAIGN_TILE_WIDTH = 156;
/** Fallback inline tile capacity before ResizeObserver measures the header slot (e.g. jsdom). */
export const DEFAULT_INLINE_CAMPAIGN_CAPACITY = 4;

/** Subscribes to all currently running evaluation campaigns across all live datasets. */
export function useActiveCampaigns(): ActiveCampaignSummary[] {
  return useStoreState(
    (state) =>
      resolveActiveCampaigns(
        state.evaluations,
        state.models,
        state.events,
        state.assignmentEvents,
        state.assignments,
      ),
    activeCampaignsEqual,
  );
}

function roleNameFor(role: CampaignRoleIndicator['role']): string {
  return MODEL_ROLES.find((entry) => entry.wire === role)?.name ?? roleLabel(role);
}

function roleStatusSummary(slot: CampaignRoleIndicator): string {
  if (slot.status === 'active') {
    if (slot.activeCount > 1) return `running (${formatNumber(slot.activeCount)} active)`;
    return slot.taskId ? `running on ${slot.taskId}` : 'running';
  }
  if (slot.status === 'completed') return 'completed';
  if (slot.status === 'idle') return 'idle';
  return 'not assigned';
}

function roleBadgeTitle(slot: CampaignRoleIndicator): string {
  const name = roleNameFor(slot.role);
  const model = slot.displayName ?? slot.variantId;
  const status = roleStatusSummary(slot);
  return model ? `${name}: ${model} (${status})` : `${name}: ${status}`;
}

function roleBadgeAriaLabel(slot: CampaignRoleIndicator): string {
  return roleBadgeTitle(slot);
}

function campaignAriaLabel(campaign: ActiveCampaignSummary): string {
  const providerPrefix = campaign.providerLabel ? `${campaign.providerLabel} · ` : '';
  const activeRoles = campaign.roles.filter((role) => role.status === 'active');
  const activeSummary =
    activeRoles.length > 0
      ? activeRoles
          .map((role) => `${roleNameFor(role.role)} running${role.taskId ? ` on ${role.taskId}` : ''}`)
          .join(', ')
      : 'running';
  const progress =
    campaign.total > 0
      ? ` ${formatNumber(campaign.done)} of ${formatNumber(campaign.total)} assignments complete (${campaign.percent}%).`
      : '';
  return `${providerPrefix}${campaign.fullModelName}: ${activeSummary}.${progress}`;
}

function campaignTooltip(campaign: ActiveCampaignSummary): string {
  const lines: string[] = [];
  const head = campaign.providerDetail
    ? `${campaign.providerDetail} · ${campaign.fullModelName}`
    : campaign.fullModelName;
  lines.push(head);
  if (campaign.total > 0) {
    lines.push(`${formatNumber(campaign.done)} / ${formatNumber(campaign.total)} assignments (${campaign.percent}%)`);
  }
  for (const slot of campaign.roles) {
    if (slot.status === 'unassigned') continue;
    lines.push(roleBadgeTitle(slot));
  }
  return lines.join('\n');
}

function CampaignTile({ campaign }: { campaign: ActiveCampaignSummary }) {
  const detailHref = `/evaluations/${campaign.datasetId}/${campaign.runId}`;

  return (
    <li className="header-campaign-item">
      <Link
        to={detailHref}
        className={`header-campaign-tile${campaign.hasActiveRole ? ' has-active-role' : ''}`}
        data-series={campaign.providerSeries}
        aria-label={campaignAriaLabel(campaign)}
        title={campaignTooltip(campaign)}
      >
        <div className="header-campaign-tile-top">
          <span className="header-campaign-provider">
            <span className="header-campaign-provider-dot" aria-hidden="true" />
            {campaign.providerLabel ? (
              <span className="header-campaign-provider-name">{campaign.providerLabel}</span>
            ) : null}
          </span>
          <span className="header-campaign-roles" role="group" aria-label="Model role activity">
            {campaign.roles.map((slot) => (
              <span
                key={slot.role}
                className={`header-campaign-role-badge is-${slot.status}`}
                data-role={slot.role}
                data-status={slot.status}
                title={roleBadgeTitle(slot)}
                aria-label={roleBadgeAriaLabel(slot)}
              >
                {slot.letter}
              </span>
            ))}
          </span>
        </div>
        <div className="header-campaign-tile-bottom">
          <span className="header-campaign-model">{campaign.modelLabel}</span>
          {campaign.total > 0 ? (
            <span className="header-campaign-pct">{campaign.percent}%</span>
          ) : null}
        </div>
        {campaign.total > 0 ? (
          <div
            className="header-campaign-progress"
            role="progressbar"
            aria-valuenow={campaign.done}
            aria-valuemin={0}
            aria-valuemax={campaign.total}
            aria-label={`${campaign.fullModelName} campaign progress`}
          >
            <div
              className="header-campaign-progress-fill"
              style={{ width: `${campaign.percent}%` }}
            />
          </div>
        ) : null}
      </Link>
    </li>
  );
}

/** Compact fleet status summary rendered in the primary bar when concurrent campaigns
 *  expand into the full-width tray below the primary header row. */
export function ActiveCampaignSummaryBar({
  campaigns,
  expanded,
  onToggle,
}: {
  campaigns: ActiveCampaignSummary[];
  expanded: boolean;
  onToggle: () => void;
}) {
  if (campaigns.length === 0) return null;

  const distinctProviders = new Set(
    campaigns
      .map((campaign) => campaign.providerLabel)
      .filter((label): label is string => Boolean(label)),
  );
  const distinctSeries = Array.from(
    new Set(
      campaigns
        .map((campaign) => campaign.providerSeries)
        .filter((series): series is NonNullable<ActiveCampaignSummary['providerSeries']> => Boolean(series)),
    ),
  );
  const activeCounts = {
    P: campaigns.filter((campaign) => campaign.roles.some((role) => role.role === 'primary' && role.status === 'active')).length,
    A: campaigns.filter((campaign) => campaign.roles.some((role) => role.role === 'assistant' && role.status === 'active')).length,
    L: campaigns.filter((campaign) => campaign.roles.some((role) => role.role === 'lite' && role.status === 'active')).length,
  };

  return (
    <div className="header-campaign-summary" role="region" aria-label="Running campaigns summary">
      <button
        type="button"
        className="header-campaign-summary-toggle"
        onClick={onToggle}
        aria-expanded={expanded}
        aria-controls="header-campaign-tray"
        title={expanded ? 'Collapse running campaigns strip' : 'Expand all running campaigns'}
      >
        <span className="header-campaign-live-dot" aria-hidden="true" />
        <span className="header-campaign-summary-count">
          {formatNumber(campaigns.length)} running
        </span>
        {distinctProviders.size > 0 ? (
          <span className="header-campaign-summary-providers">
            {distinctSeries.length > 0 ? (
              <span className="header-campaign-summary-swatches" aria-hidden="true">
                {distinctSeries.map((series) => (
                  <span
                    key={series}
                    className="header-campaign-provider-dot"
                    data-series={series}
                  />
                ))}
              </span>
            ) : null}
            <span>
              {formatNumber(distinctProviders.size)}{' '}
              {distinctProviders.size === 1 ? 'provider' : 'providers'}
            </span>
          </span>
        ) : null}
        <span className="header-campaign-summary-roles" aria-label="Active roles across campaigns">
          {(['P', 'A', 'L'] as const).map((letter) => (
            <span
              key={letter}
              className={`header-campaign-role-badge header-campaign-summary-role${activeCounts[letter] > 0 ? ' is-active' : ' is-idle'}`}
            >
              {letter}
              {activeCounts[letter] > 0 ? <span className="header-campaign-summary-role-num">{activeCounts[letter]}</span> : null}
            </span>
          ))}
        </span>
        <span className="header-campaign-summary-action" aria-hidden="true">
          {expanded ? 'Hide ▴' : 'Show ▾'}
        </span>
      </button>
    </div>
  );
}

export function ActiveCampaignBar({
  campaigns: providedCampaigns,
  mode = 'inline',
}: {
  campaigns?: ActiveCampaignSummary[];
  mode?: 'inline' | 'tray';
}) {
  const storeCampaigns = useActiveCampaigns();
  const campaigns = providedCampaigns ?? storeCampaigns;
  if (campaigns.length === 0) return null;

  return (
    <div
      className={`header-campaign-bar is-${mode}`}
      role="region"
      aria-label={`Running campaigns (${campaigns.length})`}
    >
      <ul className="header-campaign-list">
        {campaigns.map((campaign) => (
          <CampaignTile key={`${campaign.datasetId}:${campaign.runId}`} campaign={campaign} />
        ))}
      </ul>
    </div>
  );
}
