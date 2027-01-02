// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { defineConfig } from 'vitest/config';
import react from '@vitejs/plugin-react';
import { platformRelease } from './build-platform-release.ts';

export default defineConfig({
  define: { __ZTD_PLATFORM_RELEASE__: JSON.stringify(platformRelease) },
  plugins: [react()],
  test: {
    environment: 'jsdom',
    globals: true,
    setupFiles: ['./tests/setup.ts'],
    css: false,
    include: ['tests/**/*.test.ts', 'tests/**/*.test.tsx'],
    exclude: ['e2e', 'node_modules', 'dist'],
  },
});
