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

package controller

import (
	"testing"
	"time"

	cleanerlog "github.com/zenmesh/zen-cleaner/internal/logging"
	"github.com/zenmesh/zen-cleaner/pkg/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// The CEL expiry mode wired through both shouldDelete consumers: the
// evaluation service and the reconciler's delete-time re-check must agree
// on the reasons (cel_expired / cel_eval_error / not_expired).

const celTestExpr = `timestamp(string(resource.metadata.annotations["meerkat.zen-mesh.io/last-seen-at"])) < now - duration("2160h")`

func celTestPolicy(expr string) *v1alpha1.ZenCleanerPolicy {
	return &v1alpha1.ZenCleanerPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "cel-policy", Namespace: "default"},
		Spec: v1alpha1.ZenCleanerPolicySpec{
			TTL: v1alpha1.TTLSpec{CEL: expr},
		},
	}
}

func celShouldDeleteFixture(lastSeen string) *unstructured.Unstructured {
	obj := map[string]interface{}{
		"metadata": map[string]interface{}{
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]interface{}{"isKev": false},
	}
	if lastSeen != "" {
		obj["metadata"].(map[string]interface{})["annotations"] = map[string]interface{}{
			"meerkat.zen-mesh.io/last-seen-at": lastSeen,
		}
	}
	return &unstructured.Unstructured{Object: obj}
}

func TestPolicyEvaluationService_shouldDelete_CELMode(t *testing.T) {
	s := &PolicyEvaluationService{logger: cleanerlog.NewLogger("zen-cleaner")}
	policy := celTestPolicy(celTestExpr)
	now := time.Now()

	cases := []struct {
		name       string
		fixture    *unstructured.Unstructured
		wantDelete bool
		wantReason string
	}{
		{
			name:       "expired by last sighting",
			fixture:    celShouldDeleteFixture(now.Add(-120 * 24 * time.Hour).Format(time.RFC3339)),
			wantDelete: true,
			wantReason: ReasonCELExpired,
		},
		{
			name:       "fresh sighting survives",
			fixture:    celShouldDeleteFixture(now.Format(time.RFC3339)),
			wantDelete: false,
			wantReason: ReasonNotExpired,
		},
		{
			name:       "missing annotation is an evaluation error (keep + report)",
			fixture:    celShouldDeleteFixture(""),
			wantDelete: false,
			wantReason: ReasonCELError,
		},
	}
	for _, tc := range cases {
		got, reason := s.shouldDelete(tc.fixture, policy)
		if got != tc.wantDelete || reason != tc.wantReason {
			t.Errorf("%s: got (%v, %s), want (%v, %s)", tc.name, got, reason, tc.wantDelete, tc.wantReason)
		}
	}
}

func TestPolicyReconciler_shouldDelete_CELMode(t *testing.T) {
	r := &PolicyReconciler{logger: cleanerlog.NewLogger("zen-cleaner")}
	policy := celTestPolicy(celTestExpr)
	now := time.Now()

	// The delete-time re-check agrees with the evaluation path.
	got, reason := r.shouldDelete(celShouldDeleteFixture(now.Add(-120*24*time.Hour).Format(time.RFC3339)), policy)
	if !got || reason != ReasonCELExpired {
		t.Errorf("expired: got (%v, %s), want (true, %s)", got, reason, ReasonCELExpired)
	}
	got, reason = r.shouldDelete(celShouldDeleteFixture(now.Format(time.RFC3339)), policy)
	if got || reason != ReasonNotExpired {
		t.Errorf("fresh: got (%v, %s), want (false, %s)", got, reason, ReasonNotExpired)
	}
	got, reason = r.shouldDelete(celShouldDeleteFixture(""), policy)
	if got || reason != ReasonCELError {
		t.Errorf("error: got (%v, %s), want (false, %s)", got, reason, ReasonCELError)
	}
}

func TestPolicyEvaluationService_shouldDelete_CELOverridesClockMath(t *testing.T) {
	// A policy that mixes cel with a fixed TTL is rejected at validation,
	// but if one ever reached the evaluator anyway, the CEL branch must
	// own the decision (the clock math never runs).
	s := &PolicyEvaluationService{logger: cleanerlog.NewLogger("zen-cleaner")}
	fixed := int64(1) // 1 second after creation: the legacy clock would collect everything
	policy := celTestPolicy(celTestExpr)
	policy.Spec.TTL.SecondsAfterCreation = &fixed

	// last-seen is NOW: the CEL predicate says keep. The legacy 1s TTL
	// would have deleted — the CEL verdict must win.
	got, reason := s.shouldDelete(celShouldDeleteFixture(time.Now().Format(time.RFC3339)), policy)
	if got || reason != ReasonNotExpired {
		t.Errorf("CEL did not own the decision: got (%v, %s), want (false, %s)", got, reason, ReasonNotExpired)
	}
}
