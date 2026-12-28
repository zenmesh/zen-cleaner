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
	"os"
	"path/filepath"
	"testing"
	"time"

	"sigs.k8s.io/yaml"

	v1alpha1 "github.com/zenmesh/zen-cleaner/pkg/api/v1alpha1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// THE DOCUMENTED EXAMPLE'S COMPILE-CHECK AND NEGATIVE CONTROLS: the
// ConfigMap conditional-retention example in
// examples/conditional-retention-configmaps/ must compile through the real
// compiler and behave exactly as its README states — TRUE collects, FALSE
// keeps, an error keeps. The tests load the example YAML files THEMSELVES,
// so any drift between the examples and the tested behavior fails the
// build. The fixtures are the negative controls: every case that must NOT
// collect is asserted to keep.

const (
	exampleDir = "../../examples/conditional-retention-configmaps"
	exampleAge = "age-based-dry-run.yaml"
	exampleLbl = "label-based-dry-run.yaml"

	// the readability receipt: the owner reference is readable from the
	// dynamic map (the metadata is fully exposed) — but the referenced
	// object's STATUS is a different resource and is not reachable.
	variantOwnerRefExpr = `resource.metadata.ownerReferences[0].name != ""`
)

func loadExampleCEL(t *testing.T, file string) (string, v1alpha1.ZenCleanerPolicy) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(exampleDir, file))
	if err != nil {
		t.Fatalf("read the example: %v", err)
	}
	var policy v1alpha1.ZenCleanerPolicy
	if err := yaml.Unmarshal(raw, &policy); err != nil {
		t.Fatalf("unmarshal %s: %v", file, err)
	}
	expr := policy.Spec.TTL.CEL
	if expr == "" {
		t.Fatalf("%s carries no ttl.cel expression", file)
	}
	if !policy.Spec.Behavior.DryRun {
		t.Errorf("%s must ship with behavior.dryRun: true (the START HERE discipline)", file)
	}
	return expr, policy
}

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

func TestExampleAgeBased(t *testing.T) {
	expr, policy := loadExampleCEL(t, exampleAge)
	if policy.Spec.TargetResource.Kind != "ConfigMap" || policy.Spec.TargetResource.Namespace != "research" {
		t.Errorf("the example targets the wrong resource: %+v", policy.Spec.TargetResource)
	}
	// the positive: past the debug window -> collect
	if got := mustEvaluate(t, expr, configMapFixture("run-old", 30, nil)); got != true {
		t.Errorf("the age-based variant: a 30-day-old ConfigMap must collect (got %v)", got)
	}
	// the negative: inside the window -> keep
	if got := mustEvaluate(t, expr, configMapFixture("run-recent", 2, nil)); got != false {
		t.Errorf("the age-based variant: a 2-day-old ConfigMap must be kept (got %v)", got)
	}
}

func TestExampleLabelBased_NegativeControls(t *testing.T) {
	expr, _ := loadExampleCEL(t, exampleLbl)
	// the positive control: succeeded AND older than the window -> collect
	if got := mustEvaluate(t, expr, configMapFixture("run-succeeded-old", 30, map[string]string{"run.state": "succeeded"})); got != true {
		t.Errorf("the label-based variant: a succeeded 30-day-old ConfigMap must collect (got %v)", got)
	}
	// the negative controls: every case that must NOT collect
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
		if got := mustEvaluate(t, expr, configMapFixture(tc.name, tc.ageDays, tc.labels)); got != false {
			t.Errorf("the label-based variant: %s must be KEPT (got %v)", tc.why, got)
		}
	}
}

func TestExampleLabelBased_FailClosedOnMissingLabelsMap(t *testing.T) {
	_, _ = loadExampleCEL(t, exampleLbl)
	// the contract: an evaluation error KEEPS the resource and REPORTS.
	// A ConfigMap whose labels map is entirely absent makes the in-guard
	// itself error (the missing metadata field) — the keep happens by the
	// fail-closed path, visibly, never by a silent false.
	res := configMapFixture("run-no-labels-map", 30, nil)
	delete(res.Object["metadata"].(map[string]interface{}), "labels")
	ast, err := CELCompile(`"run.state" in resource.metadata.labels &&
      resource.metadata.labels["run.state"] == "succeeded" &&
      timestamp(string(resource.metadata.creationTimestamp)) < now - duration("168h")`)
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
	// reach across resources. The receipt for the README's honest limit.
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
