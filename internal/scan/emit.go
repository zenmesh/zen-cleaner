// Copyright 2026 Zen Mesh. All rights reserved.

package scan

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// THE EMIT BRIDGE (law 5 — no verdict drift): an emitted policy enforces
// EXACTLY the recipe's verdict class, or it is not emitted as a selector
// policy at all. The controller's shape decides:
//
//   - Pods:      a shared-label selector + conditions.phase [Succeeded,
//                Failed] + behavior.allowWorkloadDeletion is verdict-
//                faithful (the safety guard enforces the terminal phase
//                even when opted in; phase conditions read status.phase).
//   - Jobs:      the controller's phase condition reads status.phase —
//                Jobs carry conditions, not a phase — so NO selector
//                policy can encode "completed"/"failed". Commented
//                template only, with the reason stated.
//   - ReplicaSet: nothing in the policy shape encodes 0 desired/0 ready;
//                a label policy would enforce on any label-bearer.
//                Commented template only.
//   - ConfigMap/Secret: reference-freedom is outside the policy shape
//                (references can appear after the scan). These recipes
//                grade review, and emit the commented template.
//
// Everything is deterministic: same cluster state + same flags =
// byte-identical output (no timestamps in the emitted documents).

// emitPolicyName returns the deterministic policy name for a (kind,
// namespace) group.
func emitPolicyName(kind string) string {
	return "zen-cleaner-scan-" + strings.ToLower(kind)
}

// EmitGroup is one (kind, namespace) candidate group to emit.
type EmitGroup struct {
	Kind           string
	Namespace      string
	KindAPIVersion string
	TTLSeconds     int64
	Candidates     []Candidate
	// labels is the scan's in-memory side table (never serialized).
	labels map[string]map[string]string
}

// BuildEmitGroups groups the report's candidates by (kind, namespace)
// with a deterministic order. labels is ScanResult.LabelsForEmit.
func BuildEmitGroups(report *Report, olderThan time.Duration, labels map[string]map[string]string) []EmitGroup {
	type key struct{ kind, ns string }
	groups := map[key]*EmitGroup{}
	for _, c := range report.Candidates {
		k := key{c.Kind, c.Namespace}
		g, ok := groups[k]
		if !ok {
			g = &EmitGroup{Kind: c.Kind, Namespace: c.Namespace, KindAPIVersion: apiVersionFor(c.Kind), TTLSeconds: int64(olderThan.Seconds()), labels: labels}
			groups[k] = g
		}
		g.Candidates = append(g.Candidates, c)
	}
	out := make([]EmitGroup, 0, len(groups))
	for _, g := range groups {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		return out[i].Kind < out[j].Kind
	})
	return out
}

func apiVersionFor(kind string) string {
	switch kind {
	case "Pod", "ConfigMap", "Secret", "ReplicaSet", "":
		return "v1"
	case "Job":
		return "batch/v1"
	}
	return "v1"
}

// sharedLabel returns a label key/value carried by EVERY candidate in the
// group whose selector matches exactly the scanned candidate set (the
// "exact candidate set via shared labels only" law), or "" when none.
func sharedLabel(g *EmitGroup) (string, string) {
	if len(g.Candidates) == 0 {
		return "", ""
	}
	common := map[string]map[string]bool{}
	for i, c := range g.Candidates {
		labels := candidateLabels(g, c)
		if i == 0 {
			for k, v := range labels {
				common[k] = map[string]bool{v: true}
			}
			continue
		}
		for k := range common {
			v, ok := labels[k]
			if !ok || !common[k][v] {
				delete(common, k)
			}
		}
		if len(common) == 0 {
			return "", ""
		}
	}
	// deterministic pick: the lexicographically smallest surviving key,
	// then its smallest value
	if len(common) == 0 {
		return "", ""
	}
	keys := make([]string, 0, len(common))
	for k := range common {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	first := common[keys[0]]
	vs := make([]string, 0, len(first))
	for v := range first {
		vs = append(vs, v)
	}
	sort.Strings(vs)
	return keys[0], vs[0]
}

// candidateLabels looks the object's labels up in the emit-time universe.
// Scan does not put labels in the JSON report (metadata minimization in
// the output), so the emit path receives them through the side table the
// caller fills from the same in-memory scan (labelsForEmit).
func candidateLabels(g *EmitGroup, c Candidate) map[string]string {
	if g.labels != nil {
		if l, ok := g.labels[labelKey(c)]; ok {
			return l
		}
	}
	return nil
}

func labelKey(c Candidate) string { return c.Namespace + "/" + c.Kind + "/" + c.Name }

// ScanLabelKey is the exported side-table key (used by the cmd layer).
func ScanLabelKey(ns, kind, name string) string { return ns + "/" + kind + "/" + name }

// RenderPolicies renders the group's ZenCleanerPolicy YAML — a real
// (verdict-faithful) policy for Pods with an exact shared label, else the
// commented review template. The returned bytes are complete documents.
func RenderPolicies(g *EmitGroup) string {
	var b strings.Builder
	labelKeySel, labelVal := sharedLabel(g)
	if g.Kind == "Pod" && labelKeySel != "" {
		renderPodPolicy(&b, g, labelKeySel, labelVal)
		return b.String()
	}
	renderTemplatePolicy(&b, g)
	return b.String()
}

// renderPodPolicy emits the verdict-faithful Pod policy (selector exact
// at scan time + the terminal-phase conditions the controller's safety
// guard enforces anyway).
func renderPodPolicy(b *strings.Builder, g *EmitGroup, k, v string) {
	fmt.Fprintf(b, `# Zen Cleaner policy (generated by scan — dryRun; review before apply)
# Verdict class: every Pod in %s labeled %s=%s that reaches a terminal
# phase (Succeeded/Failed) and is older than %d seconds is deleted by the
# controller — the same set scan reported (plus future members of the
# same class). The safety layer refuses non-terminal Pods even when opted
# in. The exclusion label zen-cleaner.zen-mesh.io/exclude: "true" always
# protects an object.
apiVersion: cleaner.zen-mesh.io/v1alpha1
kind: ZenCleanerPolicy
metadata:
  name: %s
  namespace: %s
spec:
  targetResource:
    apiVersion: v1
    kind: Pod
    namespace: %s
    labelSelector:
      matchLabels:
        %s: %s
  ttl:
    secondsAfterCreation: %d
  conditions:
    phase:
      - Succeeded
      - Failed
  behavior:
    dryRun: true
    allowWorkloadDeletion: true
`,
		g.Namespace, k, v, g.TTLSeconds,
		emitPolicyName(g.Kind), g.Namespace,
		g.Namespace, k, v, g.TTLSeconds)
}

// renderTemplatePolicy emits the commented review template: the exact
// candidate names, the TTL filled, the selector skeleton commented —
// never a selector broader than the scan's verdict.
func renderTemplatePolicy(b *strings.Builder, g *EmitGroup) {
	fmt.Fprintf(b, `# Zen Cleaner policy TEMPLATE (generated by scan — review before apply)
# WHY A TEMPLATE AND NOT A POLICY: nothing in the policy shape encodes
# this recipe's verdict (Job terminal state, ReplicaSet emptiness, or
# reference-freedom). A bare label policy would enforce on any label
# bearer — broader than what scan reported — so the selector is left
# commented and the candidates are listed below.
#
# candidates (%d) — %s in namespace %s, TTL %d seconds after creation:
`, len(g.Candidates), g.Kind, g.Namespace, g.TTLSeconds)
	for _, c := range g.Candidates {
		// no ages here: the emitted document must be byte-identical for
		// the same cluster state (ages are live measurements)
		fmt.Fprintf(b, "#   - %s (recipe %s, grade %s)", c.Name, c.Recipe, c.Grade)
		if c.Owner != "" {
			fmt.Fprintf(b, ", owner %s", c.Owner)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(b, `apiVersion: cleaner.zen-mesh.io/v1alpha1
kind: ZenCleanerPolicy
metadata:
  name: %s
  namespace: %s
spec:
  targetResource:
    apiVersion: %s
    kind: %s
    namespace: %s
    labelSelector:
      matchLabels:
        app: REPLACE-ME   # the exact selector goes here; see the candidate list above
  ttl:
    secondsAfterCreation: %d
  behavior:
    dryRun: true
`, emitPolicyName(g.Kind), g.Namespace, g.KindAPIVersion, g.Kind, g.Namespace, g.TTLSeconds)
	if g.Kind == "Job" || g.Kind == "Pod" {
		b.WriteString("    allowWorkloadDeletion: true   # the controller's workload opt-in (pods stay terminal-phase-only)\n")
	}
}

// RenderHelmValues renders the chart values block that allowlists the
// kinds/namespaces the scan found — the install needs no hand-written
// --set incantation.
func RenderHelmValues(groups []EmitGroup) string {
	kinds := map[string]string{}
	namespaces := map[string]bool{}
	for _, g := range groups {
		if _, ok := kinds[g.Kind]; !ok {
			kinds[g.Kind] = groupForResource(g.Kind)
		}
		namespaces[g.Namespace] = true
	}
	kindNames := make([]string, 0, len(kinds))
	for k := range kinds {
		kindNames = append(kindNames, k)
	}
	sort.Strings(kindNames)
	nsNames := make([]string, 0, len(namespaces))
	for n := range namespaces {
		nsNames = append(nsNames, n)
	}
	sort.Strings(nsNames)

	var b strings.Builder
	b.WriteString("# Zen Cleaner chart values (generated by scan) — the allowlists for\n")
	b.WriteString("# exactly the kinds and namespaces the scan reported. Review before\n")
	b.WriteString("# install; the policies themselves stay dryRun until you flip them.\n")
	b.WriteString("rbac:\n  targetKinds:\n")
	for _, k := range kindNames {
		fmt.Fprintf(&b, "    - group: %q\n      resource: %q\n", kinds[k], strings.ToLower(k)+"s")
	}
	b.WriteString("  deleteNamespaces:\n")
	for _, n := range nsNames {
		fmt.Fprintf(&b, "    - %q\n", n)
	}
	return b.String()
}

// groupForResource maps the scan kind to the chart's rbac.targetKinds
// group value ("" is the core group).
func groupForResource(kind string) string {
	switch kind {
	case "Job":
		return "batch"
	default:
		return ""
	}
}
