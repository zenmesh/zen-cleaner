// Copyright 2026 Zen Mesh. All rights reserved.

package scan

import (
	"strings"
	"testing"
	"time"
)

// TestBuildEmitGroups pins the grouping law: one group per (kind,
// namespace), deterministically ordered, TTL carried.
func TestBuildEmitGroups(t *testing.T) {
	report := &Report{
		Candidates: []Candidate{
			{Namespace: "beta", Kind: "Pod", Name: "p1", Grade: GradeCandidate},
			{Namespace: "alpha", Kind: "Job", Name: "j1", Grade: GradeCandidate},
			{Namespace: "alpha", Kind: "Job", Name: "j2", Grade: GradeCandidate},
			{Namespace: "beta", Kind: "Pod", Name: "p2", Grade: GradeReview},
		},
	}
	groups := BuildEmitGroups(report, 24*time.Hour, map[string]map[string]string{})
	if len(groups) != 2 {
		t.Fatalf("want 2 groups (alpha/Job + beta/Pod — one per kind+namespace), got %d: %+v", len(groups), groups)
	}
	if groups[0].Namespace != "alpha" || groups[0].Kind != "Job" || len(groups[0].Candidates) != 2 {
		t.Fatalf("the alpha/Job group must lead and carry both jobs: %+v", groups[0])
	}
	if groups[0].TTLSeconds != int64((24 * time.Hour).Seconds()) {
		t.Errorf("the TTL must ride the group: %d", groups[0].TTLSeconds)
	}
}

func TestAPIVersionFor(t *testing.T) {
	for kind, want := range map[string]string{
		"Pod": "v1", "ConfigMap": "v1", "Secret": "v1", "ReplicaSet": "v1",
		"Job": "batch/v1",
	} {
		if got := apiVersionFor(kind); got != want {
			t.Errorf("apiVersionFor(%s) = %s, want %s", kind, got, want)
		}
	}
}

// TestRenderPoliciesDeterministicAcrossGroups — the full emit pipeline
// over one group renders byte-identically on repeat (the idempotence law
// at the multi-build level).
func TestRenderPoliciesDeterministicAcrossGroups(t *testing.T) {
	labels := map[string]map[string]string{
		"ns1/Pod/a": {"tier": "edge"},
		"ns1/Pod/b": {"tier": "edge"},
	}
	build := func() string {
		report := &Report{Candidates: []Candidate{
			{Namespace: "ns1", Kind: "Pod", Name: "a", Grade: GradeCandidate, Recipe: "dead-pods"},
			{Namespace: "ns1", Kind: "Pod", Name: "b", Grade: GradeCandidate, Recipe: "dead-pods"},
		}}
		groups := BuildEmitGroups(report, time.Hour, labels)
		parts := make([]string, 0, len(groups))
		for i := range groups {
			parts = append(parts, RenderPolicies(&groups[i]))
		}
		return strings.Join(parts, "---\n")
	}
	first := build()
	for i := 0; i < 3; i++ {
		if again := build(); again != first {
			t.Fatal("the multi-document emit drifted across repeat builds")
		}
	}
	if !strings.Contains(first, "tier: edge") || !strings.Contains(first, "dryRun: true") {
		t.Fatalf("the pod policy must carry the exact shared-label selector and the dry-run:\n%s", first)
	}
}
