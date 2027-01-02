// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import { PoweredByZtdLink } from '../src/components/PoweredByZtdLink';

describe('PoweredByZtdLink', () => {
  it('links to zerotrustdata.io', () => {
    render(<PoweredByZtdLink />);

    const link = screen.getByRole('link', { name: /Powered by ztd/i });
    expect(link).toHaveAttribute('href', 'https://zerotrustdata.io/');
    expect(link).toHaveAttribute('rel', 'noopener noreferrer');
    expect(link).toHaveAttribute('target', '_blank');
  });
});
