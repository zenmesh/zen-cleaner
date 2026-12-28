<p align="center"><img src="docs/assets/zen-cleaner-logo.png" alt="Zen Cleaner logo" width="90"></p>

# Zen Cleaner

[![Release](https://img.shields.io/github/v/release/zenmesh/zen-cleaner)](https://github.com/zenmesh/zen-cleaner/releases/latest)
[![Signed images](https://img.shields.io/badge/images-cosign%20signed%20%28keyless%29-3D58A6)](docs/security/supply-chain.md)
[![Signed chart](https://img.shields.io/badge/chart-PGP%20provenance%20signed-3D58A6)](docs/security/chart-signing.md)
[![CI](https://github.com/zenmesh/zen-cleaner/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/zenmesh/zen-cleaner/actions/workflows/ci.yml?query=branch%3Amain)
[![License](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](https://opensource.org/licenses/Apache-2.0)
[![Go Version](https://img.shields.io/github/go-mod/go-version/zenmesh/zen-cleaner)](go.mod)
[![Kubernetes](https://img.shields.io/badge/Kubernetes-1.34%2B-326CE5?logo=kubernetes&logoColor=white)](docs/compatibility/kubernetes.md)
[![OCI chart](https://img.shields.io/badge/OCI%20chart-ghcr.io%2Fzenmesh%2Fcharts-277A9B?logo=helm)](https://github.com/zenmesh/zen-cleaner/pkgs/container/charts%2Fzen-cleaner)

Kubernetes gives built-in TTL cleanup to **Jobs only**. For ConfigMaps, Secrets,
Pods, ReplicaSets, CRDs and everything else you write bespoke controllers — or
let clutter accumulate. **zen-cleaner** closes that gap with plain YAML policies:
declare a TTL and a selector, and a small controller deletes matching objects
when they expire. **Dry-run first**, rate-limited, observable via Kubernetes
events and Prometheus metrics. **Independent Apache-2.0 OSS** — it does not
require Zen Mesh (or any hosted service).

**60-second overview** ([1:16](https://www.youtube.com/shorts/i4I0RDWZnFw)) ·
**Longer walkthrough** ([6:35](https://www.youtube.com/watch?v=7MgDgQ53zeU))

![Zen Cleaner demo — real screen recording: a ZenCleanerPolicy is applied in dry-run, candidates are reported, deletion is enabled, and the two expired temp ConfigMaps disappear while the keeper object and kube-system stay untouched](docs/assets/zen-cleaner-demo.gif)
*Real screen recording (~18s demonstration + 3s end card, with the reconcile wait cut): disposable cluster,
published `0.1.21` chart and image, typed commands with live outputs — the expired temp
ConfigMaps are removed and everything else survives.*

## Operator CLI (the zen grammar)

The controller runs headless in-cluster; the operator verbs ride the **zen**
unified CLI grammar (kubectl-aligned verbs; `zen` is the dispatcher — any
`zen-<product>` binary on PATH participates):

```bash
zen cleaner health get         # the process-local posture (version/commit/uptime)
zen cleaner config validate    # validate the example/policy configs (delegates to validate-examples)
```

The verbs are also available directly as the binary flag
(`-health-summary`) and via `validate-examples`. Deletion itself is
**k8s-native by design**: the Cleanup CRD reconciliation is the only
mutation path — there is no REST/CLI deletion verb. The read-only
surfaces an AI agent can operate are `scan` and the MCP server below.

## Scan — see what would be cleaned, before installing anything

`scan` is a **read-only policy generator with a report attached**: it lists
what a `ZenCleanerPolicy` could enforce in YOUR cluster and can emit
dryRun-only policy YAML tailored to what actually exists. It is explicitly
not an orphan-finder — zen-cleaner enforces expiry, scan creates demand for
the controller. One binary, three invocations, identical behavior:

```bash
zen cleaner scan ...            # via the zen dispatcher
zen-cleaner scan ...            # standalone — no zen, no controller, nothing installed
kubectl zen-cleaner scan ...    # the krew-installed plugin (same binary)
```

60-second tour against a real cluster (your kubeconfig, your identity):

```console
$ zen-cleaner scan -n clutter --older-than 45s

NAMESPACE      KIND        NAME                                       AGE      RECIPE                   GRADE     REASON
clutter        ConfigMap   cm-brand-new                               12m      unreferenced-configmaps  review    no reference found in Pod (references can exist outside Pod — verify before applying)
clutter        Job         brand-new-job                              12m      completed-jobs           candidate terminal completed Job, older than the TTL
clutter        Pod         brand-new-dead                             12m      dead-pods                candidate terminal pod: Succeeded, older than the TTL
clutter        ReplicaSet  bare-empty                                 14m      empty-replicasets        candidate 0 desired / 0 ready, older than the TTL
clutter        Secret      sec-unref                                  14m      unreferenced-secrets     review    no reference found in Pod, Ingress TLS, ServiceAccount (references can exist outside Pod, Ingress TLS, ServiceAccount — verify before applying)

excluded (3) — protected, never candidates:
  clutter ConfigMap/kube-root-ca.crt: kube-root-ca.crt is cluster-managed (recreated by the control plane)
  clutter Pod/excluded-old: exclude label (zen-cleaner.zen-mesh.io/exclude=true)
  clutter Secret/sa-token: ServiceAccount token (cluster-managed lifecycle)

summary: 19 candidate(s) [completed-jobs=4, dead-pods=9, empty-replicasets=1, unreferenced-configmaps=3, unreferenced-secrets=2], 3 excluded, 0 skipped probes, 28 object(s) scanned in 1 namespace(s)
```

Then generate the matching dry-run policies and the chart values:

```bash
zen-cleaner scan -n default --older-than 168h --emit-policy --emit-helm-values > generated.yaml
kubectl apply -f generated.yaml     # everything ships dryRun: true — the controller reports matches, deletes nothing
```

What the guarantees are:

- **Read-only, always.** Scan never deletes or patches; its only write is a
  local file you redirect. Deletion stays k8s-native via policy
  reconciliation.
- **Secret values are never received.** ConfigMaps and Secrets are listed
  metadata-only — the values never cross the wire, not merely not printed.
- **Honest partial results.** A namespace or kind your identity cannot list
  appears under `skipped: no permission`. Absence of data is not zero.
- **Protections respected.** The `zen-cleaner.zen-mesh.io/exclude: "true"`
  label always protects an object (counted separately as excluded); owned
  objects report their owner instead of posing as orphans.
- **No verdict drift.** The age law scan applies is the same
  `secondsAfterCreation` semantics the controller enforces; emitted
  policies ship `dryRun: true` always.
- **Exit codes:** `0` ok · `1` failure (opt-in `--fail-on-candidates`) ·
  `2` usage · `3` remote non-2xx. Finding candidates is success.

For AI agents: scan is a read-only observation tool — no interactive
prompts, structured errors, deterministic JSON (`-o json`, schema
`zen-cleaner.scan/v1`), and byte-identical emitted YAML for the same
cluster state. Read the report, emit with `--emit-policy`, apply with
`kubectl`, and leave every `dryRun` flip to a human.

## MCP — the scan surface for AI agents

`zen-cleaner mcp serve` exposes the scan to an AI agent over the MCP
stdio transport — exactly three read-only tools, nothing else:

| Tool | What it answers |
|------|-----------------|
| `scan` | the read-only cluster scan (the `zen-cleaner.scan/v1` JSON; ConfigMaps and Secrets listed metadata-only — their values are never received) |
| `explain_candidate` | why one object grades the way it does: exclusion status, owner, age vs the TTL, terminal state, the reference checks and their limits |
| `emit_policy` | dryRun-only `ZenCleanerPolicy` YAML as text (one per kind+namespace; selectors never broader than the scan). `dryRun: true` is unconditional — no input removes it, and the tool never applies anything. |

**Read-only, always**: there is no delete/patch/apply path in this
server; the agent's authority is exactly the operator's RBAC — the
server adds no privilege of its own. Errors are machine-readable (code +
message), never interactive; unlistable namespaces are honest
`skipped` entries, never a clean-looking result; every tool call is
bounded server-side (timeout, namespace cap, object cap, result cap).

Configure a generic MCP client:

```json
{
  "mcpServers": {
    "zen-cleaner": {
      "command": "zen-cleaner",
      "args": ["mcp", "serve"]
    }
  }
}
```

To act on a scan, commit the emitted policy to your GitOps repo and let
Argo CD/Flux apply it after review — writes flow through GitOps like
every other cluster change.

Scan is facts; deletion is policy (the CRD reconciliation); scheduling,
fleet aggregation, costing, notifications, approvals, and remediation
orchestration belong to other products — this server carries none of
them. A read-write MCP is explicitly not planned without proper auth.

## Verify this release

One command, anonymously — no account, no clone:

```bash
scripts/verify-release.sh 0.1.29           # human-readable summary
scripts/verify-release.sh 0.1.29 --json    # machine-readable (per-check pass/fail)
```

The released artifacts prove themselves: archive hashes against
`checksums.txt`, the chart archive against its published sha256, the
image digest the tag resolves to against the digest pinned in the
release notes, the keyless signature (identity constrained to this
repository's release workflow), the SPDX SBOM attestation bound to the
image digest, and the source commit the release was built from.

Exit 0 only when every check passed. A missing tool (cosign, for
example) is reported as PARTIAL with the skipped checks named — absence
of a check is never a pass.

## Quick start

**1. Install** — the released chart pins the released image by digest. This
first command already authorizes ConfigMap cleanup in `default` (the example
policy below targets ConfigMaps; Jobs are the other default-validated kind):

```bash
helm upgrade --install zen-cleaner \
  oci://ghcr.io/zenmesh/charts/zen-cleaner --version 0.1.29 \
  --namespace zen-cleaner-system --create-namespace \
  --set rbac.targetKinds[0].group=batch --set rbac.targetKinds[0].resource=jobs \
  --set-string rbac.targetKinds[1].group= --set-string rbac.targetKinds[1].resource=configmaps \
  --set rbac.deleteNamespaces[0]=default
```

Upgrading from 0.1.19? Apply the updated CRD and re-check policies in
`dryRun` first — see the [CHANGELOG](CHANGELOG.md) for the upgrade notes and
the deletion-safety changes in 0.1.20.

**2. Apply a minimal policy — dry-run first.** Create `policy.yaml`:

```yaml
apiVersion: cleaner.zen-mesh.io/v1alpha1
kind: ZenCleanerPolicy
metadata:
  name: cleanup-temp-configmaps
  namespace: default        # a USER namespace (the release namespace is safety-protected)
spec:
  targetResource:
    apiVersion: v1
    kind: ConfigMap
    namespace: default      # explicit namespace required by policy schema
    labelSelector:
      matchLabels:
        temporary: "true"
  ttl:
    secondsAfterCreation: 3600
  behavior:
    maxDeletionsPerSecond: 10
    dryRun: true            # START HERE: match and report, delete nothing
```

```bash
kubectl apply -f policy.yaml
```

**3. Observe, then enable deletion.** Each reconciliation emits Kubernetes
events — dry-run reports candidates and deletes nothing:

```bash
kubectl get events --field-selector reason=PolicyEvaluated | tail -1
# Evaluated policy: matched=N, deleted=0, pending=…
```

When the candidate list is exactly what you expect, flip `dryRun: false`
(`kubectl patch zencleanerpolicy cleanup-temp-configmaps --type merge -p
'{"spec":{"behavior":{"dryRun":false}}}'`), and watch
`reason=PolicyExecutionReceipt` events for the deletion receipt.

An object can always be made permanently invisible to every policy with the
exclusion label `zen-cleaner.zen-mesh.io/exclude: "true"`.

**Deletion safety.** Every controller-issued delete binds the target's observed
UID and resourceVersion: if the resource itself is replaced after the decision,
the API server refuses the stale delete (409 Conflict) and the controller
records a typed outcome — that protection is atomic and API-enforced. The
governing policy is additionally re-read **uncached** immediately before each
delete, so a policy disabled, edited, or deleted earlier refuses the deletion.
Stated plainly: the policy re-read and the DELETE are two separate API
operations, so a policy change landing in the instant between them is caught
by the next reconcile cycle rather than that delete — target preconditions are
atomic; policy freshness is best-effort and fail-closed on detection. These
laws are proven against a **real API server** (`test/apiserver/`,
controller-runtime envtest) — and that suite **runs in CI**, with a fail-closed
guard that fails CI if the real-API tests skip.

## TTL modes

Five TTL modes — fixed, field-based, mapped, relative, and the CEL
expiry predicate (details in the [User Guide](docs/USER_GUIDE.md) and
[docs/API_REFERENCE.md](docs/API_REFERENCE.md)):

```yaml
ttl:
  secondsAfterCreation: 604800        # fixed: 7 days after creation
```

```yaml
ttl:
  fieldPath: "spec.ttlSeconds"        # field-based: per-object TTL from its own field
```

```yaml
ttl:                                  # mapped: severity → budget
  fieldPath: "spec.severity"
  mappings:
    CRITICAL: 1814400
    MEDIUM: 604800
  default: 604800
```

```yaml
ttl:
  relativeTo: "status.lastProcessedAt" # relative: from any timestamp field
  secondsAfter: 86400
```

### Conditional retention — the fifth mode: `ttl.cel`

When the decision needs the resource's *content*, not just a clock, the
fifth TTL mode is a **CEL predicate**: TRUE collects the resource, FALSE
keeps it, and an evaluation error KEEPS it (fail closed — the error
surfaces through the policy's refusal classes, never silently).

> **Upgrade note:** the CEL mode ships in 0.1.29. The released 0.1.28 and
> earlier do not carry it. `helm upgrade` does NOT upgrade CRDs from
> `crds/` — apply the new CRD explicitly before (or with) the upgrade:
> `helm show crds oci://ghcr.io/zenmesh/charts/zen-cleaner --version 0.1.29 | kubectl apply -f -`
> (or extract them from the chart's `crds/` directory).

The
predicate compiles at policy validation: a syntax error, an unknown name,
or a non-boolean output rejects the policy before it ever runs. It
evaluates under a cost limit (a trip keeps the resource and reports), and
it runs **only on resources the policy already matched** — selectors and
conditions apply first, so a predicate can never widen what a policy
considers for deletion.

```yaml
# Conditional retention over zen-meerkat's ThreatEvent records:
# collect only when the advisory is NOT KEV-listed, its composite risk
# score is below 70, AND the collector has not seen it again for 90 days.
# An advisory still being fed never ages out; an actively-exploited one
# is never collected by this rule.
ttl:
  cel: |
    resource.spec.isKev == false &&
    resource.spec.riskScore < 70 &&
    timestamp(string(resource.metadata.annotations["meerkat.zen-mesh.io/last-seen-at"]))
      < now - duration("2160h")
```

Grammar notes: the predicate sees `resource` (the matched resource as a
dynamic map — field-select syntax, null propagates on missing keys) and
`now` (the evaluation timestamp). Values read from the dynamic map are
typed `dyn` — builtin conversions need the explicit cast
(`timestamp(string(...))`, `int(...)`, `double(...)`); a cast failure is
an evaluation error (keep). Details:
[docs/API_REFERENCE.md](docs/API_REFERENCE.md#option-5-cel-expiry-predicate).

## Security-stack integrations

zen-cleaner pairs naturally with Trivy Operator (stale VulnerabilityReport pruning),
Kyverno (auto-expiring PolicyExceptions, PolicyReport pruning, cleanup labels on generated
resources) and Falco/Falcosidekick (removal of COMPLETED forensic-capture pods). Validated
policies and caveats: [examples/integrations/README.md](examples/integrations/README.md).

## Supported environments

Validated under **enforced default NetworkPolicy** on k3s (kube-router)
v1.35.5 and v1.37.0 — API reach, leadership, TTL cleanup, dry-run, exclusions,
RBAC denials — and on **kind (upstream Kubernetes v1.36.1) + Calico v3.28.2**
(single-node, webhook disabled). Cilium and other CNIs are **not validated**.
Validated resource kinds: Pod, ReplicaSet, ConfigMap, Secret, Job; CRDs are
supported by the API but not validated end-to-end. Full matrix, evidence
links, and troubleshooting:
**[docs/compatibility/kubernetes.md](docs/compatibility/kubernetes.md)**.

## Advanced install

- **From the release (turnkey):** `helm install zen-cleaner oci://ghcr.io/zenmesh/charts/zen-cleaner --version <version> --namespace zen-cleaner-system --create-namespace --set rbac.deleteNamespaces[0]=<targets>`
  (the released chart pins the image by digest; the equivalent chart tarball rides each release under `releases/download/<version>/`). The chart authorizes **only** `rbac.targetKinds` (default: `batch/jobs`) and deletes **only** in `rbac.deleteNamespaces` — list every target kind and namespace, or the controller cannot act on them.
- **From a clone (development / air-gapped):**
  `helm install zen-cleaner ./deploy/helm/zen-cleaner --namespace zen-cleaner-system --create-namespace --set image.tag=<version> --set rbac.deleteNamespaces[0]=default`
  (pin by digest once chosen: `--set image.digest=sha256:…` — the digest wins over the tag).
  Requires Go 1.27.4+ and a container build; see BUILD_REQUIREMENTS.md.
- **Raw kubectl:** the manifests under `deploy/manifests/` contain `${WEBHOOK_NAMESPACE}` and an
  unsubstituted image reference — use the install script (`CLEANER_IMAGE=… WEBHOOK_NAMESPACE=…
  bash deploy/install.sh`), not raw `kubectl apply`. The validating admission webhook requires
  TLS; the Helm path runs with the webhook disabled (validation from the CRD schema alone).
  Recommended webhook path: cert-manager + `deploy/webhook/validating-webhook.yaml` — see
  [docs/WEBHOOK_TLS.md](docs/WEBHOOK_TLS.md).
- **Example policies:** [examples/](examples/) — completed Jobs, evicted Pods, failed Pods,
  old Secrets/Deployments/ReplicaSets, temp ConfigMaps, test Pods.

## Contributing

zen-cleaner is young and your input shapes it — **feedback, ideas, bug reports, and pull
requests are all welcome**. Open an
[issue](https://github.com/zenmesh/zen-cleaner/issues) (a policy YAML plus dry-run output makes
bug reports reproducible) or read
[CONTRIBUTING.md](CONTRIBUTING.md) before your first PR. Every report helps, however small.

## Documentation

[User Guide](docs/USER_GUIDE.md) · [API Reference](docs/API_REFERENCE.md) ·
[Compatibility](docs/compatibility/kubernetes.md) ·
[Version compatibility](docs/VERSION_COMPATIBILITY.md) ·
[Architecture](docs/ARCHITECTURE.md) · [Claims and maturity](docs/claims.md) ·
[Evidence index](docs/evidence/README.md) · [Contributing](CONTRIBUTING.md) ·
[Governance](GOVERNANCE.md) · [Maintainers](MAINTAINERS.md) · [Releasing](RELEASING.md)

**Status:** free community OSS (0.x, alpha maturity) — actively maintained,
Apache-2.0; not an official product launch. **Source of truth:** this
repository. **Independent:** zen-cleaner does not require
[Zen Mesh](https://zen-mesh.io), and Zen Mesh does not require zen-cleaner;
the `cleaner.zen-mesh.io` API group is this project's own CRD naming.

**Security:** report vulnerabilities to
[security@zen-mesh.io](mailto:security@zen-mesh.io) or via
[GitHub Security Advisories](https://github.com/zenmesh/zen-cleaner/security)
— see [SECURITY.md](SECURITY.md). Issues and questions: the
[issue tracker](https://github.com/zenmesh/zen-cleaner/issues).

## References

- [Kubernetes TTL-after-finished](https://kubernetes.io/docs/concepts/workloads/controllers/ttlafterfinished/)
- [Kubernetes Enhancement Proposals](https://github.com/kubernetes/enhancements)
- AI context: [llms.txt](llms.txt)
