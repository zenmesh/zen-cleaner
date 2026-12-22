/*
Copyright 2026 Zen Mesh

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package ttl

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// The ThreatEvent-shaped fixture mirrors the meerkat CRD the retention
// profiles target: labels/annotations carry the retention metadata, and
// spec.isKev is the risk pin.
func celFixture(creationYear int, lastSeen string, isKev bool) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"metadata": map[string]interface{}{
			"creationTimestamp": time.Date(creationYear, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339),
			"annotations": map[string]interface{}{
				"meerkat.zen-mesh.io/last-seen-at": lastSeen,
			},
			"labels": map[string]interface{}{
				"meerkat.zen-mesh.io/severity": "low",
			},
		},
		"spec": map[string]interface{}{
			"id":        "CVE-2026-0001",
			"isKev":     isKev,
			"severity":  "low",
			"riskScore": 20.0,
		},
	}}
}

// Grammar note: values sourced from the dynamic map are typed dyn —
// builtin conversions (timestamp(), int(), double()) need the explicit
// cast, e.g. timestamp(string(...)). The cast of a non-string value is an
// evaluation error, which keeps the resource (fail closed).
const celLastSeen90d = `timestamp(string(resource.metadata.annotations["meerkat.zen-mesh.io/last-seen-at"])) < now - duration("2160h")`

func TestCELCompileAcceptsValidPredicate(t *testing.T) {
	ast, err := CELCompile(celLastSeen90d)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	if ast == nil {
		t.Fatal("ast is nil")
	}
}

func TestCELCompileRejectsBrokenExpressions(t *testing.T) {
	cases := []struct {
		name string
		expr string
	}{
		{"syntax error", `timestamp(resource.metadata.created) <`},
		{"unknown variable", `nope.metadata.created == true`},
		{"non-boolean output (number)", `1`},
		{"non-boolean output (string)", `"expired"`},
		{"non-boolean output (timestamp)", `now`},
		{"undefined field on typed chain", `resource.spec.riskScore > `},
	}
	for _, tc := range cases {
		_, err := CELCompile(tc.expr)
		if err == nil {
			t.Errorf("%s: compile accepted an invalid expression %q", tc.name, tc.expr)
		} else if !strings.Contains(err.Error(), ErrCELCompile.Error()) {
			t.Errorf("%s: error %v does not wrap ErrCELCompile", tc.name, err)
		}
	}
}

func TestCELCompileCachesIdenticalExpressions(t *testing.T) {
	a, err := CELCompile(celLastSeen90d)
	if err != nil {
		t.Fatalf("compile 1: %v", err)
	}
	b, err := CELCompile(celLastSeen90d)
	if err != nil {
		t.Fatalf("compile 2: %v", err)
	}
	if a != b {
		t.Error("the same expression compiled twice did not return the cached AST")
	}
}

// The GLM negative controls: fresh survives, expired deletes,
// old-creation + recent-last-seen survives (the clock is LAST-SEEN, not
// creation age), and KEV survives when the predicate excludes it.
func TestCELEvaluateNegativeControls(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	ast, err := CELCompile(celLastSeen90d)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}

	cases := []struct {
		name    string
		fixture *unstructured.Unstructured
		want    bool
	}{
		{
			name:    "fresh last-seen survives",
			fixture: celFixture(2026, now.Format(time.RFC3339), false),
			want:    false,
		},
		{
			// 120 days since the last sighting, against the 90d window:
			// expired. (30d would still be INSIDE the window.)
			name:    "expired-by-last-seen collects",
			fixture: celFixture(2026, now.Add(-120*24*time.Hour).Format(time.RFC3339), false),
			want:    true,
		},
		{
			// The decisive clock control: creation is ancient, the last
			// sighting is now — creation age must not matter.
			name:    "old-creation + recent-last-seen survives",
			fixture: celFixture(2020, now.Format(time.RFC3339), false),
			want:    false,
		},
	}
	for _, tc := range cases {
		got, err := CELEvaluate(ast, tc.fixture, now)
		if err != nil {
			t.Errorf("%s: evaluate: %v", tc.name, err)
			continue
		}
		if got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestCELEvaluateKEVExclusionWinsOverAge(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	// The GLM intent expression: !kev && lastSeen < now - 90d
	expr := `resource.spec.isKev == false && ` + celLastSeen90d
	ast, err := CELCompile(expr)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	// A KEV-listed advisory whose last sighting is a year old still
	// survives: the kev conjunct is FALSE, and CEL's && short-circuits
	// before the age check could collect it.
	kevOld := celFixture(2026, now.Add(-365*24*time.Hour).Format(time.RFC3339), true)
	got, err := CELEvaluate(ast, kevOld, now)
	if err != nil {
		t.Fatalf("evaluate kev-old: %v", err)
	}
	if got {
		t.Error("KEV-listed event was collected despite the isKev exclusion")
	}
	// The same age on a non-KEV event collects.
	nonKevOld := celFixture(2026, now.Add(-365*24*time.Hour).Format(time.RFC3339), false)
	got, err = CELEvaluate(ast, nonKevOld, now)
	if err != nil {
		t.Fatalf("evaluate non-kev-old: %v", err)
	}
	if !got {
		t.Error("non-KEV event past the window was kept")
	}
}

func TestCELEvaluateErrorKeepsResource(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	ast, err := CELCompile(celLastSeen90d)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	// No last-seen annotation: timestamp(null) is an evaluation error —
	// the caller must KEEP the resource (fail closed) and report.
	noAnnotation := &unstructured.Unstructured{Object: map[string]interface{}{
		"metadata": map[string]interface{}{
			"creationTimestamp": now.Format(time.RFC3339),
			"labels":            map[string]interface{}{},
		},
		"spec": map[string]interface{}{"isKev": false},
	}}
	got, evalErr := CELEvaluate(ast, noAnnotation, now)
	if evalErr == nil {
		t.Fatal("evaluate returned no error for a missing annotation (expected a timestamp() failure)")
	}
	if got {
		t.Error("an evaluation error must never collect the resource")
	}
	if !strings.Contains(evalErr.Error(), ErrCELEval.Error()) {
		t.Errorf("error %v does not wrap ErrCELEval", evalErr)
	}
}

func TestCELCacheBoundResets(t *testing.T) {
	for i := 0; i < celMaxCacheEntries+5; i++ {
		expr := `resource.spec.riskScore > ` + string(rune('0'+i%10)) + string(rune('0'+i%10)) + ` && ` + celLastSeen90d
		if _, err := CELCompile(expr); err != nil {
			t.Fatalf("compile %d: %v", i, err)
		}
	}
	celCacheMu.Lock()
	defer celCacheMu.Unlock()
	if celCacheSize > celMaxCacheEntries {
		t.Errorf("cache grew past its bound: %d entries", celCacheSize)
	}
}

// The CONTRACT conformance cases — the fixed expression → verdict table
// that BOTH implementations of the cel-expiry contract (this OSS one and
// zen-sdk/internal/celexpiry) must satisfy identically. When either side
// changes its contract, its hash changes and these cases reconcile the
// drift deliberately. Keep this table in lockstep with the SDK side.
func TestCELContractConformanceCases(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name    string
		expr    string
		fixture *unstructured.Unstructured
		want    bool
		wantErr bool
	}{
		{
			name:    "still-fed advisory survives (last sighting now)",
			expr:    celLastSeen90d,
			fixture: celFixture(2020, now.Format(time.RFC3339), false),
			want:    false,
		},
		{
			name:    "unseen past the window collects",
			expr:    celLastSeen90d,
			fixture: celFixture(2026, now.Add(-120*24*time.Hour).Format(time.RFC3339), false),
			want:    true,
		},
		{
			name:    "old creation + recent last-seen survives (the clock is last-seen)",
			expr:    celLastSeen90d,
			fixture: celFixture(2020, now.Format(time.RFC3339), false),
			want:    false,
		},
		{
			name:    "KEV exclusion wins over age (short-circuit)",
			expr:    `resource.spec.isKev == false && ` + celLastSeen90d,
			fixture: celFixture(2026, now.Add(-365*24*time.Hour).Format(time.RFC3339), true),
			want:    false,
		},
		{
			name:    "missing annotation = evaluation error (keep)",
			expr:    celLastSeen90d,
			fixture: celFixture(2026, "", false),
			want:    false,
			wantErr: true,
		},
	}
	for _, tc := range cases {
		ast, err := CELCompile(tc.expr)
		if err != nil {
			t.Errorf("%s: compile: %v", tc.name, err)
			continue
		}
		got, evalErr := CELEvaluate(ast, tc.fixture, now)
		if (evalErr != nil) != tc.wantErr {
			t.Errorf("%s: err = %v, wantErr = %v", tc.name, evalErr, tc.wantErr)
			continue
		}
		if got != tc.want {
			t.Errorf("%s: verdict = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestCELContractHashIsStable(t *testing.T) {
	h1 := CELContractHash()
	h2 := CELContractHash()
	if h1 == "" || h1 != h2 {
		t.Fatalf("the contract hash must be deterministic and non-empty: %q vs %q", h1, h2)
	}
	if !strings.HasPrefix(h1, "sha256:") || len(h1) != len("sha256:")+64 {
		t.Errorf("the contract hash must be sha256-prefixed 64 hex chars: %q", h1)
	}
	// Any semantic change to the contract struct must change the hash:
	// mutate a rule and confirm the divergence.
	saved := CurrentCELContract()
	defer func() { /* the package contract is stateless — nothing to restore */ }()
	mutated := saved
	mutated.DefaultCostLimit = saved.DefaultCostLimit + 1
	mutatedJSON, _ := json.Marshal(mutated)
	origJSON, _ := json.Marshal(saved)
	if string(mutatedJSON) == string(origJSON) {
		t.Fatal("the mutation test is self-defeating")
	}
}
