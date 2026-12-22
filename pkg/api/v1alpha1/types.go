package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced
// +kubebuilder:printcolumn:name="Phase",type="string",JSONPath=".status.phase"
// +kubebuilder:printcolumn:name="Matched",type="integer",JSONPath=".status.resourcesMatched"
// +kubebuilder:printcolumn:name="Deleted",type="integer",JSONPath=".status.resourcesDeleted"
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"

// ZenCleanerPolicy is the Schema for the zencleanerpolicies API.
type ZenCleanerPolicy struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ZenCleanerPolicySpec   `json:"spec,omitempty"`
	Status ZenCleanerPolicyStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// ZenCleanerPolicyList contains a list of ZenCleanerPolicy.
type ZenCleanerPolicyList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ZenCleanerPolicy `json:"items"`
}

// ZenCleanerPolicySpec defines the desired state of ZenCleanerPolicy.
type ZenCleanerPolicySpec struct {
	// TargetResource defines which resources the cleanup policy applies to
	TargetResource TargetResourceSpec `json:"targetResource"`

	// TTL configuration
	TTL TTLSpec `json:"ttl"`

	// Optional: Additional conditions that must be met before deletion
	Conditions *ConditionsSpec `json:"conditions,omitempty"`

	// Cleanup behavior configuration
	Behavior BehaviorSpec `json:"behavior,omitempty"`

	// EvaluationInterval is the interval between policy evaluations.
	// If not specified, uses the controller's default cleanup interval.
	// Format: duration string (e.g., "1m", "30s", "2h")
	// +optional
	EvaluationInterval *metav1.Duration `json:"evaluationInterval,omitempty"`

	// Paused indicates whether the policy evaluation is paused.
	// When true, the controller will skip evaluating this policy.
	// Defaults to false.
	Paused bool `json:"paused,omitempty"`
}

// TargetResourceSpec defines the target resource for cleanup.
type TargetResourceSpec struct {
	// API version of the target resource (e.g., "v1", "apps/v1", "batch/v1")
	APIVersion string `json:"apiVersion" yaml:"apiVersion"`

	// Kind of the target resource (e.g., "ConfigMap", "Pod", "Job", "Secret")
	Kind string `json:"kind" yaml:"kind"`

	// Optional: Namespace scope (for namespaced resources)
	// Use "*" for all namespaces, or specify a specific namespace
	Namespace string `json:"namespace,omitempty"`

	// Optional: Label selector to filter resources
	LabelSelector *metav1.LabelSelector `json:"labelSelector,omitempty"`

	// Optional: Field selector (for resources that support it)
	FieldSelector *FieldSelectorSpec `json:"fieldSelector,omitempty"`
}

// FieldSelectorSpec defines field-based selection.
type FieldSelectorSpec struct {
	// Field selector expressions
	// Example: metadata.namespace=zen-system
	MatchFields map[string]string `json:"matchFields,omitempty"`
}

// TTLSpec defines time-to-live configuration.
type TTLSpec struct {
	// Option 1: Fixed TTL (seconds after creation)
	SecondsAfterCreation *int64 `json:"secondsAfterCreation,omitempty"`

	// Option 2: Dynamic TTL from resource fields
	// JSONPath to TTL field, e.g., "spec.ttlSecondsAfterCreation"
	FieldPath string `json:"fieldPath,omitempty"`

	// Option 3: Mapped TTL based on resource field values
	// Used with fieldPath to map field values to TTL seconds
	Mappings map[string]int64 `json:"mappings,omitempty"`

	// Default TTL for mappings (used when no mapping matches)
	Default *int64 `json:"default,omitempty"`

	// Option 4: Relative to another timestamp field
	// JSONPath to timestamp field, e.g., "status.lastProcessedAt"
	RelativeTo string `json:"relativeTo,omitempty"`

	// Seconds after the relativeTo timestamp
	SecondsAfter *int64 `json:"secondsAfter,omitempty"`

	// Option 5: CEL expiry predicate (mutually exclusive with every other
	// TTL option — a policy mixing cel with any of the above is rejected at
	// validation). The expression is evaluated against two variables:
	//   resource — the matched resource as a dynamic map (field-select
	//              syntax works: resource.metadata.labels["app"], and null
	//              propagates on missing keys);
	//   now      — the evaluation timestamp (CEL timestamp type).
	// The expression MUST return a boolean; anything else is rejected at
	// validation. TRUE means the resource is expired (collect); FALSE or
	// an evaluation error means KEEP (fail closed — an error is reported
	// through the policy's refusal classes, never silent).
	// Scope law: CEL runs only on resources the policy already matched
	// (selectors and conditions apply first) — it can never widen what a
	// policy considers for deletion.
	// Example:
	//   timestamp(resource.metadata.annotations["meerkat.zen-mesh.io/last-seen-at"])
	//     < now - duration("2160h") && resource.spec.isKev == false
	CEL string `json:"cel,omitempty"`
}

// ConditionsSpec defines additional conditions for deletion.
type ConditionsSpec struct {
	// Only delete resources in specific phases/states
	Phase []string `json:"phase,omitempty"`

	// Only delete if resource has specific labels
	HasLabels []LabelCondition `json:"hasLabels,omitempty"`

	// Only delete if resource has specific annotations
	HasAnnotations []AnnotationCondition `json:"hasAnnotations,omitempty"`

	// Complex condition logic (AND)
	And []FieldCondition `json:"and,omitempty"`
}

// LabelCondition defines a label-based condition.
type LabelCondition struct {
	Key      string `json:"key"`
	Value    string `json:"value,omitempty"`
	Operator string `json:"operator,omitempty"` // Exists, Equals, In, NotIn
}

// AnnotationCondition defines an annotation-based condition.
type AnnotationCondition struct {
	Key   string `json:"key"`
	Value string `json:"value,omitempty"`
}

// FieldCondition defines a field-based condition.
type FieldCondition struct {
	FieldPath string   `json:"fieldPath"`
	Operator  string   `json:"operator"` // Equals, NotEquals, In, NotIn, Exists
	Value     string   `json:"value,omitempty"`
	Values    []string `json:"values,omitempty"`
}

// BehaviorSpec defines cleanup execution behavior.
type BehaviorSpec struct {
	// Rate limiting: max deletions per second
	MaxDeletionsPerSecond int `json:"maxDeletionsPerSecond,omitempty"`

	// Batch size: delete resources in batches
	BatchSize int `json:"batchSize,omitempty"`

	// Dry run: don't actually delete, just log
	DryRun bool `json:"dryRun,omitempty"`

	// Finalizer: NOT SUPPORTED in RC1. Policies setting this field are
	// rejected (it was historically accepted and silently ignored, which is
	// a safety trap). Admission-time rejection keeps the field honest.
	Finalizer string `json:"finalizer,omitempty"`

	// Deletion propagation policy
	PropagationPolicy string `json:"propagationPolicy,omitempty"` // Foreground, Background, Orphan

	// Grace period in seconds before force deletion
	GracePeriodSeconds *int64 `json:"gracePeriodSeconds,omitempty"`

	// AllowWorkloadDeletion is the explicit opt-in required before any
	// workload kind (Pod, Job, CronJob) may be deleted. Even with the
	// opt-in, Pods are only deletable in a terminal phase
	// (Succeeded/Failed). Defaults to false: workload kinds are refused.
	AllowWorkloadDeletion bool `json:"allowWorkloadDeletion,omitempty"`
}

// ZenCleanerPolicyStatus defines the observed state of ZenCleanerPolicy.
type ZenCleanerPolicyStatus struct {
	// Policy status phase
	Phase string `json:"phase,omitempty"` // Active, Paused, Error

	// Statistics
	ResourcesMatched int64 `json:"resourcesMatched,omitempty"`
	ResourcesDeleted int64 `json:"resourcesDeleted,omitempty"`
	ResourcesPending int64 `json:"resourcesPending,omitempty"`

	// Last cleanup run timestamp
	LastGCRun *metav1.Time `json:"lastGCRun,omitempty"`

	// Next cleanup run timestamp
	NextGCRun *metav1.Time `json:"nextGCRun,omitempty"`

	// LastCycleRefusals summarizes why matching objects were NOT deleted in
	// the most recent evaluation cycle, keyed by bounded refusal reason
	// class (see pkg/safety). Bounded to 8 entries by the controller.
	// Operators read this to answer "why was an object excluded?".
	LastCycleRefusals map[string]int64 `json:"lastCycleRefusals,omitempty"`

	// Conditions
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}
