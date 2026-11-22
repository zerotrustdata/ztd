// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { RUNPOD_AFFILIATE_DETAIL, RUNPOD_AFFILIATE_PERK, RUNPOD_AFFILIATE_URL } from '../content/platform';

/** Header affiliate link to RunPod; rel="sponsored" marks it as a paid referral. */
export function RunPodAffiliateLink() {
  return (
    <a
      className="header-affiliate"
      href={RUNPOD_AFFILIATE_URL}
      target="_blank"
      rel="sponsored noopener noreferrer"
      title={RUNPOD_AFFILIATE_DETAIL}
      aria-label={RUNPOD_AFFILIATE_DETAIL}
    >
      <span className="header-affiliate-logo" aria-hidden="true" />
      <span className="header-affiliate-perk" aria-hidden="true">{RUNPOD_AFFILIATE_PERK}</span>
    </a>
  );
}
