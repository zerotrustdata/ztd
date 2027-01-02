// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import { useStoreState } from './store';

/** The feed owns runtime configuration; evidence rows share its mirror origin. */
export function useMirrorOrigin(): string | null {
  return useStoreState((state) => state.mirrorOrigin);
}
