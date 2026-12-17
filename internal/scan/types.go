// Copyright 2026 Zen Mesh. All rights reserved.

// Package scan implements zen-cleaner's read-only cluster scan: a policy
// generator with a report attached (the 12-17 scan ticket). It lists
// candidate objects the controller's ZenCleanerPolicy reconciliation
// could enforce — and emits dryRun-only policy YAML — WITHOUT ever
// deleting, patching, or requiring the controller to be installed.
//
// The laws this package is built around (do not drift):
//   - read-only, always (the only write is a local file the user redirects);
//   - Secret/ConfigMap objects are listed METADATA-ONLY (the metadata
//     client never receives their values — not merely not printed);
//   - unlistable kinds/namespaces are honest skips, never silent zeros;
//   - the exclusion label and ownerReferences are respected and counted;
//   - recipe verdicts share the controller's age law (ttl.SecondsAfterCreation
//     semantics) so an emitted policy enforces exactly what scan reported;
//   - AI-first: no prompts, deterministic output.
package scan

// SchemaV1 is the versioned JSON report schema (`-o json`).
const SchemaV1 = "zen-cleaner.scan/v1"

// Grade classifies the recipe verdict: candidate = safe to enforce with
// the emitted policy; review = the human (or agent) must look — the scan
// cannot prove the object is safe to expire.
type Grade string

const (
	GradeCandidate Grade = "candidate"
	GradeReview    Grade = "review"
)

// ExclusionLabel marks an object that scan (and the controller's
// operator guidance) must never propose for expiry.
const ExclusionLabel = "zen-cleaner.zen-mesh.io/exclude"

// Candidate is one object the scan proposes.
type Candidate struct {
	Namespace  string `json:"namespace"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	AgeSeconds int64  `json:"ageSeconds"`
	Age        string `json:"age"`
	Recipe     string `json:"recipe"`
	Grade      Grade  `json:"grade"`
	Reason     string `json:"reason"`
	// Owner names the owning controller object ("Deployment/web") when the
	// candidate carries an ownerReference — owned objects are graded
	// review, never silently proposed as orphans.
	Owner string `json:"owner,omitempty"`
}

// Excluded counts objects that WOULD have matched a recipe but are
// protected: the exclusion label, or a cluster-managed object the
// controller cannot own (kube-root-ca.crt, ServiceAccount tokens).
type Excluded struct {
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Reason    string `json:"reason"`
}

// Skipped is an honest partial-result entry: a (namespace, kind) the scan
// could not observe (RBAC or otherwise). Absence of data is not zero.
type Skipped struct {
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Reason    string `json:"reason"`
}

// Summary is the shareable footer (table) and the machine count block (JSON).
type Summary struct {
	TotalCandidates   int            `json:"totalCandidates"`
	PerRecipe         map[string]int `json:"perRecipe"`
	Excluded          int            `json:"excluded"`
	SkippedProbes     int            `json:"skippedProbes"`
	ScannedNamespaces int            `json:"scannedNamespaces"`
	ScannedObjects    int            `json:"scannedObjects"`
	Truncated         bool           `json:"truncated"`
}

// Report is the full scan result (the JSON schema root with -o json).
type Report struct {
	Schema         string      `json:"schema"`
	GeneratedAt    string      `json:"generatedAt"`
	Context        string      `json:"context"`
	NamespaceScope string      `json:"namespaceScope"`
	OlderThan      string      `json:"olderThan"`
	Recipes        []string    `json:"recipes"`
	Candidates     []Candidate `json:"candidates"`
	Excluded       []Excluded  `json:"excluded"`
	Skipped        []Skipped   `json:"skipped"`
	Truncated      bool        `json:"truncated"`
	ContinueToken  string      `json:"continueToken,omitempty"`
	Summary        Summary     `json:"summary"`
}
