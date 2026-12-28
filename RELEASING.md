# Release Process

This document describes the release process for zen-cleaner.

## Release Types

**A `0.x` version is an EARLY-DEVELOPMENT version, not automatically a
prerelease.** Per SemVer 2.0 §4, anything before `1.0.0` signals that the API
may still change; whether an individual `0.x` release is *published* as a
prerelease is a separate, deliberate choice made at release time.

In this repository that choice is explicit:

- A release tagged `0.1.0` (no suffix) is a normal, installable public
  release — this is what the first public release uses.
- A release tagged `0.2.0-alpha` (a SemVer pre-release suffix) is published as a
  GitHub **prerelease**, which is marked "pre-release" on the release page and
  is excluded from Artifact Hub's stable-version display.

Do not infer "prerelease" from the `0.` alone. Version `0.0.1-alpha` was an
earlier prerelease; `0.1.0` is the first installable public release.

### Stability expectations under `1.0.0`

Stated plainly so users are not surprised:

- The CRD is `v1alpha1` and **may change incompatibly** in any `0.x` release.
- `0.x` releases carry no compatibility guarantee between minor versions.
- Patch releases (`0.1.1`) are expected to be backward compatible within the
  same minor.

No HA, SOC2, or production-qualification claim is made for `0.x`.

## Release Checklist

### Before Release

- [ ] All tests pass (`make test`)
- [ ] Code is linted (`make lint`)
- [ ] Security checks pass (`make security-check`)
- [ ] Documentation is up-to-date
- [ ] CHANGELOG.md is updated with release notes
- [ ] Version numbers are updated in:
  - [ ] `deploy/helm/zen-cleaner/Chart.yaml` (`version` + `appVersion`)
  - [ ] `deploy/helm/zen-cleaner/values.yaml` (`image.tag`)
  - [ ] `README.md` install examples
  - [ ] `CHANGELOG.md`
  - [ ] `llms.txt` (`**Version:**` line — guard: `TestLLMsIndexVersionMatchesChart`)
  - [ ] `docs/ai/status.json` (`version` + `release.chart` — guard: `TestAIStatusVersionMatchesChart`)

  **`go.mod` is deliberately NOT a release-version file.** Its `go` directive
  declares the required *language/toolchain* version (currently `go 1.27.3`);
  editing it to match a release number would break builds and mean nothing.
  The binary version is stamped at build time from the git tag via the
  `VERSION` build arg (see `.github/workflows/release-image.yml`).

### CI health protocol (required for every change, 2026-10-29)

Treat CI health as part of every change — never a merge-time surprise.

**Before editing or pushing**

1. Refresh the GitHub state: open PRs, required checks, recent failed or
   cancelled runs, and the latest successful run on `main`.
2. Record the baseline commit, PR head SHAs, check conclusions, and every
   existing failure. Separate pre-existing failures from failures your
   change introduces. Never describe a failure as transient or external
   without evidence.
3. If the GitHub API or Actions is unavailable, record the exact failed
   query and context, continue independent work, and never claim checks
   are green.

**After every push**

1. Verify the run is for the EXACT pushed SHA and the expected
   event/workflow, and that every required check reached a terminal
   successful state.
2. For each failure: inspect the failed job and logs, fix the root cause in
   the owning change, push, and repeat against the new exact SHA. Do not
   leave known failures as unexplained noise.
3. If workflow events are missing (verified via the Actions runs API: no
   run for your head SHA), keep the PR open and protected, document the
   delivery gap with evidence, and retry via a fresh branch/PR (a new head
   SHA re-fires `pull_request` events). Never merge on a different
   commit's green run and never bypass protection.

**Before merging**: re-check the PR head and all required checks. After
merging: confirm the merged `main` SHA has the expected green checks.

**Before tagging or publishing**: confirm the release commit is the
intended merged-main commit, the chart version matches the tag, and
validate the FULL release workflow — both the image and the chart
publication. A failed chart job means the release is incomplete even if
the image exists.

## Creating a Release

**`main` is the only long-lived branch.** There is no permanent
`release/vX.Y.Z` branch: version-bump work happens on a short-lived branch and
is merged to `main` through a pull request, so every release point is exactly
`main`. Branches are auto-deleted after merge.

1. **Branch from `main`** and update the version files listed above, then open a
   PR. `main` is protected: the five required checks must pass and review
   conversations must be resolved before it merges.

2. **Tag the merged commit** — tagging is what publishes the image:

   ```bash
   git checkout main && git pull
   git tag -a X.Y.Z -m "Release X.Y.Z"
   git push origin X.Y.Z
   ```

   The tag push triggers `.github/workflows/release-image.yml`, which builds
   and pushes the multi-arch image and records the published digest. Tags are
   immutable: **never move or delete a published tag.** To fix a bad release,
   publish the next patch version.

3. **Create the GitHub Release** against that tag, using the CHANGELOG entry.
   Mark it a prerelease only if the tag carries a SemVer pre-release suffix.

4. **Record the digest** published by the workflow in the release notes, and
   keep it pinned in the chart/docs.

### After Release

- [ ] Verify release artifacts are available
- [ ] Update documentation if needed
- [ ] Announce release (if applicable)

## Release Notes

Release notes should include:

- **Added**: New features
- **Changed**: Changes in existing functionality
- **Deprecated**: Soon-to-be removed features
- **Removed**: Removed features
- **Fixed**: Bug fixes
- **Security**: Security fixes

See [CHANGELOG.md](CHANGELOG.md) for the format.

## Hotfixes

For critical bug fixes:

1. Create hotfix branch from the release tag
2. Apply fix
3. Create patch release (e.g., v1.0.1)
4. Merge hotfix back to main

## Semantic Versioning

This project follows [Semantic Versioning](https://semver.org/):

- **MAJOR** version for incompatible API changes
- **MINOR** version for backward-compatible functionality additions
- **PATCH** version for backward-compatible bug fixes


## Supply-chain hardening checklist (D039)

For every release, produce and attach:

1. **Checksums**: `sha256sum zen-cleaner-<ver>.tgz zen-cleaner-<ver>.txt > checksums.txt`
2. **SBOM**: `syft <image>:<tag> -o spdx-json > sbom-spdx.json` (attach to the GitHub release)
3. **Image digest**: record the immutable `sha256:` digest in the release notes; charts must reference the digest, not a mutable tag
4. **Vulnerability scan**: `trivy image --severity CRITICAL,HIGH <image>:<tag>` — attach the report; CRITICALs block the release
5. **Signing (automated since 0.1.22)**: the release workflow signs the image
   keylessly (Sigstore OIDC, identity = this repository's release workflow) and
   attests an SPDX SBOM to the image digest. Public verification:

   ```console
   cosign verify \
     --certificate-identity-regexp '^https://github\.com/zenmesh/zen-cleaner/' \
     --certificate-oidc-issuer https://token.actions.githubusercontent.com \
     ghcr.io/zenmesh/zen-cleaner@<image-digest>
   cosign download attestation ghcr.io/zenmesh/zen-cleaner@<image-digest>
   ```

6. **Provenance**: record build command + Go version + base image digest in the release notes
7. **Chart signing (automated since 0.1.30)**: the chart publication workflows
   package the chart with `helm package --sign`, push the provenance file
   beside the chart (the OCI artifact `zen-cleaner:<version>.prov`), attach
   `zen-cleaner-<version>.tgz.prov` to the release assets, and verify the
   published signature with a fresh keyring built from the committed public
   key (`helm pull --verify`) before the run reports success. Public
   verification:

   ```console
   gpg --import docs/chart-signing-public.asc
   gpg --export 19C422DFAAEC28CCFFAB80E04ABB38503623CC46 > pubring.gpg
   helm pull --verify --keyring pubring.gpg \
     oci://ghcr.io/zenmesh/charts/zen-cleaner --version <chart-version>
   ```

`latest` is a development-only tag and must never be the documented production install path.

## Public image publication (ghcr.io — the single path)

Images publish to `ghcr.io/zenmesh/zen-cleaner` from tag pushes by
`.github/workflows/release-image.yml` using the BUILT-IN `GITHUB_TOKEN`
(packages:write) — no Docker Hub or external-registry credential exists or is
needed. Publication failures fail the workflow visibly (no `continue-on-error`
login, `push: true`).

**One-time first-publish step (owner):** a package first created by
`GITHUB_TOKEN` defaults to PRIVATE. After the first tag release, set the
package visibility to public (Package settings → Visibility) so anonymous
readers can pull; anonymous pulls remain denied until then — the soft-launch
install path stays blocked without it. This applies to BOTH packages: the
image (`zenmesh/zen-cleaner`) and the chart package (`zenmesh/charts`,
first created by the 0.1.2 chart publish) — anonymous `helm pull` /
`helm upgrade --install oci://...` stays denied until the chart package is
public too.

**Digest law:** record the immutable digest in the release notes and pin it in
the README/chart instructions; tags never move (the old `build-multiarch`
hardcoded `0.0.1-alpha` on main pushes — removed).

## Chart signing (automated since 0.1.30)

Every published chart version is PGP-signed at packaging time. The signing
steps in `.github/workflows/publish-chart.yml` and
`.github/workflows/release-image.yml` are load-bearing: removing them publishes
unsigned charts and the Artifact Hub listing loses its signed badge.

**Configuration (what makes it work):**

- GitHub Actions secrets: `SIGNING_KEY` (the armored private key) and
  `SIGNING_PASSPHRASE`. Both must exist before a chart publish; a missing
  secret fails the workflow at the import step.
- The signing key: RSA 4096 sign-only, uid `Zen Mesh Chart Signing <zen@zen-mesh.io>`,
  fingerprint `19C422DFAAEC28CCFFAB80E04ABB38503623CC46`. The public half is
  committed at `docs/chart-signing-public.asc`, published on
  keyserver.ubuntu.com and at https://www.zen-mesh.io/chart-signing-public.asc;
  Chart.yaml's `artifacthub.io/signKey` annotation points Artifact Hub at it.
- The private half is held outside CI in encrypted custody (a zen-lock
  AGE-sealed artifact held by the maintainers). It is never committed, never
  printed, and never appears in logs.
- helm must be >= 3.18 (the workflows pin v3.20.0): the OCI provenance upload
  rides `helm push`, and `helm pull --verify` fetches the `.prov` on pull.

**Mechanics the workflows depend on (do not "simplify" these):**

- helm's provenance loader reads a BINARY legacy keyring — the import step
  runs `gpg --export-secret-keys <fingerprint> > secring.gpg` after the import;
  the armored export and the gpg keybox both fail with "private key not found".
- `helm package --key` matches against uid strings (contains-match) — the
  workflows pass `--key "zen@zen-mesh.io"`, not a hex id or fingerprint.
- The passphrase reaches helm only through a 0600 temp file deleted before the
  step returns — never argv, never an env exposed to child processes.

**Key rotation:** generate the successor, update both `artifacthub.io/signKey`
annotations and both repos' `docs/chart-signing-public.asc`, push the new
public key to keyserver.ubuntu.com and the website, rotate the repo secrets,
re-seal the custody artifact, and cut a new chart version. Old chart versions
remain verifiable with the old key only if the old public key stays reachable
(the keyserver retains it; keyservers do not delete).

Full verification instructions for operators: `docs/security/chart-signing.md`.
