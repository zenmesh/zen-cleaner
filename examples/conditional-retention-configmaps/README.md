# Conditional retention — run-scoped ConfigMaps (the etcd-fill pattern)

Run launchers and job systems that package their artifacts as ConfigMaps
create a new one per run and never delete them. Each object is small; the
count grows without bound; and because etcd keeps its live data and indexes
in memory, the store fills until the control plane feels it — the failure
mode behind several public etcd postmortems.

The policies in this directory bound that growth **conditionally**: the
predicate reads the object's content and age, so the retention decision
carries the debugging context with it — not a flat clock that treats a
failed run and a completed one the same.

## The policies

### [age-based-dry-run.yaml](age-based-dry-run.yaml) — the honest default

No launcher cooperation needed. Collects run ConfigMaps older than **30
days** (720h), selected by the label the launcher stamps on its artifacts
(adapt `app.kubernetes.io/managed-by` to the real one).

### [label-based-dry-run.yaml](label-based-dry-run.yaml) — if the launcher marks the run state

Collects only the run ConfigMaps marked **succeeded** past **7 days**
(168h). A **failed** run stays for debugging regardless of age, and an
unlabeled ConfigMap is kept by predicate logic — the `"run.state" in
labels` membership guard passes it through cleanly.

## How the predicate behaves

- **Compile-time rejection.** The expression compiles when the policy is
  validated — a syntax error or an unknown name rejects the policy loudly,
  never a silent no-op.
- **Fail-closed evaluation.** A runtime error (a missing field, a type
  cast failure) KEEPS the resource and reports through the policy's
  refusal classes. An absent labels map errors on the membership test and
  the object is kept — visibly, not by a silent false.
- **Scope can never widen.** The selectors and conditions apply first;
  the predicate only narrows what the policy already matched.
- **One resource at a time.** The predicate reads the ConfigMap's own
  metadata and content. If the run state lives in an owner Job's *status*,
  CEL cannot reach across objects — stamp the state onto the ConfigMap at
  creation, or use the age-based variant.

## Install and run

The CEL mode ships in **0.1.29**. `helm upgrade` does not upgrade CRDs
from `crds/` — apply them explicitly first:

```bash
helm show crds oci://ghcr.io/zenmesh/charts/zen-cleaner --version 0.1.29 | kubectl apply -f -
```

Both policies ship with `behavior.dryRun: true` — apply, watch the
`PolicyEvaluated` events name exactly what would be collected, and flip
`dryRun: false` only after the candidate list is what you expect:

```bash
kubectl apply -f examples/conditional-retention-configmaps/age-based-dry-run.yaml
kubectl get events --field-selector reason=PolicyEvaluated | tail -1
```

Pairing with the incident playbook: the retention drains the live-data
backlog that growth alerts and namespace breakers *freeze* — the defrag
cadence still matters, because reclaimed objects leave holes in the etcd
file until the compaction runs.

## Tests

The example's predicates are exercised by the real compiler and evaluator
in [`internal/ttl/example_configmap_test.go`](../../internal/ttl/example_configmap_test.go)
— the tests load THIS directory's YAML files, so any drift between the
examples and the tested behavior fails the build.
