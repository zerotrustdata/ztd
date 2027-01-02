// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

import type { ReleaseProvenance } from '../contract/types';

// VERSION is the platform release owner. The bundle records its build release;
// it does not derive a release from the newest campaign or verifier version.
export const CURRENT_PLATFORM_RELEASE = __ZTD_PLATFORM_RELEASE__;

export function isReleaseSeries(release: string): boolean {
  return /^v?\d+\.\d+\.x$/i.test(release);
}

export function toReleaseSeries(release: string): string {
  const match = /^v?(\d+\.\d+)(?:\.|$)/.exec(release);
  if (match) {
    return `v${match[1]}.x`;
  }
  return release;
}

function hasKnownRelease(record: ReleaseProvenance): record is ReleaseProvenance & { release: string } {
  return Boolean(record.release) && (record.release_basis === 'recorded' || record.release_basis === 'asserted');
}

export function matchesRelease(record: ReleaseProvenance, release: string): boolean {
  if (release === 'all') return true;
  if (!hasKnownRelease(record)) return false;
  if (isReleaseSeries(release)) {
    return toReleaseSeries(record.release).toLowerCase() === release.toLowerCase();
  }
  return record.release === release;
}

// A summary-only run is one the read model carries only as its catalog and
// summaries, with no published run bundle: its release is unknown or outside
// the detail series the bootstrap names. Before a read model arrives no series
// is known and no run is summary-only.
export function isSummaryOnlyRun(record: ReleaseProvenance, detailSeries: readonly string[] | null): boolean {
  if (detailSeries === null) return false;
  return !hasKnownRelease(record) || !detailSeries.includes(toReleaseSeries(record.release));
}

export function releaseLabel(record: ReleaseProvenance): string {
  return hasKnownRelease(record) ? `${record.release} (${record.release_basis})` : 'Unknown release';
}

export function releaseTag(record: ReleaseProvenance): string | undefined {
  return hasKnownRelease(record) ? record.release : undefined;
}

function releaseParts(release: string): number[] {
  return release.replace(/^v/, '').split(/[.-]/).map((part) => Number.parseInt(part, 10) || 0);
}

// Orders release tags newest first by numeric version (v1.10.0 > v1.9.0).
export function compareReleasesDescending(a: string, b: string): number {
  const left = releaseParts(a);
  const right = releaseParts(b);
  for (let index = 0; index < Math.max(left.length, right.length); index += 1) {
    const delta = (right[index] ?? 0) - (left[index] ?? 0);
    if (delta !== 0) return delta;
  }
  return b.localeCompare(a);
}

// The default view release is the newest release the feed actually carries.
// The build release is only the fallback before any attributed record lands,
// so a platform upgrade never blanks a page whose evidence predates it.
export function defaultViewRelease(records: Iterable<ReleaseProvenance>): string {
  const releases = new Set<string>();
  for (const record of records) {
    if (hasKnownRelease(record)) releases.add(record.release);
  }
  return Array.from(releases).sort(compareReleasesDescending)[0] ?? CURRENT_PLATFORM_RELEASE;
}

// The newest attributed release among records that `admits` accepts. Records
// are checked newest first and the check stops at the first accepted record,
// so an expensive `admits` runs only as far as it has to.
export function newestAdmittedRelease<T extends ReleaseProvenance>(
  records: Iterable<T>,
  admits: (record: T) => boolean,
): string | undefined {
  return Array.from(records)
    .filter((record): record is T & { release: string } => hasKnownRelease(record))
    .sort((a, b) => compareReleasesDescending(a.release, b.release))
    .find(admits)?.release;
}
