// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { defineConfig } from 'vite';

export default defineConfig({
  root: 'reference-ui',
  build: {
    outDir: 'reference-ui/dist',
    emptyOutDir: true,
  },
  server: {
    port: 5174,
  },
});
