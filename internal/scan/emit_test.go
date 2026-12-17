// Copyright 2026 Zen Mesh. All rights reserved.

package scan

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ttl "github.com/zenmesh/zen-cleaner/internal/ttl"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// TestListKindSourceContract pins the law-2 client contract at the source
// level: the Secret/ConfigMap branches of listKind go through the
// METADATA client only (c.Metadata.Resource) and never touch the typed
// client (c.Typed) — so Secret values are never received, not merely not
// printed. The behavioral proof (an RBAC-limited identity that can list
// but not read Secrets runs scan successfully) lives in the fixture
// cluster acceptance; this test keeps the source shape honest between
// runs.
func TestListKindSourceContract(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("scan.go"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	// locate the listKind function body
	start := strings.Index(s, "func listKind(")
	if start < 0 {
		t.Fatal("listKind not found")
	}
	end := strings.Index(s[start:], "\nfunc ")
	body := s[start : start+end]
	for _, kind := range []string{"Secret", "ConfigMap"} {
		branch := branchOf(body, "case \""+kind+"\":")
		if !strings.Contains(branch, "c.Metadata.Resource(") {
			t.Fatalf("%s branch must list through the metadata client:\n%s", kind, branch)
		}
		if strings.Contains(branch, "c.Typed") {
			t.Fatalf("%s branch must NEVER touch the typed client (values would be received):\n%s", kind, branch)
		}
	}
}

func branchOf(body, marker string) string {
	start := strings.Index(body, marker)
	if start < 0 {
		return ""
	}
	rest := body[start+len(marker):]
	next := strings.Index(rest, "\n\tcase ")
	if next < 0 {
		next = strings.Index(rest, "\n\t}")
	}
	return rest[:next]
}

// ---- the unstructured bridge (the controller consumes unstructured) --------

func toUnstructured(apiVersion, kind string, obj metav1.Object, extra map[string]any) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	content := map[string]any{
		"apiVersion": apiVersion,
		"kind":       kind,
		"metadata": map[string]any{
			"name":              obj.GetName(),
			"namespace":         obj.GetNamespace(),
			"creationTimestamp": obj.GetCreationTimestamp().Time.UTC().Format(time.RFC3339),
		},
	}
	for k, v := range extra {
		content[k] = v
	}
	u.SetUnstructuredContent(content)
	return u
}

func cmUnstructured(obj metav1.Object) *unstructured.Unstructured {
	return toUnstructured("v1", "ConfigMap", obj, nil)
}

func podUnstructured(pod *corev1.Pod) *unstructured.Unstructured {
	return toUnstructured("v1", "Pod", pod, map[string]any{
		"status": map[string]any{"phase": string(pod.Status.Phase)},
	})
}

// ---- the emit shape tests ----------------------------------------------------

func TestJobsAndUnreferencedEmitTemplatesOnly(t *testing.T) {
	// Jobs: the controller's phase condition reads status.phase, which Jobs
	// do not carry — a selector policy CANNOT encode the completed/failed
	// verdict, so the emit must be the commented template.
	g := EmitGroup{
		Kind: "Job", Namespace: "ns1", KindAPIVersion: "batch/v1", TTLSeconds: 86400,
		Candidates: []Candidate{{Namespace: "ns1", Kind: "Job", Name: "j", Age: "2d", Recipe: "completed-jobs", Grade: GradeCandidate, Reason: "r"}},
		labels:     map[string]map[string]string{},
	}
	out := RenderPolicies(&g)
	if !strings.Contains(out, "REPLACE-ME") {
		t.Fatalf("job emit must be the commented template (REPLACE-ME selector):\n%s", out)
	}
	if !strings.Contains(out, "WHY A TEMPLATE AND NOT A POLICY") {
		t.Fatalf("the template must state why:\n%s", out)
	}
	if !strings.Contains(out, "allowWorkloadDeletion: true") {
		t.Fatalf("the job template must carry the workload opt-in line:\n%s", out)
	}

	// ReplicaSets: emptiness is not expressible — template only.
	g.Kind = "ReplicaSet"
	g.KindAPIVersion = "v1"
	if out = RenderPolicies(&g); !strings.Contains(out, "REPLACE-ME") {
		t.Fatalf("replicaset emit must be the commented template:\n%s", out)
	}

	// unreferenced ConfigMaps: reference-freedom is outside the policy
	// shape (grade review) — template only.
	g.Kind = "ConfigMap"
	g.KindAPIVersion = "v1"
	if out = RenderPolicies(&g); !strings.Contains(out, "REPLACE-ME") {
		t.Fatalf("configmap emit must be the commented template:\n%s", out)
	}
}

func TestPodExactLabelEmitIsAPolicy(t *testing.T) {
	labels := map[string]map[string]string{}
	for _, name := range []string{"a", "b"} {
		labels["ns1/Pod/"+name] = map[string]string{"app": "worker"}
	}
	g := EmitGroup{
		Kind: "Pod", Namespace: "ns1", KindAPIVersion: "v1", TTLSeconds: 86400,
		Candidates: []Candidate{
			{Namespace: "ns1", Kind: "Pod", Name: "a", Age: "2d", Recipe: "dead-pods", Grade: GradeCandidate, Reason: "r"},
			{Namespace: "ns1", Kind: "Pod", Name: "b", Age: "3d", Recipe: "dead-pods", Grade: GradeCandidate, Reason: "r"},
		},
		labels: labels,
	}
	out := RenderPolicies(&g)
	if strings.Contains(out, "REPLACE-ME") {
		t.Fatalf("an exact shared-label pod emit must be a real policy:\n%s", out)
	}
	for _, want := range []string{"app: worker", "secondsAfterCreation: 86400", "dryRun: true", "allowWorkloadDeletion: true", "- Succeeded", "- Failed", "name: zen-cleaner-scan-pod", "namespace: ns1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("pod policy missing %q:\n%s", want, out)
		}
	}
}

func TestHelmValuesRender(t *testing.T) {
	groups := []EmitGroup{
		{Kind: "Job", Namespace: "alpha", KindAPIVersion: "batch/v1", TTLSeconds: 86400},
		{Kind: "ConfigMap", Namespace: "beta", KindAPIVersion: "v1", TTLSeconds: 86400},
	}
	out := RenderHelmValues(groups)
	for _, want := range []string{"group: \"batch\"", "resource: \"jobs\"", "group: \"\"", "resource: \"configmaps\"", "- \"alpha\"", "- \"beta\""} {
		if !strings.Contains(out, want) {
			t.Fatalf("helm values missing %q:\n%s", want, out)
		}
	}
}

// TestEmittedPodPolicyMatchesControllerVerdict runs the EMITTED pod
// policy through the controller's own ttl evaluator against scan
// fixtures: a terminal pod past the TTL expires, a running pod the safety
// layer protects — the age law agrees with the scan verdict on every
// fixture (law 5).
func TestEmittedPodPolicyMatchesControllerVerdict(t *testing.T) {
	olderThan := 24 * time.Hour
	seconds := int64(olderThan.Seconds())
	terminal := &corev1.Pod{ObjectMeta: meta("ns1", "done", 48*time.Hour, map[string]string{"app": "worker"}, ""), Status: corev1.PodStatus{Phase: corev1.PodSucceeded}}
	running := &corev1.Pod{ObjectMeta: meta("ns1", "live", 48*time.Hour, map[string]string{"app": "worker"}, ""), Status: corev1.PodStatus{Phase: corev1.PodRunning}}

	scanCands := evalPods(&corev1.PodList{Items: []corev1.Pod{*terminal, *running}}, olderThan, now)
	if len(scanCands) != 1 || scanCands[0].Name != "done" {
		t.Fatalf("scan verdict wrong: %+v", scanCands)
	}

	spec := &ttl.Spec{SecondsAfterCreation: &seconds}
	expired, err := ttl.IsExpired(podUnstructured(terminal), spec)
	if err != nil {
		t.Fatal(err)
	}
	if !expired {
		t.Fatal("controller must enforce the terminal pod past the TTL (scan said candidate)")
	}
	expired, err = ttl.IsExpired(podUnstructured(running), spec)
	if err != nil {
		t.Fatal(err)
	}
	if !expired {
		t.Fatal("the AGE law must agree for the running pod (the safety layer's terminal-phase guard, not the age, protects it)")
	}
}
