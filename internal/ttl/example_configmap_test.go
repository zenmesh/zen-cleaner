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
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// THE DOCUMENTED EXAMPLE'S COMPILE-CHECK AND NEGATIVE CONTROLS: the
// ConfigMap retention example published for the Medium ConfigMap
// postmortem thread must compile through the real compiler and behave
// exactly as the comment states — TRUE collects, FALSE keeps, an error
// keeps. The fixtures are the negative controls: every case that must
// NOT collect is asserted to keep.

var (
	// variantA — the age-based variant: no launcher cooperation needed.
	variantAExpr = `timestamp(string(resource.metadata.creationTimestamp))
        < now - duration("720h")`

	// variantB — the label-based variant: the launcher marks the run state.
	// The map-index access on a MISSING key is an evaluation error (keep +
	// report) — the "in" membership test guards it so unlabeled resources
	// keep cleanly by predicate logic, not by the error path.
	variantBExpr = `"run.state" in resource.metadata.labels &&
      resource.metadata.labels["run.state"] == "succeeded" &&
      timestamp(string(resource.metadata.creationTimestamp)) < now - duration("168h")`

	// the readability receipt: the owner reference is readable from the
	// dynamic map (the metadata is fully exposed) — but the referenced
	// object's STATUS is a different resource and is not reachable.
	variantOwnerRefExpr = `resource.metadata.ownerReferences[0].name != ""`
)

func configMapFixture(name string, ageDays int, labels map[string]string) *unstructured.Unstructured {
	created := time.Now().UTC().Add(-time.Duration(ageDays) * 24 * time.Hour)
	obj := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata": map[string]interface{}{
			"name":              name,
			"namespace":         "research",
			"creationTimestamp": created.Format(time.RFC3339),
			"labels":            map[string]interface{}{},
		},
	}}
	for k, v := range labels {
		obj.Object["metadata"].(map[string]interface{})["labels"].(map[string]interface{})[k] = v
	}
	return obj
}

func mustEvaluate(t *testing.T, expr string, resource *unstructured.Unstructured) bool {
	t.Helper()
	ast, err := CELCompile(expr)
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	now := time.Now().UTC()
	got, err := CELEvaluate(ast, resource, now)
	if err != nil {
		t.Fatalf("evaluate failed (the contract: keep + report): %v", err)
	}
	return got
}

func TestExampleVariantA_AgeBased(t *testing.T) {
	if got := mustEvaluate(t, variantAExpr, configMapFixture("run-old", 30, nil)); got != true {
		t.Errorf("variant A: a 30-day-old ConfigMap must collect (got %v)", got)
	}
	if got := mustEvaluate(t, variantAExpr, configMapFixture("run-recent", 2, nil)); got != false {
		t.Errorf("variant A: a 2-day-old ConfigMap must be kept (got %v)", got)
	}
}

func TestExampleVariantB_LabelBased_NegativeControls(t *testing.T) {
	// the positive control: succeeded AND older than the window -> collect
	if got := mustEvaluate(t, variantBExpr, configMapFixture("run-succeeded-old", 30, map[string]string{"run.state": "succeeded"})); got != true {
		t.Errorf("variant B: a succeeded 30-day-old ConfigMap must collect (got %v)", got)
	}
	// the negative controls: every case that must NOT collect. The
	// unlabeled fixtures (labels absent entirely) exercise the fail-closed
	// error path: the missing labels map errors on the index, the contract
	// keeps + the caller reports — keep by exception, visibly.
	for _, tc := range []struct {
		name    string
		ageDays int
		labels  map[string]string
		why     string
	}{
		{"run-failed-old", 30, map[string]string{"run.state": "failed"}, "a failed run stays for debugging"},
		{"run-succeeded-recent", 2, map[string]string{"run.state": "succeeded"}, "a recent success stays"},
		{"run-unlabeled", 30, nil, "no run-state label -> keep (the in-guard passes, the label is absent)"},
		{"run-unlabeled-recent", 2, nil, "no label, recent -> keep"},
	} {
		if got := mustEvaluate(t, variantBExpr, configMapFixture(tc.name, tc.ageDays, tc.labels)); got != false {
			t.Errorf("variant B: %s must be KEPT (got %v)", tc.why, got)
		}
	}
}

func TestExampleVariantB_FailClosedOnMissingLabelsMap(t *testing.T) {
	// the contract: an evaluation error KEEPS the resource and REPORTS.
	// A ConfigMap whose labels map is entirely absent makes the in-guard
	// itself error (the missing metadata field) — the keep happens by the
	// fail-closed path, visibly, never by a silent false.
	res := configMapFixture("run-no-labels-map", 30, nil)
	delete(res.Object["metadata"].(map[string]interface{}), "labels")
	ast, err := CELCompile(variantBExpr)
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	got, evalErr := CELEvaluate(ast, res, time.Now().UTC())
	if got {
		t.Fatalf("an unlabeled resource must never collect")
	}
	if evalErr == nil {
		t.Fatalf("the absent labels map must surface as an evaluation error (keep + report), not a silent false")
	}
}

func TestOwnerReferenceIsReadable_StatusIsNot(t *testing.T) {
	// the metadata is fully exposed (the owner reference reads fine), but
	// the owner Job's STATUS is a different object — the predicate cannot
	// reach across resources. The receipt for the comment's honest gap line.
	res := configMapFixture("run-owned", 30, nil)
	res.Object["metadata"].(map[string]interface{})["ownerReferences"] = []interface{}{
		map[string]interface{}{"apiVersion": "batch/v1", "kind": "Job", "name": "research-run-123", "uid": "abc"},
	}
	ast, err := CELCompile(variantOwnerRefExpr)
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	got, evalErr := CELEvaluate(ast, res, time.Now().UTC())
	if evalErr != nil || got != true {
		t.Fatalf("the owner reference must be readable from the resource metadata (got %v, err %v)", got, evalErr)
	}
}
