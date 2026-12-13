// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { ZTD_REPO_URL } from '../content/platform';

/** Header link to the ztd repository that this Explorer is a live deployment of. */
export function PoweredByZtdLink() {
  return (
    <a
      className="header-powered-by"
      href={ZTD_REPO_URL}
      target="_blank"
      rel="noopener noreferrer"
      title="ztd on GitHub"
      aria-label="Powered by ztd"
    >
      <span className="header-powered-by-label">Powered by</span>
      <span className="header-powered-by-name">ztd</span>
    </a>
  );
}
