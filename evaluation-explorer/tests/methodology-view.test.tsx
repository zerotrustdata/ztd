// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { fireEvent, render, screen, within } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { MethodologyView } from '../src/views/MethodologyView';

describe('MethodologyView', () => {
  it('keeps every section navigable through the shared anchor behavior', () => {
    render(<MethodologyView />);
    const navigation = within(screen.getByRole('complementary', { name: 'Documentation navigation' }));
    const links = navigation.getAllByRole('link');
    expect(links).toHaveLength(12);
    for (const link of links) {
      const section = document.getElementById(link.getAttribute('href')!.slice(1))!;
      expect(section).toBeInTheDocument();
      section.scrollIntoView = vi.fn();
      fireEvent.click(link);
      expect(section.scrollIntoView).toHaveBeenCalledWith({ behavior: 'smooth', block: 'start' });
      expect(link).toHaveAttribute('aria-current', 'location');
    }
    expect(screen.getByRole('link', { name: /Read the 14-page Paper \(PDF\)/ })).toHaveAttribute(
      'href',
      'https://zerotrustdata.io/papers/zero-tax-cryptographic-governance-2026.pdf',
    );
    expect(screen.getByRole('link', { name: /DOI 10\.5281\/zenodo\.25817871/ })).toHaveAttribute(
      'href',
      'https://doi.org/10.5281/zenodo.25817871',
    );
    expect(within(screen.getByRole('navigation', { name: 'Evidence chain' })).getByText('Operator PEP')).toBeInTheDocument();
  });
});
