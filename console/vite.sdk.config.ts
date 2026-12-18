// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { defineConfig } from 'vite';

const BSL_BANNER = `// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.`;

// Builds the standalone browser SDK (dist/ztd-client.js) served by the Gateway
// at /.well-known/ztd/client.js. Runs immediately after the Console SPA build
// without emptying dist/, so `make console-embed` embeds both together.
export default defineConfig({
  build: {
    outDir: 'dist',
    emptyOutDir: false,
    sourcemap: false,
    target: 'es2022',
    lib: {
      entry: 'src/sdk/client.ts',
      formats: ['es'],
      fileName: () => 'ztd-client.js',
    },
    rolldownOptions: {
      output: {
        banner: BSL_BANNER,
      },
    },
  },
});
