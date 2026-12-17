// Copyright 2026 Zen Mesh. All rights reserved.

package scan

import (
	"fmt"
	"sort"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// THE RECIPES (v1 — the 12-17 scan ticket): only kinds the controller
// already validates end-to-end. A recipe is a named matcher with a
// grade; the grade carries the honesty:
//
//   candidate — the object's expiry is exactly what an emitted policy
//               (secondsAfterCreation, shared labels) would enforce;
//   review    — the scan cannot prove the object is safe to expire
//               (unreferenced-by-what-we-can-see, owned, terminal-state
//               objects a policy must target more narrowly).

// RecipeName is the closed recipe vocabulary v1.
type RecipeName string

const (
	RecipeCompletedJobs          RecipeName = "completed-jobs"
	RecipeFailedJobs             RecipeName = "failed-jobs"
	RecipeDeadPods               RecipeName = "dead-pods"
	RecipeEmptyReplicaSets       RecipeName = "empty-replicasets"
	RecipeUnreferencedConfigMaps RecipeName = "unreferenced-configmaps"
	RecipeUnreferencedSecrets    RecipeName = "unreferenced-secrets"
)

// RecipeKinds maps every recipe to the kinds it probes (the kinds the
// controller validates end-to-end).
var RecipeKinds = map[RecipeName][]string{
	RecipeCompletedJobs:          {"Job"},
	RecipeFailedJobs:             {"Job"},
	RecipeDeadPods:               {"Pod"},
	RecipeEmptyReplicaSets:       {"ReplicaSet"},
	RecipeUnreferencedConfigMaps: {"ConfigMap"},
	RecipeUnreferencedSecrets:    {"Secret"},
}

// AllRecipeNames returns the recipe names, sorted (deterministic help and
// default order).
func AllRecipeNames() []string {
	out := make([]string, 0, len(RecipeKinds))
	for name := range RecipeKinds {
		out = append(out, string(name))
	}
	sort.Strings(out)
	return out
}

// ParseRecipes splits and validates the --recipe value ("a,b"); an empty
// value means all recipes.
func ParseRecipes(spec string) ([]RecipeName, error) {
	if strings.TrimSpace(spec) == "" {
		return AllRecipeNamesConverted(), nil
	}
	parts := strings.Split(spec, ",")
	seen := map[RecipeName]bool{}
	out := make([]RecipeName, 0, len(parts))
	for _, p := range parts {
		name := RecipeName(strings.TrimSpace(p))
		if _, ok := RecipeKinds[name]; !ok {
			return nil, fmt.Errorf("unknown recipe %q (valid: %s)", p, strings.Join(AllRecipeNames(), ", "))
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

func AllRecipeNamesConverted() []RecipeName {
	names := AllRecipeNames()
	out := make([]RecipeName, len(names))
	for i, n := range names {
		out[i] = RecipeName(n)
	}
	return out
}

// ageOK applies the shared age law: creationTimestamp + olderThan (the
// exact semantics of ttl.Spec{SecondsAfterCreation} the controller
// enforces — the emitted policy reproduces scan's age gate by
// construction).
func ageOK(obj metav1.Object, olderThan time.Duration, now time.Time) (int64, bool) {
	created := obj.GetCreationTimestamp().Time
	age := now.Sub(created)
	if age < olderThan {
		return int64(age.Seconds()), false
	}
	return int64(age.Seconds()), true
}

// ownerName renders the first ownerReference ("Kind/name") or "".
func ownerName(obj metav1.Object) string {
	refs := obj.GetOwnerReferences()
	if len(refs) == 0 {
		return ""
	}
	return refs[0].Kind + "/" + refs[0].Name
}

// ExcludedReason reports the cluster-managed/protected classes scan
// never proposes (counted separately, never silent).
func excludedReason(obj metav1.Object, kind string) string {
	labels := obj.GetLabels()
	if labels[ExclusionLabel] == "true" {
		return "exclude label (" + ExclusionLabel + "=true)"
	}
	switch kind {
	case "ConfigMap":
		if obj.GetName() == "kube-root-ca.crt" {
			return "kube-root-ca.crt is cluster-managed (recreated by the control plane)"
		}
	case "Secret":
		if s, ok := obj.(*corev1.Secret); ok && s.Type == corev1.SecretTypeServiceAccountToken {
			return "ServiceAccount token (cluster-managed lifecycle)"
		}
	}
	return ""
}

// ---- kind adapters -------------------------------------------------------

// evalJobs returns candidates for completed-jobs / failed-jobs.
func evalJobs(jobs *batchv1.JobList, olderThan time.Duration, now time.Time, recipe RecipeName) []Candidate {
	out := []Candidate{}
	for i := range jobs.Items {
		job := &jobs.Items[i]
		if r := excludedReason(job, "Job"); r != "" {
			continue // caller counts excluded separately
		}
		terminal := ""
		for _, c := range job.Status.Conditions {
			if c.Status != corev1.ConditionTrue {
				continue
			}
			switch c.Type {
			case batchv1.JobComplete:
				terminal = "completed"
			case batchv1.JobFailed:
				terminal = "failed"
			}
		}
		switch recipe {
		case RecipeCompletedJobs:
			if terminal != "completed" {
				continue
			}
		case RecipeFailedJobs:
			if terminal != "failed" {
				continue
			}
		default:
			continue
		}
		secs, old := ageOK(job, olderThan, now)
		if !old {
			continue
		}
		grade := GradeCandidate
		owner := ownerName(job)
		reason := fmt.Sprintf("terminal %s Job, older than the TTL", terminal)
		if owner != "" {
			grade = GradeReview
			reason += fmt.Sprintf(" (owned by %s — reviewing keeps the owner's history)", owner)
		}
		out = append(out, candidateFrom(job, "Job", secs, recipe, grade, reason, owner))
	}
	return out
}

// evalPods returns candidates for dead-pods (Failed/Succeeded incl.
// Evicted — an Evicted pod is phase Failed with reason Evicted).
func evalPods(pods *corev1.PodList, olderThan time.Duration, now time.Time) []Candidate {
	out := []Candidate{}
	for i := range pods.Items {
		pod := &pods.Items[i]
		if r := excludedReason(pod, "Pod"); r != "" {
			continue
		}
		phase := pod.Status.Phase
		if phase != corev1.PodFailed && phase != corev1.PodSucceeded {
			continue
		}
		secs, old := ageOK(pod, olderThan, now)
		if !old {
			continue
		}
		detail := string(phase)
		if pod.Status.Reason != "" {
			detail = fmt.Sprintf("%s (%s)", phase, pod.Status.Reason)
		}
		owner := ownerName(pod)
		grade := GradeCandidate
		reason := fmt.Sprintf("terminal pod: %s, older than the TTL", detail)
		if owner != "" {
			grade = GradeReview
			reason += fmt.Sprintf(" (owned by %s)", owner)
		}
		out = append(out, candidateFrom(pod, "Pod", secs, RecipeDeadPods, grade, reason, owner))
	}
	return out
}

// evalReplicaSets returns candidates for empty-replicasets: 0 desired /
// 0 ready. A bare scaled-to-zero RS is a candidate; an RS owned by a
// controller (rollout history) is graded review with its owner named.
func evalReplicaSets(rss *appsv1.ReplicaSetList, olderThan time.Duration, now time.Time) []Candidate {
	out := []Candidate{}
	for i := range rss.Items {
		rs := &rss.Items[i]
		if r := excludedReason(rs, "ReplicaSet"); r != "" {
			continue
		}
		desired := int32(0)
		if rs.Spec.Replicas != nil {
			desired = *rs.Spec.Replicas
		} else {
			// a missing replicas field defaults to 1 — never "empty"
			continue
		}
		if desired != 0 || rs.Status.ReadyReplicas != 0 {
			continue
		}
		secs, old := ageOK(rs, olderThan, now)
		if !old {
			continue
		}
		owner := ownerName(rs)
		grade := GradeCandidate
		reason := "0 desired / 0 ready, older than the TTL"
		if owner != "" {
			grade = GradeReview
			reason = fmt.Sprintf("0 desired / 0 ready (rollout history of %s) — review before enforcing", owner)
		}
		out = append(out, candidateFrom(rs, "ReplicaSet", secs, RecipeEmptyReplicaSets, grade, reason, owner))
	}
	return out
}

// ---- the reference sets (unreferenced-configmaps / unreferenced-secrets) -

// ReferenceSet is everything in one namespace that REFERENCES config
// data: pod volumes/env/envFrom/imagePullSecrets, Ingress TLS secret
// names, ServiceAccount secret bindings. Built from the kinds whose
// specs are safe to read (pods never carry Secret VALUES — only names).
type ReferenceSet struct {
	ConfigMaps map[string]bool
	Secrets    map[string]bool
}

func NewReferenceSet() *ReferenceSet {
	return &ReferenceSet{ConfigMaps: map[string]bool{}, Secrets: map[string]bool{}}
}

// AddPod records every configMap/secret NAME a pod references. Pod specs
// carry references (names), never Secret values.
func (rs *ReferenceSet) AddPod(pod *corev1.Pod) {
	for _, v := range pod.Spec.Volumes {
		if v.ConfigMap != nil {
			rs.ConfigMaps[v.ConfigMap.Name] = true
		}
		if v.Secret != nil {
			rs.Secrets[v.Secret.SecretName] = true
		}
		if v.Projected != nil {
			for _, s := range v.Projected.Sources {
				if s.ConfigMap != nil {
					rs.ConfigMaps[s.ConfigMap.Name] = true
				}
				if s.Secret != nil {
					rs.Secrets[s.Secret.Name] = true
				}
			}
		}
	}
	for _, c := range append(append([]corev1.Container{}, pod.Spec.Containers...), pod.Spec.InitContainers...) {
		for _, e := range c.EnvFrom {
			if e.ConfigMapRef != nil {
				rs.ConfigMaps[e.ConfigMapRef.Name] = true
			}
			if e.SecretRef != nil {
				rs.Secrets[e.SecretRef.Name] = true
			}
		}
		for _, e := range c.Env {
			if e.ValueFrom == nil {
				continue
			}
			if e.ValueFrom.ConfigMapKeyRef != nil {
				rs.ConfigMaps[e.ValueFrom.ConfigMapKeyRef.Name] = true
			}
			if e.ValueFrom.SecretKeyRef != nil {
				rs.Secrets[e.ValueFrom.SecretKeyRef.Name] = true
			}
		}
	}
	for _, s := range pod.Spec.ImagePullSecrets {
		rs.Secrets[s.Name] = true
	}
}

// AddIngress records Ingress TLS secret names (networking/v1).
func (rs *ReferenceSet) AddIngress(ing *networkingv1.Ingress) {
	for _, tls := range ing.Spec.TLS {
		if tls.SecretName != "" {
			rs.Secrets[tls.SecretName] = true
		}
	}
}

// AddServiceAccount records SA-bound secret names (the SA token
// lifecycle) and docker-config secrets pulled through the SA.
func (rs *ReferenceSet) AddServiceAccount(sa *corev1.ServiceAccount) {
	for _, o := range sa.Secrets {
		rs.Secrets[o.Name] = true
	}
	for _, s := range sa.ImagePullSecrets {
		rs.Secrets[s.Name] = true
	}
}

// evalUnreferencedMetadata evaluates metadata-only ConfigMap/Secret
// listings against the namespace's ReferenceSet. ALWAYS grade review:
// references can exist outside what scan reads (the output says so).
func evalUnreferencedMetadata(kind string, objs []metav1.Object, refs *ReferenceSet, olderThan time.Duration, now time.Time, recipe RecipeName) (candidates []Candidate, excluded []Excluded) {
	candidates = []Candidate{}
	excluded = []Excluded{}
	for _, obj := range objs {
		if reason := excludedReasonMeta(obj, kind); reason != "" {
			excluded = append(excluded, Excluded{Namespace: obj.GetNamespace(), Kind: kind, Name: obj.GetName(), Reason: reason})
			continue
		}
		secs, old := ageOK(obj, olderThan, now)
		if !old {
			continue
		}
		var refMap map[string]bool
		what := "Pod"
		if kind == "ConfigMap" {
			refMap = refs.ConfigMaps
		} else {
			refMap = refs.Secrets
			what = "Pod, Ingress TLS, ServiceAccount"
		}
		if refMap[obj.GetName()] {
			continue
		}
		owner := ownerName(obj)
		reason := fmt.Sprintf("no reference found in %s (references can exist outside %s — verify before applying)", what, what)
		candidates = append(candidates, candidateFrom(obj, kind, secs, recipe, GradeReview, reason, owner))
	}
	return candidates, excluded
}

// excludedReasonMeta is the metadata-only variant (Secret type needs the
// typed object; metadata paths use labels/name only — SA-token secrets
// are excluded by the caller via the typed list).
func excludedReasonMeta(obj metav1.Object, kind string) string {
	labels := obj.GetLabels()
	if labels[ExclusionLabel] == "true" {
		return "exclude label (" + ExclusionLabel + "=true)"
	}
	if kind == "ConfigMap" && obj.GetName() == "kube-root-ca.crt" {
		return "kube-root-ca.crt is cluster-managed (recreated by the control plane)"
	}
	return ""
}

// candidateFrom builds the Candidate (labels never leave the package —
// they drive emit selectors internally).
func candidateFrom(obj metav1.Object, kind string, ageSeconds int64, recipe RecipeName, grade Grade, reason, owner string) Candidate {
	return Candidate{
		Namespace:  obj.GetNamespace(),
		Kind:       kind,
		Name:       obj.GetName(),
		AgeSeconds: ageSeconds,
		Age:        humanAge(ageSeconds),
		Recipe:     string(recipe),
		Grade:      grade,
		Reason:     reason,
		Owner:      owner,
	}
}

// humanAge renders the table's AGE column (deterministic, coarse).
func humanAge(seconds int64) string {
	d := time.Duration(seconds) * time.Second
	switch {
	case d >= 365*24*time.Hour:
		return fmt.Sprintf("%.0fy", d.Hours()/24/365)
	case d >= 24*time.Hour:
		return fmt.Sprintf("%.0fd", d.Hours()/24)
	case d >= time.Hour:
		return fmt.Sprintf("%.0fh", d.Hours())
	case d >= time.Minute:
		return fmt.Sprintf("%.0fm", d.Minutes())
	default:
		return fmt.Sprintf("%.0fs", d.Seconds())
	}
}
