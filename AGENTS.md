# zen-cleaner — AI agent context

The only OSS product in the Zen Mesh fleet (Apache-2.0, public). A
Kubernetes cleanup controller: declarative `ZenCleanerPolicy` CRDs drive
TTL-based deletion through reconciliation — that is the ONLY mutation
path. Everything else about this repository is read-only.

## The two laws that outrank convenience

1. **Read-only operator surfaces.** No CLI verb, MCP tool, or API route
   may delete, patch, apply, schedule, or mutate. The CLI's only write is
   a local file the user redirects. Scan and the MCP server list
   ConfigMaps/Secrets metadata-only: their VALUES are never received,
   not merely not printed. Deletion stays k8s-native via the CRD.
2. **The advanced product boundary.** Scheduling/recurring scans, fleet
   aggregation, costing, notifications, approval workflows, and
   remediation orchestration belong to a SEPARATE product. Never add
   them here, not even as "small extras" — if an implementation seems to
   need one, stop and report. (Do not name that vocabulary in code or
   comments; the private-scope guard refuses it.)

## Build, test, verify

```bash
go build ./...
go vet ./...
gofmt -l .            # must be empty
go test -race ./...
go run ./cmd/zen-cleaner qualify --in-process   # the deterministic battery, exit 0
```

The repo guards (test/repo) pin the fleet laws: the exported-API
baseline (`ZEN_CLEANER_API_BASELINE_UPDATE=1` to refresh, then review the
diff), the first-party package allowlist, the private-vocabulary scan,
and the ops-registry sync (`ZEN_CLEANER_OPS_REGISTRY_DOC_UPDATE=1`
regenerates docs/architecture/operation-registry.json — commit it with
the registry change; the registry-update-on-touch law applies).

## Surfaces

- Controller: the reconciler (headless, in-cluster; the CRD is the API).
- CLI: the zen grammar front door (`zen cleaner <resource> <verb>`) — a
  pre-parser over the flag flow; the flags are the single implementation.
  Process verbs: `scan`, `mcp serve`. Exit codes: 0 ok · 1 failure ·
  2 usage · 3 remote non-2xx.
- MCP: `zen-cleaner mcp serve` — stdio only, exactly three read-only
  tools (scan / explain_candidate / emit_policy). No HTTP listener.

## Releases

Tag-gated workflow (see RELEASING.md): version files move TOGETHER —
Chart.yaml version+appVersion, values.yaml tag, README install, llms.txt
`**Version:**`, docs/ai/status.json version+release.chart. Tags are
immutable; fixes ship as the next patch. Public text (README, llms.txt,
chart annotations) passes an IP term review before it lands — say what
the product does, never how the internals work, and never reference
internal workspace paths in public text.

## The naming law — prefix on surfaces, underscore only in the filename

Anything that lands on PATH or in kubectl's plugin namespace carries the
full prefix: `zen-cleaner`, `zen-meerkat`, and the same shape for future
products. The short token (`zen cleaner scan`) belongs ONLY inside the
`zen` dispatcher's grammar.

Kubectl plugin filenames use the underscore — `kubectl-zen_cleaner` is
the correct and required `bin:` name (the archive file, the krew
manifest's `bin:` field, and the plugin's on-disk filename all keep it).
Kubectl maps underscores in plugin filenames to dashes in invocation, so
the user-facing invocation is ALWAYS written `kubectl zen-cleaner scan`
— never `kubectl zen_cleaner`. Documentation, help texts, and examples
teach the dashed invocation; the underscore appears only where the
literal filename is meant. Metric names (`zen_cleaner_*`) follow the
Prometheus naming law (underscores are mandatory there) and are part of
the published metric API — renaming them is a breaking change.

Do not "fix" the underscore filename in a future sweep — this law is
the record of why it is correct.

## No internal process language on public surfaces

This repository is public; internal process vocabulary never appears in
code comments, YAML comments, docs, READMEs, runbooks, or workflow
comments. Every artifact carries RATIONALE, not attribution:

- No names of maintainers, reviewers, or anyone from the wider internal
  workspace; no "owner decision", "per the ticket", "tranche", "lane",
  "stop rule", "report-back", or references to internal coordination
  documents or directories (design docs, workspace scripts).
- Replace WHO decided with WHY it is the way it is: "(X, someone's
  decision)" becomes the reason X is the default — the constraint it
  satisfies, the failure it prevents, the incident it learned from.
- History stays in git history and the CHANGELOG's factual release
  records; governance files (MAINTAINERS and similar) are where a name
  legitimately belongs.
- Every new comment/doc passes the same test before it lands: could a
  first-time external reader understand it with zero internal context?
  If not, rewrite it until they can.

## Public demo recordings — the standard

Every public demo GIF follows the zen-cleaner GIF:

- **An anonymous prompt**: a bare `$` in every frame — no user, host,
  or working directory from the recording host.
- **The one-command path, no plumbing**: the demo shows the command a
  user would run — no port-forwards, no `--server` overrides, no
  localhost endpoints, no setup plumbing on screen. If the feature
  needs an endpoint, the demo proves the path that works without one.
- **The shared closing card**: `scripts/demo-endcard.py` renders it —
  the same layout, the enso logo treatment, the tagline line, and
  zen-mesh.io in every product; only the name, the logo asset, and the
  install line differ.
- **Real data only**: real clusters, real feeds, live outputs. Any cut
  (setup, long waits) is disclosed in the caption. A demo that shows
  port-forwards or personal hostnames does not ship.

## Chart signing — the release-critical configuration

The chart publication is PGP-signed (automated; the steps live in the
release/chart workflows and are load-bearing — removing them publishes
unsigned charts and drops the Artifact Hub signed badge):

- **Secrets**: `SIGNING_KEY` (armored private key) + `SIGNING_PASSPHRASE`.
  A missing secret fails the workflow at the import step — it is never a
  reason to skip signing.
- **The key**: RSA 4096 sign-only, uid `Zen Mesh Chart Signing <zen@zen-mesh.io>`,
  fingerprint `19C422DFAAEC28CCFFAB80E04ABB38503623CC46` (fleet-wide — the
  same key signs the sibling OSS chart). Public half: committed
  `docs/chart-signing-public.asc`, keyserver.ubuntu.com, and
  https://www.zen-mesh.io/chart-signing-public.asc. The private half lives
  in encrypted custody outside CI — never commit it, never print it.
- **The gotchas** (they fail confusingly when "simplified"): helm reads a
  BINARY legacy keyring (`gpg --export-secret-keys` — not the armored
  export, not the keybox); `helm package --key` matches uid strings, not
  hex ids; helm must be >= 3.18 for the OCI provenance push.
- **Verify a release**: `helm pull --verify` per
  `docs/security/chart-signing.md`; the workflows already gate on it.
- Full mechanics and the rotation procedure: RELEASING.md "Chart signing".
