// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

// Cloudflare Worker for the Explorer site. wrangler.jsonc routes only /api/*
// here (assets.run_worker_first); every other path is served from dist/.

import { handleDatasetsApi, type DatasetsEnv } from './datasets';

interface Env extends DatasetsEnv {
  ASSETS: { fetch(request: Request): Promise<Response> };
}

export default {
  fetch(request: Request, env: Env): Promise<Response> {
    if (new URL(request.url).pathname.startsWith('/api/')) {
      return handleDatasetsApi(request, env, (input, init) => fetch(input, init));
    }
    return env.ASSETS.fetch(request);
  },
};
