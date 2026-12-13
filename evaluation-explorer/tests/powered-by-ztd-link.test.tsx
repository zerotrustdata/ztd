// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import { PoweredByZtdLink } from '../src/components/PoweredByZtdLink';

describe('PoweredByZtdLink', () => {
  it('links to the ztd repository', () => {
    render(<PoweredByZtdLink />);

    const link = screen.getByRole('link', { name: /Powered by ztd/i });
    expect(link).toHaveAttribute('href', 'https://github.com/zerotrustdata/ztd');
    expect(link).toHaveAttribute('rel', 'noopener noreferrer');
    expect(link).toHaveAttribute('target', '_blank');
  });
});
