// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import { platformRelease } from './build-platform-release.ts';

export default defineConfig({
  define: { __ZTD_PLATFORM_RELEASE__: JSON.stringify(platformRelease) },
  plugins: [react()],
  server: {
    host: '127.0.0.1',
    // The Gateway's evaluation explorer listener holds 5173 and serves the feed
    // that public/runtime.json names, so the dev server takes the next free port.
    port: 5175,
    strictPort: true,
  },
  build: {
    outDir: 'dist',
    sourcemap: false,
    target: 'es2022',
    rolldownOptions: {
      output: {
        // Every node_modules module (react, react-dom, react-router-dom,
        // @tanstack/react-table and their transitive dependencies) shares one
        // vendor chunk whose hash stays stable across app-only changes.
        codeSplitting: {
          groups: [{ name: 'vendor', test: /[\\/]node_modules[\\/]/ }],
        },
      },
    },
  },
});
