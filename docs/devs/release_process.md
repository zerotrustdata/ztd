---
doc_id: release_process
title: Release Process
audience: maintainers and coding agents
status: current
version: v1.20.0
last_updated: 2027-01-02
owners:
  - VERSION
  - Makefile
  - CHANGELOG.md
  - .github/workflows/release-binary.yml
  - .github/workflows/release-datasets.yml
  - eval/datasets-release.json
  - eval/NOTICE
  - scripts/release.sh
  - scripts/release-preflight.sh
  - scripts/release-rehearse.sh
  - scripts/release-datasets.sh
  - scripts/release-datasets-rehearse.sh
  - scripts/release-publish.sh
  - scripts/release-r2.sh
  - scripts/release-artifacts.sh
  - scripts/release_datasets.py
  - scripts/release_models.py
  - scripts/build-sovereign-bundle.sh
  - internal/services/inference/model_manifest.json
  - internal/tools/versionsync/
  - internal/cli/cmd/test/release_smoke.go
  - web/website/worker.js
related:
  - docs/devs/devs.md
  - docs/devs/docs.md
  - docs/devs/tests.md
  - docs/devs/troubleshooting.md
  - docs/guides/ux_smoke_test.md
when_to_read: Preparing and publishing a platform release.
do_not_use_for:
  - Coding invariants (docs/devs/devs.md)
  - Documentation audit rules (docs/devs/docs.md)
  - Test tiers (docs/devs/tests.md)
  - Diagnostics and recovery beyond release publication (docs/devs/troubleshooting.md)
---

# Release Process

## Purpose

How a ztd release is prepared, tagged, signed, and published. One maintainer owns releases; coding agents may prepare the working tree but never commit, push, or tag.

## Quick index

- [Purpose](#purpose)
- [Quick index](#quick-index)
- [Invariants](#invariants)
- [Owned surfaces](#owned-surfaces)
- [Procedures](#procedures)
  - [Prepare the release](#prepare-the-release)
  - [Tag and publish](#tag-and-publish)
  - [Release Signing](#release-signing)
  - [Dataset and benchmark publication](#dataset-and-benchmark-publication)
  - [Downloads, recovery, and rollback](#downloads-recovery-and-rollback)
- [Anti-patterns](#anti-patterns)
- [Links out](#links-out)

## Invariants

IDs are stable and never reused. Gaps are retired IDs.

| ID | Rule |
| :--- | :--- |
| INV-REL-DUTY-01 | Coding agents MUST NOT run `git commit`, `git push`, `gh pr create`, or `make release`. |
| INV-REL-DUTY-02 | The maintainer commits, merges to `main`, and runs `make release` from an up-to-date `main`. |
| INV-REL-VER-01 | `VERSION` (`vX.Y.Z\n`) is the single source of truth for the platform and protocol version. |
| INV-REL-VER-02 | `make version-sync-check` MUST pass: protocol doc headers, first-party `package.json`/`package-lock.json` versions, the `README.md` badge, the website hero chip, `internal/services/inference/model_manifest.json` (`release`), and `cmd/ztd/main.go` Swagger `@version` match `VERSION`. |
| INV-REL-VER-04 | Each release has `docs/release_notes/vX.Y.x/vX.Y.Z.md` and a row under `## vX.Y.x` in `CHANGELOG.md`. A new minor version creates both the section and the directory. |
| INV-REL-VER-09 | Release notes start with `## [X.Y.Z] - YYYY-MM-DD - <Title>`, where the date is the planned tag date in UTC and the title names what the release delivers. The `CHANGELOG.md` row carries the same date. |
| INV-REL-VER-10 | While the major version is 1, a release that breaks a CLI, wire, or evidence contract, or that requires the Gateway and Operators to upgrade together, bumps the minor version. Patch releases stay compatible within their minor series. |
| INV-REL-SMOKE-01 | `./ztd test release-smoke` MUST pass against the candidate binary before tagging. Scenarios and evidence are described in `docs/guides/ux_smoke_test.md`. |
| INV-REL-SMOKE-03 | Smoke reports MUST read the data Operator's own populated `.ztd` stores, not Gateway state, an empty runtime, or stores combined from different roots. |
| INV-REL-SMOKE-04 | Smoke acceptance requires non-empty receipts, commitments, and file mutations in both Operator and Gateway runtimes, and only `PASS` results for `commitment_chain`, `git_merkle_root`, `file_mutation_linkage`, `receipt_commitment_crosslink`, and every `verification_summary.csv` row. The runner enforces this. |
| INV-REL-DATA-01 | `make datasets-check` MUST pass before tagging: `eval/datasets-release.json` MUST validate fail-closed against schema, SHA-256, Apache 2.0 license, denylist, and Tier 1 source checks. |
| INV-REL-DATA-02 | Published Hugging Face bucket objects under `benchmarks/v<VERSION>/`, `eval-runs/`, `datasets/`, and `releases/v<VERSION>/` are immutable and MUST NOT be overwritten or deleted; rollbacks MUST update only `latest.json`. |
| INV-REL-DATA-03 | `HF_DATASETS_PUBLISH_TOKEN` MUST be stored as a repository-level secret (not shadowed in the `release` environment) with write access scoped strictly to the `badoot/ztd-datasets` storage bucket and `badoot/ztd-datasets` dataset repository, plus read-only access to the `badoot/ztd-datasets-staging` storage bucket. |
| INV-REL-MOD-01 | `make models-check` MUST pass offline before tagging: `internal/services/inference/model_manifest.json` MUST validate fail-closed against schema, 64-hex SHA-256, GGUF metadata expectations, Apache 2.0 license, HTTPS-only mirror, and hardware profile integrity rules. |
| INV-REL-MOD-02 | `make models-verify-mirrors` MUST pass before tagging (enforced automatically by `make release`; override only with `SKIP_MODEL_MIRROR_CHECK=1`): every compiled-in GGUF mirror URL MUST be publicly reachable over anonymous HTTPS with matching `Content-Length` and remote LFS SHA-256 digest (`X-Linked-Etag`). |

## Owned surfaces

| Claim | Path | Verify |
| :--- | :--- | :--- |
| Version | `VERSION`, `internal/tools/versionsync/` | `make version-sync-check` |
| Release index | `CHANGELOG.md`, `docs/release_notes/` | Row and notes file exist |
| Explorer embed | `internal/services/gateway/explorer/static/` | `make explorer-embed`, `make explorer-embed-check` |
| Console embed | `internal/services/gateway/console/static/` | `make console-embed-check` |
| Release smoke | `internal/cli/cmd/test/release_smoke.go` | `make test-release-smoke` (`./ztd test release-smoke`) |
| Tag and publish | `Makefile` (`make release`), `scripts/release.sh`, `.github/workflows/release-binary.yml` | Maintainer only, on `main` |
| Dataset release catalog | `eval/datasets-release.json`, `eval/NOTICE`, `scripts/release_datasets.py`, `scripts/release-datasets.sh`, `.github/workflows/release-datasets.yml` | `make datasets-check`, `make py-test`, `make datasets-verify-public-overlap`, `make datasets-verify-staging`, `make datasets-reconcile-staging`, `make datasets-release`, `make release-datasets-rehearse` |
| Local model manifest & sovereign bundle | `internal/services/inference/model_manifest.json`, `scripts/release_models.py`, `scripts/build-sovereign-bundle.sh` | `make models-check`, `make models-verify-mirrors`, `make py-test`, `make release-sovereign-bundle` |

## Procedures

### Prepare the release

On a release branch:

1. Write `vX.Y.Z` to `VERSION`, run `make version-sync` (protocol docs, npm manifests, README badge, website hero chip, `internal/services/inference/model_manifest.json`, and `cmd/ztd/main.go` Swagger `@version`), then run `make swagger-generate` so `internal/services/gateway/docs/swagger.{json,yaml}` advertise `X.Y.Z`.
2. Rebuild embeds: `make explorer-embed`, then `make console-embed-check` (run `make console-embed` if it fails).
3. Write `docs/release_notes/vX.Y.x/vX.Y.Z.md` (Overview, Added, Changed, Fixed, Compatibility), add its `CHANGELOG.md` row, and add it to the Documentation Catalog in `docs/devs/docs.md` (`INV-DOC-STYLE-05`).
4. Validate catalogs, compiled-in local model manifest, build, and smoke-test: `make datasets-check && make models-check && make py-test && make build && ./ztd test release-smoke`.
5. Publish any newly pinned Apache 2.0 GGUF artifacts to Hugging Face Hub before tagging and confirm `make models-verify-mirrors` passes cleanly over anonymous HTTPS.
6. Commit, open a PR, wait for CI to pass, and merge.

### Tag and publish

```bash
git checkout main && git pull
make release
```

`make release` (`scripts/release.sh`) is the single idempotent release command — safe to re-run after any pre-tag failure without duplicating staging commits or rehearsals. It aborts unless all of the following hold (automatically handling local dataset staging, CI waiting, and dataset rehearsal):

- you are on `main`, and `HEAD` equals `origin/main`;
- version sync leaves the tree clean;
- the release notes file exists;
- `make datasets-check` passes;
- `make models-check` passes (offline compiled-in manifest schema, SHA-256, GGUF, license, and profile checks);
- the tag does not already exist;
- any unstaged prod verified campaigns, proofs, or curated post-training datasets are staged automatically: `scripts/release.sh` resolves the prod eval root from `DATASET_EVAL_ROOT` (auto-detecting sibling `../ztd-prod` when `../ztd-prod/.ztd/data/eval` exists, and failing closed if only a dev `.ztd/data/eval` exists under the repo root unless `ALLOW_DEV_DATASET_ROOT=1` or `SKIP_DATASET_STAGE=1`), builds `./ztd` if absent, and checks freshness via `scripts/release_datasets.py check-freshness --fail-on-stale --eval-project-root <prod-root>`. If new prod artifacts exist and `HF_DATASETS_PUBLISH_TOKEN`/`HF_TOKEN` is exported, it runs `stage-local`, re-validates the catalog, runs `verify-staging --scan-leaks`, commits and pushes `eval/datasets-release.json` to `origin/main`, and waits for the newly triggered `CI` run to pass (`gh run watch --exit-status`). If unstaged prod artifacts exist without an HF token, it fails closed (override only with `SKIP_DATASET_STAGE=1`);
- `CI` (`build-and-test.yml`) has succeeded on `HEAD` (override only for emergencies with `SKIP_CI_CHECK=1`);
- `make models-verify-mirrors` passes over anonymous HTTPS (`Content-Length` + remote LFS SHA-256 match on every compiled-in GGUF mirror; override only with `SKIP_MODEL_MIRROR_CHECK=1`);
- dataset staging/public bucket compatibility is verified: when `uv` is available and staging was not already verified in this run, it runs `verify-staging --scan-leaks` locally if `HF_DATASETS_PUBLISH_TOKEN`/`HF_TOKEN` is exported or anonymous `verify-staging --public-only` otherwise, and confirms a passing `release-datasets.yml` rehearsal on `HEAD` (automatically running `scripts/release-datasets-rehearse.sh` if `HEAD` has not yet rehearsed; override only with `SKIP_DATASET_REHEARSE=1`).

It then tags `vX.Y.Z` and pushes. The tag triggers `release-binary.yml`, which runs these jobs in order. Nothing public changes until `publish`:

1. `validate` and `credentials`: run `scripts/release-preflight.sh` (checking tag/VERSION/revision agreement, clean checkout, release notes, and offline `scripts/release_models.py validate-manifest`) and probe R2 with the publish credential.
2. `build`: build, checksum, and sign every target, then store the signed set as a workflow artifact.
3. `verify-download`: run the full publication procedure against a temporary GitHub draft and an isolated R2 prefix, then clean up.
4. `publish`: publish the GitHub release, upload the versioned R2 set, and promote website downloads.
5. `verify-install`: check `go install` on Linux, macOS, and Windows.

Watch it with `gh run list --workflow release-binary.yml --branch vX.Y.Z`, then `gh run watch <id> --exit-status`. If a job fails, see [Recovery](#downloads-recovery-and-rollback).

`make release-rehearse` runs the same workflow from `main` without publishing. It is optional; use it after changing `release-binary.yml` or `scripts/release-*.sh`.

### Release Signing

CI signs each binary keylessly with `cosign sign-blob --bundle` using the workflow's GitHub OIDC identity. The release scripts and workflow reference no long-lived signing key. Each binary ships with `<binary>.sha256` and `<binary>.sigstore.json`.

- Signer identity: `https://github.com/zerotrustdata/ztd/.github/workflows/release-binary.yml@refs/tags/vX.Y.Z`
- OIDC issuer: `https://token.actions.githubusercontent.com`

For verification steps, see [Verify a release binary](../guides/getting_started.md#verify-a-release-binary).

### Dataset and benchmark publication

Every `v*` release tag also triggers `.github/workflows/release-datasets.yml` in parallel with binary publication, publishing Apache 2.0 benchmarks, built-in suites, verified publishable evaluation runs, cryptographic proofs, curated post-training datasets, and compacted Parquet rollups to the Hugging Face public storage bucket `hf://buckets/badoot/ztd-datasets`, and syncing the Apache 2.0 Hugging Face Dataset Card (`README.md` with YAML frontmatter, `LICENSE`, `NOTICE`, `latest.json`, `catalog.json`, and signed `releases/v<VERSION>/` manifests) to `https://huggingface.co/datasets/badoot/ztd-datasets`.

1. **Stage host-generated datasets, verify every pinned digest, and sync the live Dataset Card (automatic in `make release`, or standalone via `make datasets-release`):**
   On a campaign host with `HF_DATASETS_PUBLISH_TOKEN` or `HF_TOKEN` exported, running `make release` automatically detects any unstaged local verified campaigns, proofs, or curated post-training datasets (`check-freshness --fail-on-stale`), runs incremental merge-preserving `stage-local` + `verify-staging --scan-leaks`, commits and pushes `eval/datasets-release.json` to `origin/main`, watches CI, rehearses `release-datasets.yml`, and tags the release (use `SKIP_DATASET_STAGE=1` to skip auto-staging). You can also run `make datasets-release` standalone at any time on a release branch to stage locally and sync the live Dataset Card (`latest.json`), inspect unstaged deltas with `make datasets-status`, verify pinned digests with `make datasets-verify-staging` (or anonymously with `make datasets-verify-public-overlap`), repair drifted non-content-addressed digests (such as `evaluation_summary.json` or `run_summary.json` timestamp drift) with `make datasets-reconcile-staging` (or `RECONCILE_STAGING=1 make datasets-release`), skip staging with `SKIP_STAGE=1 make datasets-release`, or run `make datasets-stage-local` directly.
2. **Rehearse before tagging (automatic in `make release`, or manual via `make release-datasets-rehearse`):**
   Run `make release-datasets-rehearse` on a clean `main` checkout after changing `.github/workflows/release-datasets.yml`, `scripts/release_datasets.py`, or `eval/datasets-release.json` (if you do not run it manually, `make release` runs it automatically on `HEAD` before tagging).
3. **Tag publication (`.github/workflows/release-datasets.yml`):**
   - `validate` and `credentials`: verify tag/VERSION/revision agreement, validate `eval/datasets-release.json`, run a write/read/delete probe under `_preflight/` on `badoot/ztd-datasets`, verify read access on `badoot/ztd-datasets-staging`, and check access to the companion dataset repo `badoot/ztd-datasets`.
   - `build-and-sign`: build `ztd`, deterministically export Tier 1 benchmarks and built-in suites into `benchmarks/v<VERSION>/`, assemble `releases/v<VERSION>/checksums-sha256.txt`, `releases/v<VERSION>/ztd-datasets.json`, and `DATASET_CARD.md`, and sign the manifests keylessly with `cosign sign-blob --bundle` (signer identity: `https://github.com/zerotrustdata/ztd/.github/workflows/release-datasets.yml@refs/tags/vX.Y.Z`).
   - `verify-publish`: run `verify-staging --scan-leaks` across 100% of pinned staging and overlapping immutable public artifacts in bounded parallel batches, then rehearse streaming upload, Dataset Card validation, anonymous read-back, and cosign verification inside `_rehearsal/<run>-<attempt>/` without mutating the public dataset repo, and clean up.
   - `publish`: verify existing immutable objects byte-for-byte in bounded parallel batches (aborting fail-closed on mismatch), stream missing Tier 2–4 objects from staging in bounded parallel batches with SHA-256 and secret/path leak checks, read back newly uploaded objects, upload `releases/v<VERSION>/ztd-datasets.json` last in the version directory, atomically promote root `LICENSE`, `NOTICE`, `README.md`, `catalog.json`, and `latest.json` last, and commit the validated Apache 2.0 Dataset Card + signed release manifests to `https://huggingface.co/datasets/badoot/ztd-datasets`.
   - `verify-public`: post-publication anonymous (`token=False`, no `HF_TOKEN`) check of bucket `latest.json`, Apache 2.0 `LICENSE`, cosign OIDC signature, sample artifact SHA-256 digests, and companion dataset repo `README.md` / `LICENSE` / `latest.json`.

**Manual Dataset Card sync, recovery, and rollback.** To preview or sync the companion Dataset Card repo for an already-published bucket version (for example `v1.17.0`), run `DATASET_VERSION=1.17.0 make datasets-card-preview` or `DATASET_VERSION=1.17.0 make datasets-sync-card`. Recover a failed tag run with `gh run rerun <run-id> --failed`; already-uploaded immutable objects are verified and skipped. Roll back by pointing `latest.json` at the previous version via `uv run --script scripts/release_datasets.py promote --version <PREV_VERSION>` (and `sync-dataset-card --version <PREV_VERSION>`) without modifying or deleting any published prefix.

### Downloads, recovery, and rollback

Release files go to the `ztd-releases` R2 bucket in a fixed order:

1. **Versioned upload.** Files go to `v<VERSION>/`. Existing objects are verified, never overwritten.
2. **GitHub publish.** The draft release becomes public.
3. **Promotion.** `latest.json` (`{"version": "<VERSION>"}`) is written last.

`web/website/worker.js` serves `/v/<version>/<file>` as immutable for versions at or above `DOWNLOAD_FLOOR` in `web/website/src/releases.js` and returns `404` for older versions. Unversioned routes resolve through `latest.json` and are cached for 5 minutes.

**Recovery.** If any job in the tag run fails, fix the cause (for example, a secret) and run `gh run rerun <run-id> --failed`. Reruns pick up where the run stopped: a rerun after `build` reuses the already-signed set, and `publish` resumes partial GitHub and R2 uploads without overwriting anything. Do not move the tag or delete objects. Until promotion succeeds, unversioned downloads keep serving the previous version.

A rerun uses the code, workflow, and scripts at the tagged commit, so a failure that needs a change to any of them (for example, `build` failing on one platform) cannot be fixed by a rerun. Fix it on `main` and release the next patch version. The failed tag never published anything.

**Rollback.** Rewrite `latest.json` to the previous version. Never modify or delete a published `v<version>/` prefix.

**Secrets.** `CLOUDFLARE_ACCOUNT_API_TOKEN` and `CLOUDFLARE_ACCOUNT_ID` are repository-level secrets. Do not copy them into the `release` environment: an environment copy shadows the credential that the `credentials` job and rehearsals verify.

## Anti-patterns

- Pushing a release tag by hand instead of running `make release`.
- Bumping `VERSION` without rebuilding the Explorer embed, which leaves its "(current)" label stale.
- Rebuilding instead of rerunning failed jobs when recovering a release; a rebuild produces different signatures.
- Overwriting a published `v<version>/` prefix instead of rolling back through `latest.json`.

## Links out

- [Documentation Guide](docs.md): front matter and audit rules.
- [Testing Guide](tests.md): test tiers and suites.
- [Troubleshooting Guide](troubleshooting.md): diagnostics.
- [Host-Native Headless UX Smoke Test](../guides/ux_smoke_test.md): release smoke scenarios and evidence.
