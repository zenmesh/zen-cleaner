// Copyright 2026 Zen Mesh. All rights reserved.

package scan

import (
	"strings"
	"testing"
	"time"

	ttl "github.com/zenmesh/zen-cleaner/internal/ttl"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

var now = time.Now().UTC()

func meta(ns, name string, age time.Duration, labels map[string]string, owner string) metav1.ObjectMeta {
	m := metav1.ObjectMeta{
		Namespace:         ns,
		Name:              name,
		CreationTimestamp: metav1.NewTime(now.Add(-age)),
		Labels:            labels,
		UID:               types.UID("uid-" + name),
	}
	if owner != "" {
		parts := strings.SplitN(owner, "/", 2)
		var ctrl *bool
		m.OwnerReferences = []metav1.OwnerReference{{
			APIVersion: "apps/v1", Kind: parts[0], Name: parts[1], UID: "owner-uid", Controller: ctrl,
		}}
	}
	return m
}

// ---- recipes ---------------------------------------------------------------

func TestDeadPodsRecipe(t *testing.T) {
	old := 48 * time.Hour
	pods := &corev1.PodList{Items: []corev1.Pod{
		{ObjectMeta: meta("ns1", "evicted-old", old, nil, ""), Status: corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Evicted"}},
		{ObjectMeta: meta("ns1", "fresh-succeeded", 2*time.Hour, nil, ""), Status: corev1.PodStatus{Phase: corev1.PodSucceeded}},
		{ObjectMeta: meta("ns1", "running", old, nil, ""), Status: corev1.PodStatus{Phase: corev1.PodRunning}},
		{ObjectMeta: meta("ns1", "protected", old, map[string]string{ExclusionLabel: "true"}, ""), Status: corev1.PodStatus{Phase: corev1.PodFailed}},
		{ObjectMeta: meta("ns1", "owned", old, nil, "Deployment/web"), Status: corev1.PodStatus{Phase: corev1.PodFailed}},
	}}
	cands := evalPods(pods, 24*time.Hour, now)
	if len(cands) != 2 {
		t.Fatalf("want 2 candidates (evicted-old candidate + owned review), got %d: %+v", len(cands), cands)
	}
	if cands[0].Name != "evicted-old" || cands[0].Grade != GradeCandidate {
		t.Errorf("evicted-old must be a candidate: %+v", cands[0])
	}
	if !strings.Contains(cands[0].Reason, "Evicted") {
		t.Errorf("the Evicted reason must surface: %s", cands[0].Reason)
	}
	if cands[1].Name != "owned" || cands[1].Grade != GradeReview || cands[1].Owner != "Deployment/web" {
		t.Errorf("owned pods grade review with the owner named: %+v", cands[1])
	}
}

func TestCompletedAndFailedJobs(t *testing.T) {
	old := 48 * time.Hour
	mk := func(name string, age time.Duration, complete, failed bool, owner string) batchv1.Job {
		j := batchv1.Job{ObjectMeta: meta("ns1", name, age, nil, owner)}
		if complete {
			j.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}
		}
		if failed {
			j.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue}}
		}
		return j
	}
	jobs := &batchv1.JobList{Items: []batchv1.Job{
		mk("done-old", old, true, false, ""),
		mk("done-fresh", time.Hour, true, false, ""),
		mk("failed-old", old, false, true, ""),
		mk("running-old", old, false, false, ""),
	}}
	completed := evalJobs(jobs, 24*time.Hour, now, RecipeCompletedJobs)
	if len(completed) != 1 || completed[0].Name != "done-old" || completed[0].Grade != GradeCandidate {
		t.Fatalf("completed-jobs: want exactly done-old as candidate, got %+v", completed)
	}
	failed := evalJobs(jobs, 24*time.Hour, now, RecipeFailedJobs)
	if len(failed) != 1 || failed[0].Name != "failed-old" {
		t.Fatalf("failed-jobs: want exactly failed-old, got %+v", failed)
	}
}

func TestEmptyReplicaSets(t *testing.T) {
	old := 48 * time.Hour
	zero := int32(0)
	one := int32(1)
	rss := &appsv1.ReplicaSetList{Items: []appsv1.ReplicaSet{
		{ObjectMeta: meta("ns1", "bare-empty", old, nil, ""), Spec: appsv1.ReplicaSetSpec{Replicas: &zero}},
		{ObjectMeta: meta("ns1", "owned-empty", old, nil, "Deployment/web"), Spec: appsv1.ReplicaSetSpec{Replicas: &zero}},
		{ObjectMeta: meta("ns1", "scaled-one", old, nil, ""), Spec: appsv1.ReplicaSetSpec{Replicas: &one}},
		{ObjectMeta: meta("ns1", "nil-replicas", old, nil, "")}, // defaults to 1 — never empty
	}}
	cands := evalReplicaSets(rss, 24*time.Hour, now)
	if len(cands) != 2 {
		t.Fatalf("want 2 (bare-empty candidate + owned-empty review), got %d", len(cands))
	}
	if cands[0].Grade != GradeCandidate {
		t.Errorf("bare-empty must be candidate: %+v", cands[0])
	}
	if cands[1].Grade != GradeReview || !strings.Contains(cands[1].Reason, "Deployment/web") {
		t.Errorf("owned-empty must review with the owner: %+v", cands[1])
	}
}

// ---- the reference sets -----------------------------------------------------

func TestReferenceSetFromPod(t *testing.T) {
	refs := NewReferenceSet()
	pod := &corev1.Pod{
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{
				EnvFrom: []corev1.EnvFromSource{{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "cm-envfrom"}}}},
				Env: []corev1.EnvVar{{
					ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "sec-env"}}},
				}},
			}},
			InitContainers: []corev1.Container{{
				Env: []corev1.EnvVar{{
					ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "cm-init"}}},
				}},
			}},
			Volumes: []corev1.Volume{
				{VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "cm-vol"}}}},
				{VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "sec-vol"}}},
				{VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{
					{ConfigMap: &corev1.ConfigMapProjection{LocalObjectReference: corev1.LocalObjectReference{Name: "cm-proj"}}},
					{Secret: &corev1.SecretProjection{LocalObjectReference: corev1.LocalObjectReference{Name: "sec-proj"}}},
				}}}},
			},
			ImagePullSecrets: []corev1.LocalObjectReference{{Name: "pull-sec"}},
		},
	}
	refs.AddPod(pod)
	for _, cm := range []string{"cm-envfrom", "cm-init", "cm-vol", "cm-proj"} {
		if !refs.ConfigMaps[cm] {
			t.Errorf("configmap %s not recorded as referenced", cm)
		}
	}
	for _, s := range []string{"sec-env", "sec-vol", "sec-proj", "pull-sec"} {
		if !refs.Secrets[s] {
			t.Errorf("secret %s not recorded as referenced", s)
		}
	}
}

func TestUnreferencedMetadataAlwaysReview(t *testing.T) {
	old := 48 * time.Hour
	objs := []metav1.Object{
		&corev1.ConfigMap{ObjectMeta: meta("ns1", "unref", old, nil, "")},
		&corev1.ConfigMap{ObjectMeta: meta("ns1", "ref", old, nil, "")},
		&corev1.ConfigMap{ObjectMeta: meta("ns1", "excluded", old, map[string]string{ExclusionLabel: "true"}, "")},
	}
	refs := NewReferenceSet()
	refs.ConfigMaps["ref"] = true
	cands, excl := evalUnreferencedMetadata("ConfigMap", objs, refs, 24*time.Hour, now, RecipeUnreferencedConfigMaps)
	if len(cands) != 1 || cands[0].Name != "unref" || cands[0].Grade != GradeReview {
		t.Fatalf("want exactly the unreferenced review candidate, got %+v", cands)
	}
	if !strings.Contains(cands[0].Reason, "references can exist outside") {
		t.Errorf("the honesty clause must be in the reason: %s", cands[0].Reason)
	}
	if len(excl) != 1 || excl[0].Name != "excluded" {
		t.Fatalf("the exclusion label must be counted excluded: %+v", excl)
	}
}

// ---- law 2: the metadata-only guarantee -------------------------------------

// TestSecretsAndConfigMapsHaveNoTypedView routes to the source-contract
// test (the shape guarantee: the Secret/ConfigMap branches of listKind
// carry no typed full-object view, so no code path in this package can
// read Secret values — they are never received, not merely not printed).
func TestSecretsAndConfigMapsHaveNoTypedView(t *testing.T) {
	t.Run("source-contract", TestListKindSourceContract)
}

// ---- law 5: the verdict-drift conformance -----------------------------------

// TestAgeLawConformance runs the SAME fixtures through the scan's age law
// and through the controller's ttl evaluator with the emitted policy's
// Spec{SecondsAfterCreation} — the two paths must agree on every object
// (the law-5 conformance the scan ticket mandates).
func TestAgeLawConformance(t *testing.T) {
	olderThan := 24 * time.Hour
	fixtures := []struct {
		name string
		age  time.Duration
	}{
		{"one-minute-old", time.Minute},
		{"just-under", 23 * time.Hour},
		{"just-over", 25 * time.Hour},
		{"week-old", 168 * time.Hour},
	}
	for _, f := range fixtures {
		obj := &corev1.ConfigMap{ObjectMeta: meta("ns1", f.name, f.age, nil, "")}
		// scan's path
		secs, old := ageOK(obj, olderThan, now)
		// the controller's path (the emitted policy's ttl spec)
		spec := &ttl.Spec{SecondsAfterCreation: &[]int64{int64(olderThan.Seconds())}[0]}
		un := cmUnstructured(obj)
		expired, err := ttl.IsExpired(un, spec)
		if err != nil {
			t.Fatalf("%s: ttl evaluator: %v", f.name, err)
		}
		if expired != old {
			t.Fatalf("%s: VERDICT DRIFT — scan=%v ttl=%v", f.name, old, expired)
		}
		if expired && secs < int64(olderThan.Seconds()) {
			t.Fatalf("%s: age accounting wrong", f.name)
		}
	}
}

// TestEmitByteIdentity: same group rendered twice is byte-identical (the
// idempotence law).
func TestEmitByteIdentity(t *testing.T) {
	g := EmitGroup{
		Kind: "Pod", Namespace: "ns1", KindAPIVersion: "v1", TTLSeconds: 86400,
		Candidates: []Candidate{
			{Namespace: "ns1", Kind: "Pod", Name: "a", Age: "2d", Recipe: "dead-pods", Grade: GradeCandidate, Reason: "r"},
			{Namespace: "ns1", Kind: "Pod", Name: "b", Age: "3d", Recipe: "dead-pods", Grade: GradeCandidate, Reason: "r"},
		},
		labels: map[string]map[string]string{
			"ns1/Pod/a": {"app": "worker"},
			"ns1/Pod/b": {"app": "worker"},
		},
	}
	first := RenderPolicies(&g)
	for i := 0; i < 5; i++ {
		if again := RenderPolicies(&g); again != first {
			t.Fatal("emit is not byte-identical across repeat renders")
		}
	}
	if !strings.Contains(first, "dryRun: true") || !strings.Contains(first, "allowWorkloadDeletion: true") {
		t.Fatalf("the pod policy must carry dryRun + the workload opt-in:\n%s", first)
	}
	if !strings.Contains(first, "conditions:") || !strings.Contains(first, "- Succeeded") {
		t.Fatalf("the pod policy must carry the phase conditions:\n%s", first)
	}
}
