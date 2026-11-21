// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import { RunPodAffiliateLink } from '../src/components/RunPodAffiliateLink';

describe('RunPodAffiliateLink', () => {
  it('links to the RunPod referral as a sponsored link with the sign-up perk', () => {
    render(<RunPodAffiliateLink />);

    const link = screen.getByRole('link', { name: /RunPod affiliate link/i });
    expect(link).toHaveAttribute('href', 'https://runpod.io?ref=ahsyg0np');
    expect(link).toHaveAttribute('rel', 'sponsored noopener noreferrer');
    expect(link).toHaveAttribute('target', '_blank');
    expect(link).toHaveAccessibleName(/one-time \$5–500 credit/);
    expect(link).toHaveTextContent('$5–500 GPU credit');
  });
});
