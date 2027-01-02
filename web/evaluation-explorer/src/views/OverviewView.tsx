// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Live view (/live) — the live event stream. Runs live in the shared drawer.

import { useStoreState } from '../state/store';
import { LiveEventStream } from '../components/LiveEventStream';

export function OverviewView() {
  const events = useStoreState((state) => state.events);
  const connection = useStoreState((state) => state.connection);
  const streamConnection = useStoreState((state) => state.streamConnection);
  const streamTransport = useStoreState((state) => state.streamTransport);
  const isReconciling = useStoreState((state) => state.pendingSnapshot !== null);

  return (
    <div className="overview">
      <LiveEventStream
        events={events}
        connection={connection}
        streamConnection={streamConnection}
        streamTransport={streamTransport}
        isReconciling={isReconciling}
      />
    </div>
  );
}
