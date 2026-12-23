# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.1.29] — 2026-12-23

### Added

- **CEL expiry predicate — the fifth TTL mode** (#151, #152): `ttl.cel` is a boolean expiry predicate evaluated per matched resource (TRUE collects, FALSE keeps, an evaluation error KEEPS + reports `cel_eval_error` — fail closed). Mutually exclusive with the other TTL options; compiled and type-checked at policy validation (boolean-only output — a broken predicate rejects the policy before it runs); evaluated under a cost limit (the contract default 1,000,000 — a trip keeps the resource); runs only on resources the policy already matched (selectors and conditions apply first — a predicate can never widen what a policy considers for deletion). The grammar: `resource` (the matched resource as a dynamic map) + `now` (the evaluation timestamp); dynamic-map values are typed `dyn` — builtin conversions need the explicit cast (`timestamp(string(...))`). The explainability evidence (the verdict, the cost, the duration, the expression+contract hashes) surfaces in the dry-run logs per candidate.

- **The CEL contract + the drift guard**: the contract (the grammar, the verdict rules, the cost law) is declared in code with its sha256 hash — the same contract the fleet SDK's `celexpiry` capability declares; the implementations are intentionally duplicated (OSS vs the private SDK) and the hash makes the drift known. The conformance cases (the fixed expression→verdict table) mirror the SDK side.

### Upgrade note

- **The CRD changed** (`ttl.cel`): `helm upgrade` does NOT upgrade CRDs from `crds/` — apply the new CRD explicitly:
  `kubectl apply -f https://github.com/zenmesh/zen-cleaner/releases/download/0.1.29/zen-cleaner.yaml` (the full manifest ships with the release), or apply the chart's `crds/` directory first. Policies with `ttl.cel` fail closed (never run) on a controller/CRD without the mode.

## [0.1.28] — 2026-12-18

### Added

- **MCP surface for AI agents** (#137): `zen-cleaner mcp serve` (stdio) exposes exactly three read-only tools — `scan`, `explain_candidate`, `emit_policy`. No write path exists in the server (pinned by a source-contract test); emitted policies are always dry-run; ConfigMaps and Secrets are listed metadata-only so their values are never received; unlistable namespaces are honest `skipped` entries; every tool call is bounded server-side (timeout, namespace cap, object cap, result cap). See the README's MCP section.

### Fixed

- The `zen cleaner entitlements get` grammar route refused loudly instead of silently starting the controller: the entitlement posture is not part of the standalone OSS binary (the flag was not carried into the standalone restore; the README line and the registry binding were corrected — no quota/metering language on the public surfaces).

## [0.1.27] — 2026-12-17

### Fixed

- **CLI artifact naming** (#135): the release workflow's `cli` job declared only `chart` in `needs`, and GitHub Actions does not expose transitive needs' outputs — `needs.image.outputs.version` was empty, so the 0.1.26 CLI archives shipped misnamed (`zen-cleaner--<os>-<arch>.tar.gz`) and the attached krew manifest carried an invalid empty version. With `image` in `needs` the version resolves; 0.1.27 ships the correctly named set. The 0.1.26 chart, image, signing and attestation were never affected (that job resolves its version correctly). The broken `zen-cleaner.yaml` asset was removed from the 0.1.26 release (superseded by this set).

## [0.1.26] — 2026-12-17

### Added

- **Read-only cluster scan** — `zen cleaner scan` (also standalone `zen-cleaner scan` and the krew `kubectl zen_cleaner scan`; the same binary, argv[0]-agnostic). Six recipes (completed-jobs, failed-jobs, dead-pods, empty-replicasets, unreferenced-configmaps, unreferenced-secrets) grade candidates, honor the `zen-cleaner.zen-mesh.io/exclude` label, report owners instead of posing orphans, and turn unlistable namespaces into honest `skipped` entries. ConfigMaps and Secrets are listed **metadata-only** — their values are never received. (#133)
- **Policy generation from the scan** — `--emit-policy` writes dryRun-only `ZenCleanerPolicy` YAML tailored to what exists (one per kind+namespace; selectors only where they capture exactly the reported candidates, otherwise the commented review template), and `--emit-helm-values` writes the matching chart allowlists. Emitted documents are byte-identical for the same cluster state. (#133)
- **Operator CLI distribution** — releases now ship the `zen-cleaner` binary for linux/darwin/windows on amd64/arm64 (checksums + LICENSE in every archive), installable standalone, through the [zen](https://github.com/zenmesh/zen-cli) dispatcher, or as the krew plugin `kubectl zen_cleaner` (manifest attached to the release; the krew-index submission is a separate decision). (#133)

### Fixed

- The repository CI check scripts (`scripts/ci`) computed the repo root inconsistently and failed on any normal clone. (#133)

## [0.1.25] — 2026-12-14

### Security
- **Toolchain to go1.27.5**: fixes 6 standard-library advisories live in the
  released image — GO-2026-7037/7049/7051/7052 (net/http + http2),
  GO-2026-7039 (mime/multipart), GO-2026-7038 (encoding/json); all
  "Fixed in go1.27.5". The builder image pins golang:1.27.5-alpine (digest
  verified: Alpine + /sbin/apk) so the released binary carries the fixes.
- **govulncheck pinned as a Go tool directive** (x/vuln v1.11.0 in go.mod):
  the analyzer version updates with the module toolchain instead of the
  workflow's drifting install pin (v1.8.0 could not analyze go1.27 packages
  — the Go Vulnerability Check had been failing on every commit and PR).

### Dependencies
- k8s.io api/apimachinery/client-go v0.37.4; golang.org/x/mod v0.44.0,
  x/text v0.45.0 (the consolidated Dependabot bumps, #118-#122 via #124).
- docker/login-action v4.8.0 (#117).

## [0.1.23] — 2026-12-09

### Fixed

- **Release workflow self-verification** (#114): the keyless-signature verify step's identity regexp was over-escaped (`\\.` in a YAML single-quoted scalar), so the 0.1.22 release's own verification rejected the valid signature it had just created and the release failed — the 0.1.22 tag published a **signed image only**. The regexp fix worked (0.1.23's image job signed **and** verified green), but the chart job then failed at the SBOM attestation (registry auth — see [0.1.24]); 0.1.23 is likewise an image-only tag.

## [0.1.22] — 2026-12-09

### Added

- **Keyless image signing** (#109): the release workflow signs the published image with cosign (Sigstore OIDC; certificate identity constrained to this repository's workflows). The 0.1.22 image signature is valid in GHCR (verifiable with the command in [RELEASING.md](RELEASING.md)); the release itself was incomplete — see [0.1.23].
- **Artifact Hub-indexable chart annotations**: the chart's `artifacthub.io/changes` description strings are quoted so chart versions parse on Artifact Hub (versions through 0.1.21 carried unquoted strings and are not indexed there).
- **SPDX SBOM generation + attestation** (#109): wired into the release pipeline as release gates (first exercised end-to-end by 0.1.23).

### Changed

- Security documentation corrected (#111): the artifacts table states the actual publish target (GHCR — the pipeline is GHCR-only) and the exact signing/SBOM scope.

## [0.1.21] — 2026-12-05

## [0.1.21] — 2026-12-05

### Dependencies

- **k8s.io/client-go v0.37.2 → v0.37.3** (#99), with k8s.io/api and k8s.io/apimachinery at v0.37.3.
- **sigs.k8s.io/controller-runtime v0.25.2 → v0.25.3** (#95).
- **golang.org/x/text v0.43.0 → v0.44.0** (#93) and **golang.org/x/mod v0.42.0 → v0.43.0** (#92).
- Builder image digest refreshed to the current `golang:1.27.4-alpine3.24` pin (#96) — same variant, current digest.

No behavior changes in this release; it packages the accumulated dependency refreshes since 0.1.20.

## [0.1.20] — 2026-11-11

### Fixed (deletion safety — upgrade before enabling deletes)

- **Atomic UID + resourceVersion deletion preconditions** (#76): every controller-issued DELETE binds the exact UID and resourceVersion observed at policy evaluation and the policy is re-evaluated at delete time. A resource replaced or recreated between evaluation and deletion is no longer deleted: the API server rejects the stale-precondition delete (409 Conflict) and the controller records a typed outcome instead of proceeding.
- **Caller preconditions preserved; truthful accounting** (#77): caller-supplied delete preconditions and propagation/grace settings are kept rather than overwritten, and deletion outcomes (deleted / not found / precondition conflict / refused) are accounted truthfully — absence is no longer reported as success.
- **Uncached policy-freshness check before DELETE** (#78): the policy is re-read uncached immediately before any delete, so a policy edited or disabled earlier refuses the deletion. Honest limit: the re-read and the DELETE are separate operations — a policy change landing in the instant between them is caught by the next reconcile cycle (target-object UID/resourceVersion preconditions are atomic and API-enforced).
- **REAL API-server validation suite** (#78): a controller-runtime envtest suite (real kube-apiserver + etcd, no shared cluster) proves the 409 conflict semantics end to end — 7/7 scenarios including replace-race, stale resourceVersion and UID-mismatch refusals, zero unsafe deletes. CI runs hermetically WITHOUT envtest binaries: this suite SKIPS in CI (a named skip, not a PASS). Run it locally with `setup-envtest` (see `test/apiserver/`).

### Upgrade notes (0.1.19 -> 0.1.20)

- **CRD updated**: `labelSelector.matchExpressions.operator` is now constrained to the standard Kubernetes set (`In`, `NotIn`, `Exists`, `DoesNotExist`) — matching the controller's existing validation. Helm does NOT upgrade CRDs from a chart's `crds/` directory automatically; apply it explicitly before upgrading:
  `kubectl apply -f https://raw.githubusercontent.com/zenmesh/zen-cleaner/0.1.20/deploy/crds/cleaner.zen-mesh.io_zencleanerpolicies.yaml`
- Stored policies using operators outside that set keep running but are denied fail-closed, and new writes with such operators are rejected by the API server. Re-validate every policy in `dryRun: true` after upgrading before enabling deletion.
- **0.1.19 advisory**: release 0.1.19 predates all of the deletion-safety fixes above. Users running 0.1.19 (or earlier) should keep `dryRun: true` and upgrade to 0.1.20 before enabling deletion.

## [0.1.19] — 2026-10-31

### Fixed
- Root cause of the chart-job failures since 0.1.16: the registry token scope carried the registry host (`scope=repository:ghcr.io/<ns>/<name>`). GHCR minted a Bearer for a nonexistent resource — session POST tolerated it, the finalizing blob PUT answered `404 BLOB_UPLOAD_UNKNOWN`. 0.1.18's changelog called this transient; that attribution was wrong. Isolated by dispatch probes (runs 41144637095, 41148521050): the release script failed in the probe context while the identical request shape with a host-free scope PUT 201 in the same runner seconds later. The scope is now the repo path only, with a battery contract (`token scope must be repository:<path>:push,pull`) and a mutation check. Controller binary unchanged since 0.1.6.

## [0.1.18] — 2026-10-30

### Fixed
- Completes 0.1.17's release chain: 0.1.17's chart job hit `BLOB_UPLOAD_UNKNOWN` on the first finalizing blob PUT (a session GHCR itself had just issued 202 for). A dispatch-only probe (run 41144637095) re-exercised the identical POST->PUT shape against the same repository in CI: token 200, POST 202, PUT 201 — the metadata artifact is proven and present. The 0.1.17 failure is recorded as registry-side, not a request-shape defect. This release re-runs the canonical chain end-to-end.

## [0.1.17] — 2026-10-30

### Fixed
- Completes 0.1.16's release chain: the Artifact Hub metadata artifact push opened two registry blob-upload sessions and finalized the same blob twice; GHCR consumes the session on the first PUT and answers 404 on the second (0.1.16's chart job failed after the OCI chart push). The script now opens one session and PUTs once (the manifest legally references the single blob as both config and layer), and the behavioral battery enforces GHCR's single-use session semantics.

## [0.1.16] — 2026-10-30

### Fixed
- Completes 0.1.15's release chain: the Artifact Hub metadata artifact push carried an unsupported keyword in the registry-API script (0.1.15's chart job failed after the OCI chart push). Fixed; version files to 0.1.16. Controller binary unchanged from 0.1.6 through 0.1.15 (release-infra and docs only since).

## [0.1.15] — 2026-10-30

### Fixed
- The Artifact Hub metadata artifact push exchanges the workflow credential for a repository-scoped GHCR bearer before the blob uploads (Basic actor:token alone is rejected with 401 on blob POST). 0.1.14's chart job failed at this push; the controller binary is unchanged from 0.1.14.

### Added
- `networkPolicy.egressCidr` (default `0.0.0.0/0`, unchanged behavior) and the retained structured-log event sink release with this version; both landed on main after 0.1.14.

## [0.1.14] — 2026-10-30

### Added
- The release chart job now publishes the Artifact Hub repository-metadata OCI artifact (tag `artifacthub.io`, config media type `application/vnd.cncf.artifacthub.config.v1+yaml`, content = `docs/artifacthub-repo.yml` with repository ID `b1179c76…`) via a deterministic registry-API push.

### Fixed
- Tag 0.1.12 was burned: created before the version files were bumped (validator refused the chart/tag mismatch; no artifacts). Version-file discipline: the version bump now precedes tagging.

## [0.1.11] — 2026-10-30

### Fixed
- Release chart job: the Artifact Hub metadata artifact push uses the correct config path and runs after the metadata file lands (0.1.9's chart job failed on the relative path). Tag 0.1.10 was burned (tagged before the version bump — validator refused, no artifacts).

## [0.1.9] — 2026-10-30

### Fixed
- Release-workflow chart job: the AH metadata artifact push now runs after the metadata file lands and uses the correct artifact CONFIG media type. (Tag 0.1.8 was created with mismatched chart metadata and produced no artifacts — version burned per the immutable-tag policy; 0.1.7's OCI chart artifact exists but has no GitHub release.)

## [0.1.7] — 2026-10-29

### Added
- Artifact Hub repository-metadata artifact (tag `artifacthub.io`, config media type `application/vnd.cncf.artifacthub.config.v1+yaml`) published alongside every chart, keeping the registered repository's metadata (ID `b1179c76…`, verified-publisher claim) aligned automatically.

## [0.1.6] — 2026-10-29

### Fixed
- Startup Lease-NotFound no longer emits a false `APIUnreachable` event pair: the first lease GET on a fresh cluster returns NotFound (the object simply does not exist yet) and the reachability observer classified any error as unreachable. API-response errors (NotFound/401/403/conflict/...) now classify as reachable — only transport failures mean unreachable — with a regression test at the lock observer.

## [0.1.5] — 2026-10-29

### Added
- The structured-logging event sink is retained on the broadcaster: every Kubernetes event (including `APIUnreachable`) is mirrored to the controller's structured log, so failure evidence remains visible in `kubectl logs` while the API event sink cannot deliver — the exact condition NetworkPolicy-enforced egress rejection produces.
- `networkPolicy.egressCidr` (default `0.0.0.0/0`, unchanged behavior): narrow the 443/6443 API allowance to the cluster node/pod network for a tighter posture on clusters with known address ranges.

## [0.1.4] — 2026-10-29

### Fixed
- **Default egress NetworkPolicy now permits the Kubernetes API path under enforcement on k3s.** The embedded kube-router policy engine matches egress rules against the POST-DNAT endpoint tuple, so an API dial (ClusterIP:443) arrives at the policy chain as endpoint:6443 and a 443-only rule denied it — the controller stayed leaderless while the pod reported Ready (0.1.2/0.1.3 under enforcement). The rule now allows TCP/443 and TCP/6443 to any destination; enforcement of non-listed ports was re-verified unchanged by probe matrix on k3s v1.37.0 and v1.35.5.
- `APIUnreachable` pod events fire without requiring `POD_NAME` to be projected (HOSTNAME fallback).

## [0.1.3] — 2026-10-29

### Added
- API-reachability observation on the leader-election lock: unreachable states surface as `APIUnreachable` Warning events on the pod, a `zen_cleaner_api_reachable` metric, `/leaderz` detail, and a NOT-Ready `/readyz`. Follower (standby) status is never conflated with failure — a reachable standby stays Ready per the §11-§12 health law.

### Fixed
- The readiness probe now targets `/readyz` (the leadership-aware readiness law). 0.1.2 probed `/healthz` — the always-OK process-level liveness endpoint — which left pods reporting Ready while unable to reach the Kubernetes API (observed under egress NetworkPolicy enforcement on k3s; see the supported-environments note in README).

## [0.1.2] — 2026-10-20

### Fixed
- Stable plain-version tags trigger the release workflow; release versions must match chart metadata.
- Chart publication uses the GitHub Container Registry and the repository's built-in Actions token.
- Builder toolchain bumped to Go 1.27.3 (`golang:1.27.3-alpine`, digest-pinned after re-verifying the Alpine base), carrying the GO-2026-6809 `crypto/x509` fix; the `go.mod` language version is raised to match, so CI and the shipped image build on the fixed toolchain.

### Added
- OCI Helm chart and release tarball/checksum, pinned to the exact published multi-architecture image digest.

### Changed
- Includes dependency updates merged after the 0.1.1 image release and the corrected README video links.

## [0.1.0] — 2026-10-18

First installable public release. Per SemVer §4 this is an early-development
(0.x) release: the CRD is `v1alpha1` and may still change incompatibly. See
RELEASING.md for the honest compatibility expectations.

### Added
- `main` branch protection: pull request required, five required checks
  (Lint, Test, Build, Go Vulnerability Check, Standalone OSS — credential-free
  build + private-dependency guards), resolved review conversations, no force
  pushes, no branch deletion — enforced for administrators too.
- Automatic deletion of merged PR branches; `main` is the only long-lived
  branch.
- Helm chart metadata for Artifact Hub (home/sources/maintainers/keywords,
  license, changes and links annotations) and truthful chart docs.

### Changed
- Builder image updated to a newer pinned golang digest (go 1.27.2), keeping
  the build reproducible and current with upstream security fixes.
- Chart `image.tag` default, README install examples and the evidence table
  reconciled to the released version.

### Fixed
- Documentation defects: `docs/evidence/README.md` claimed a packaged
  `docs/zen-cleaner-0.0.1-alpha.tgz` chart archive that has never existed, and
  listed the image as `zenmesh/zen-cleaner` rather than the real
  `ghcr.io/zenmesh/zen-cleaner`. Missing-evidence rows were overstated as
  failures rather than honestly marked as not yet produced.
- RELEASING.md corrected: `0.x` is early development and not automatically a
  prerelease; the obsolete permanent `release/vX.Y.Z` branch procedure was
  removed; the incorrect instruction to update `go.mod` with the release
  version was replaced with the truth (go.mod declares the toolchain; the
  binary version is stamped from the git tag).

## [Unreleased]

- Declarative `ZenCleanerPolicy` CRD (cleaner.zen-mesh.io/v1alpha1) with TTL modes
  (fixed, field-based, mapped, relative), label/field/annotation/phase conditions,
  dry-run, per-policy rate limiting and batching.
- Controller with leader election, Prometheus metrics, Kubernetes events, and
  validating/mutating admission webhooks.
