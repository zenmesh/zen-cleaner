// Copyright 2026 Zen Mesh. All rights reserved.

package scan

// The explain fact sheet (the 12-18 MCP ticket's explain_candidate):
// WHY one object grades the way it does — by running the object through
// the SAME evaluators the scan uses (no second implementation, no
// drift). Facts only: existence, exclusion status, owner, age vs the
// recipe TTL, terminal state, the reference checks and their limits.
// A missing or unreadable object is an honest result, not an error.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// ExplainSchema is the versioned explain document (`zen-cleaner.explain/v1`).
const ExplainSchema = "zen-cleaner.explain/v1"

// ExplainResult is the fact sheet.
type ExplainResult struct {
	Schema      string `json:"schema"`
	Exists      bool   `json:"exists"`
	Note        string `json:"note,omitempty"`
	Kind        string `json:"kind"`
	Namespace   string `json:"namespace"`
	Name        string `json:"name"`
	Recipe      string `json:"recipe"`
	AgeSeconds  int64  `json:"ageSeconds,omitempty"`
	Age         string `json:"age,omitempty"`
	Excluded    bool   `json:"excluded,omitempty"`
	ExclReason  string `json:"exclusionReason,omitempty"`
	Owner       string `json:"owner,omitempty"`
	Terminal    string `json:"terminalState,omitempty"`
	Referenced  *bool  `json:"referencedInNamespace,omitempty"`
	RefLimits   string `json:"referenceCheckLimits,omitempty"`
	Grade       string `json:"grade,omitempty"`
	GradeReason string `json:"gradeReason,omitempty"`
}

// Explain renders the fact sheet for one object as deterministic JSON
// text. Unknown kinds/recipes are UsageErrors; API failures are
// RemoteErrors; NotFound is an honest Exists=false result.
func Explain(ctx context.Context, clients *Clients, kind, ns, name, recipe string, olderThan time.Duration) (string, error) {
	res := ExplainResult{
		Schema:    ExplainSchema,
		Kind:      kind,
		Namespace: ns,
		Name:      name,
		Recipe:    recipe,
	}
	known := false
	for _, r := range AllRecipeNames() {
		if string(r) == recipe {
			known = true
		}
	}
	if !known {
		return "", &UsageError{msg: fmt.Sprintf("unknown recipe %q (valid: %v)", recipe, AllRecipeNames())}
	}
	switch kind {
	case "Pod", "Job", "ReplicaSet", "ConfigMap", "Secret":
	default:
		return "", &UsageError{msg: fmt.Sprintf("kind %q is not a scan kind (the recipe vocabulary is closed)", kind)}
	}

	// the one-object fetch through the SAME client discipline (metadata
	// Get for CM/Secret — values never received; typed Get for the status
	// kinds)
	found, typed, err := fetchOne(ctx, clients, kind, ns, name)
	if err != nil {
		if isNotFoundErr(err) {
			res.Exists = false
			res.Note = "the object does not exist (or the identity cannot see it — absence of data is not zero)"
			return renderExplain(res)
		}
		if IsForbidden(err) {
			return "", &RemoteError{cause: fmt.Errorf("read %s/%s/%s: no permission (Forbidden) — absence of data is not zero", strings.ToLower(kind), ns, name)}
		}
		return "", &RemoteError{cause: fmt.Errorf("read %s/%s/%s: %w", strings.ToLower(kind), ns, name, err)}
	}
	res.Exists = true

	if reason := excludedReasonMeta(found, kind); reason != "" {
		res.Excluded = true
		res.ExclReason = reason
	}
	res.Owner = ownerName(found)

	// the reference checks (CM/Secret recipes) with their limits; the
	// same reference set feeds the metadata evaluator below
	var refs *ReferenceSet
	var refSkips []Skipped
	if kind == "ConfigMap" || kind == "Secret" {
		refs, refSkips = buildReferenceSet(ctx, clients, ns)
		refMap := refs.ConfigMaps
		if kind == "Secret" {
			refMap = refs.Secrets
		}
		referenced := refMap[name]
		res.Referenced = &referenced
		res.RefLimits = "references are checked in-namespace only (Pod volumes/env/envFrom/imagePullSecrets, Ingress TLS, ServiceAccount bindings); references from other namespaces are not visible"
		if len(refSkips) > 0 {
			parts := make([]string, 0, len(refSkips))
			for _, sk := range refSkips {
				parts = append(parts, sk.Kind+" ("+sk.Reason+")")
			}
			res.RefLimits += "; skipped probes: " + strings.Join(parts, ", ")
		}
	}

	// the grade: the SAME evaluators, the one-object form (no second
	// implementation — no drift)
	now := time.Now().UTC()
	var cands []Candidate
	switch t := typed.(type) {
	case *corev1.PodList:
		if found != nil {
			if pod, ok := found.(*corev1.Pod); ok {
				if pod.Status.Phase != "" {
					res.Terminal = string(pod.Status.Phase)
				}
			}
		}
		cands = evalPods(t, olderThan, now)
	case *batchv1.JobList:
		cands = evalJobs(t, olderThan, now, RecipeName(recipe))
	case *appsv1.ReplicaSetList:
		cands = evalReplicaSets(t, olderThan, now)
	default:
		// the metadata kinds: the shared evaluator over the one object
		c, _ := evalUnreferencedMetadata(kind, []metav1.Object{found}, refs, olderThan, now, RecipeName(recipe))
		cands = c
	}
	age := now.Sub(found.GetCreationTimestamp().Time)
	res.AgeSeconds = int64(age.Seconds())
	res.Age = humanAge(res.AgeSeconds)
	if len(cands) == 1 {
		res.Grade = string(cands[0].Grade)
		res.GradeReason = cands[0].Reason
	} else {
		res.Grade = "not-a-candidate"
		res.GradeReason = "the recipe's conditions do not hold for this object at this TTL (age, terminal state, references, or protections)"
	}
	return renderExplain(res)
}

func renderExplain(res ExplainResult) (string, error) {
	b, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return "", &TransportError{cause: err}
	}
	return string(b), nil
}

// fetchOne reads one object through the RIGHT client: ConfigMap/Secret
// via the METADATA client (values never received), Pod/Job/ReplicaSet
// via the typed client (the status the evaluators need). Returns the
// object as metav1.Object plus the typed list wrapper for the evaluators
// (nil for the metadata kinds).
func fetchOne(ctx context.Context, c *Clients, kind, ns, name string) (metav1.Object, any, error) {
	switch kind {
	case "Secret":
		o, err := c.Metadata.Resource(schema.GroupVersionResource{Group: "", Version: "v1", Resource: "secrets"}).Namespace(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, nil, err
		}
		return o, nil, nil
	case "ConfigMap":
		o, err := c.Metadata.Resource(schema.GroupVersionResource{Group: "", Version: "v1", Resource: "configmaps"}).Namespace(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, nil, err
		}
		return o, nil, nil
	case "Pod":
		o, err := c.Typed.CoreV1().Pods(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, nil, err
		}
		return o, &corev1.PodList{Items: []corev1.Pod{*o}}, nil
	case "Job":
		o, err := c.Typed.BatchV1().Jobs(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, nil, err
		}
		return o, &batchv1.JobList{Items: []batchv1.Job{*o}}, nil
	case "ReplicaSet":
		o, err := c.Typed.AppsV1().ReplicaSets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, nil, err
		}
		return o, &appsv1.ReplicaSetList{Items: []appsv1.ReplicaSet{*o}}, nil
	}
	return nil, nil, &UsageError{msg: fmt.Sprintf("kind %q is not a scan kind (the recipe vocabulary is closed)", kind)}
}

// IsForbidden reports whether the error is the API server's Forbidden
// (the honest-skip class).
func IsForbidden(err error) bool {
	return strings.Contains(err.Error(), "forbidden") || strings.Contains(err.Error(), "Forbidden")
}

func isNotFoundErr(err error) bool {
	return strings.Contains(err.Error(), "not found")
}
