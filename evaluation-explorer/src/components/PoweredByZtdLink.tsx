// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { ZTD_SITE_URL } from '../content/platform';

/** Header link to zerotrustdata.io, the ztd platform home that powers this Explorer. */
export function PoweredByZtdLink() {
  return (
    <a
      className="header-powered-by"
      href={ZTD_SITE_URL}
      target="_blank"
      rel="noopener noreferrer"
      title="Zero Trust Data — zerotrustdata.io"
      aria-label="Powered by ztd"
    >
      <span className="header-powered-by-label">Powered by</span>
      <span className="header-powered-by-name">ztd</span>
    </a>
  );
}
