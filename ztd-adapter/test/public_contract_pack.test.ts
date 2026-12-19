// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

import { describe, expect, it } from 'vitest';
import { createHash } from 'node:crypto';
import { readFileSync, readdirSync } from 'node:fs';
import { join, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';

import { isPublicFeedBatch, isPublicFeedBootstrap, isPublicProofSegmentsResponse, isPublicProofHead } from '../contract-pack/public/models';

const adapterRoot = join(dirname(fileURLToPath(import.meta.url)), '..');
const publicPack = join(adapterRoot, 'contract-pack', 'public');

function readJson(name: string): Record<string, unknown> {
  return JSON.parse(readFileSync(join(publicPack, name), 'utf8'));
}

describe('public spectator contract pack', () => {
  it('contains a mirror-only runtime schema', () => {
    const schema = readJson('runtime-config.schema.json') as {
      additionalProperties: boolean;
      required: string[];
      properties: Record<string, unknown>;
    };
    expect(schema.additionalProperties).toBe(false);
    expect(schema.required).toEqual(['schema_version', 'mirror_origin']);
    expect(Object.keys(schema.properties).sort()).toEqual(['mirror_origin', 'schema_version']);
  });

  it('exposes only anonymous read operations', () => {
    const openapi = readJson('public-read.openapi.json') as { paths: Record<string, Record<string, unknown>> };
    expect(Object.keys(openapi.paths).sort()).toEqual([
      '/history/{first_sequence}.json.gz',
      '/live/runs/{run_id}.jsonl.gz',
      '/live/status.json',
      '/pointer.json',
      '/runs/{sha256}.jsonl.gz',
      '/fixtures/{sha256}',
      '/read-model/{read_model_sha256}.json.gz',
      '/stream',
    ].sort());
    for (const methods of Object.values(openapi.paths)) expect(Object.keys(methods)).toEqual(['get']);
    expect(JSON.stringify(openapi)).not.toMatch(/ingest|gateway|passkey|credential|producer/i);
  });

  it('contains disclosure, proof, event, verifier, and honest-state fixtures', () => {
    const disclosure = readJson('disclosure-matrix.json') as { default: string; prohibited_fields?: string[] };
    expect(disclosure.default).toBe('prohibited');
    expect(disclosure.prohibited_fields).toBeUndefined();
    expect(() => readJson('event-schemas.json')).not.toThrow();
    expect(() => readJson('proof-schemas.json')).not.toThrow();
    expect(readFileSync(join(publicPack, 'offline-verifier.md'), 'utf8')).toContain('ML-DSA-65');
    expect(readdirSync(join(publicPack, 'fixtures')).sort()).toEqual([
      'active.json',
      'delayed.json',
      'intentionally-stopped.json',
      'safety-stopped.json',
      'source-offline.json',
      'stale.json',
    ]);
  });

  it('describes a proof head without duplicating artifact entries', () => {
    const head = {
      schema_version: '1.0.0', source_id: 'source', segment_index: 2, proof_root_sha256: 'a'.repeat(64), campaign_id: 'campaign', campaign_revision: 'revision',
      verified_index_generation_hash: 'b'.repeat(64), verification_ok: true, artifact_count: 128,
      verifier_instructions: 'Verify the signed log.', generated_at: '2026-10-25T00:00:00Z',
      signing_key_id: 'key', signature: 'c'.repeat(6618),
    };
    expect(isPublicProofHead(head)).toBe(true);
    expect(isPublicProofHead({ ...head, segment_index: '2' })).toBe(false);
    expect(isPublicProofHead({ ...head, artifact_count: '128' })).toBe(false);
    const proofs = readJson('proof-schemas.json') as { schemas: Record<string, Record<string, unknown>> };
    expect(proofs.schemas.public_proof_head).not.toHaveProperty('artifacts');
    expect(proofs.schemas.public_proof_head).not.toHaveProperty('entries');
  });

  it('describes typed signed logs including withdrawal-only segments', () => {
    const segment = {
      schema_version: '1.0.0', source_id: 'source', segment_index: 2,
      previous_root: 'a'.repeat(64), proof_root_sha256: 'c'.repeat(64), verification_ok: true,
      withdrawn_artifact_ids: ['b'.repeat(64)],
      generated_at: '2026-10-17T00:00:00Z', signing_key_id: 'key', signature: 'd'.repeat(6618),
    };
    const response = { schema_version: '1.0.0', source_id: 'source', segments: [segment] };
    expect(isPublicProofSegmentsResponse(response)).toBe(true);
    expect(isPublicProofSegmentsResponse({ ...response, segments: [{ ...segment, segment_index: '2' }] })).toBe(false);
    const instructions = readFileSync(join(publicPack, 'offline-verifier.md'), 'utf8');
    expect(instructions).toContain('verify-proof --segments');
    expect(instructions).toContain('--key-registry');
    expect(instructions).toContain('assignment_audit_slice');
    expect(instructions).toContain('--pointer pointer.json');
    expect(instructions).toContain('--read-model read-model.json.gz');
  });

  it('ships structurally valid fixtures with verifiable batch hashes and signatures', () => {
    const fixture = JSON.parse(readFileSync(join(publicPack, 'fixtures', 'active.json'), 'utf8')) as {
      fixture_public_key: string;
      signed_batch: Record<string, unknown>;
      bootstrap: unknown;
    };
    expect(isPublicFeedBatch(fixture.signed_batch)).toBe(true);
    expect(isPublicFeedBootstrap(fixture.bootstrap)).toBe(true);
    const batch = fixture.signed_batch as {
      protocol_version: string;
      schema_version: string;
      source_id: string;
      first_sequence: number;
      last_sequence: number;
      previous_batch_hash: string;
      record_hashes: string[];
      generated_at: string;
      signing_key_id: string;
      content_hash: string;
      signature: string;
      records: Array<{ record_hash: string; record_bytes: string }>;
    };
    expect(createHash('sha256').update(batch.records[0].record_bytes).digest('hex')).toBe(batch.records[0].record_hash);
    const hash = createHash('sha256');
    for (const value of [batch.protocol_version, batch.schema_version, batch.source_id, String(batch.first_sequence), String(batch.last_sequence), batch.previous_batch_hash, ...batch.record_hashes, batch.generated_at, batch.signing_key_id]) hash.update(value);
    expect(hash.digest('hex')).toBe(batch.content_hash);
    expect(fixture.fixture_public_key).toMatch(/^[0-9a-f]{3904}$/);
    expect(createHash('sha256').update(Buffer.from(fixture.fixture_public_key, 'hex')).digest('hex')).toBe(batch.signing_key_id);
    expect(batch.signature).toMatch(/^[0-9a-f]{6618}$/);
    // Full ML-DSA-65 cryptographic verification of these fixtures runs in Go (internal/services/gateway/public_feed_contract_pack_test.go).
  });
});
