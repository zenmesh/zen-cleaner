package validation

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/zenmesh/zen-cleaner/pkg/api/v1alpha1"
)

func TestValidatePolicy(t *testing.T) {
	tests := []struct {
		name        string
		policy      *v1alpha1.ZenCleanerPolicy
		expectError bool
	}{
		{
			name: "valid policy with fixed TTL",
			policy: &v1alpha1.ZenCleanerPolicy{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-policy",
					Namespace: "default",
				},
				Spec: v1alpha1.ZenCleanerPolicySpec{
					TargetResource: v1alpha1.TargetResourceSpec{
						APIVersion: "v1",
						Kind:       "ConfigMap",
						Namespace:  "default",
					},
					TTL: v1alpha1.TTLSpec{
						SecondsAfterCreation: int64Ptr(3600),
					},
				},
			},
			expectError: false,
		},
		{
			name: "valid policy with mapped TTL",
			policy: &v1alpha1.ZenCleanerPolicy{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-policy",
					Namespace: "default",
				},
				Spec: v1alpha1.ZenCleanerPolicySpec{
					TargetResource: v1alpha1.TargetResourceSpec{
						APIVersion: "v1",
						Kind:       "ConfigMap",
						Namespace:  "default",
					},
					TTL: v1alpha1.TTLSpec{
						FieldPath: "spec.severity",
						Mappings: map[string]int64{
							"CRITICAL": 1814400,
							"HIGH":     1209600,
						},
						Default: int64Ptr(604800),
					},
				},
			},
			expectError: false,
		},
		{
			name: "missing target resource",
			policy: &v1alpha1.ZenCleanerPolicy{
				Spec: v1alpha1.ZenCleanerPolicySpec{
					TTL: v1alpha1.TTLSpec{
						SecondsAfterCreation: int64Ptr(3600),
					},
				},
			},
			expectError: true,
		},
		{
			name: "missing TTL",
			policy: &v1alpha1.ZenCleanerPolicy{
				Spec: v1alpha1.ZenCleanerPolicySpec{
					TargetResource: v1alpha1.TargetResourceSpec{
						APIVersion: "v1",
						Kind:       "ConfigMap",
						Namespace:  "default",
					},
				},
			},
			expectError: true,
		},
		{
			name: "invalid behavior - negative rate",
			policy: &v1alpha1.ZenCleanerPolicy{
				Spec: v1alpha1.ZenCleanerPolicySpec{
					TargetResource: v1alpha1.TargetResourceSpec{
						APIVersion: "v1",
						Kind:       "ConfigMap",
						Namespace:  "default",
					},
					TTL: v1alpha1.TTLSpec{
						SecondsAfterCreation: int64Ptr(3600),
					},
					Behavior: v1alpha1.BehaviorSpec{
						MaxDeletionsPerSecond: -1,
					},
				},
			},
			expectError: true,
		},
		{
			name: "invalid propagation policy",
			policy: &v1alpha1.ZenCleanerPolicy{
				Spec: v1alpha1.ZenCleanerPolicySpec{
					TargetResource: v1alpha1.TargetResourceSpec{
						APIVersion: "v1",
						Kind:       "ConfigMap",
						Namespace:  "default",
					},
					TTL: v1alpha1.TTLSpec{
						SecondsAfterCreation: int64Ptr(3600),
					},
					Behavior: v1alpha1.BehaviorSpec{
						PropagationPolicy: "Invalid",
					},
				},
			},
			expectError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidatePolicy(tt.policy)
			if tt.expectError {
				if err == nil {
					t.Errorf("ValidatePolicy() expected error but got none")
				}
			} else {
				if err != nil {
					t.Errorf("ValidatePolicy() returned error: %v", err)
				}
			}
		})
	}
}

func int64Ptr(i int64) *int64 {
	return &i
}

// The CEL mode (option 5): mutually exclusive with every other TTL
// option, compiled at validation, and boolean-only. A broken predicate
// rejects the policy loudly — it never reaches the evaluation path.
func TestValidateTTL_CELMode(t *testing.T) {
	if err := validateTTL(&v1alpha1.TTLSpec{CEL: `timestamp(string(resource.metadata.annotations["k"])) < now - duration("2160h")`}); err != nil {
		t.Errorf("valid CEL policy rejected: %v", err)
	}

	// Mixing cel with any legacy option is rejected (ErrCELMutuallyExclusive).
	fixed := int64Ptr(60)
	mixed := []struct {
		name string
		ttl  v1alpha1.TTLSpec
	}{
		{"cel + secondsAfterCreation", v1alpha1.TTLSpec{CEL: `true`, SecondsAfterCreation: fixed}},
		{"cel + fieldPath", v1alpha1.TTLSpec{CEL: `true`, FieldPath: "spec.ttlSeconds"}},
		{"cel + relativeTo", v1alpha1.TTLSpec{CEL: `true`, RelativeTo: "status.lastProcessedAt"}},
		{"cel + secondsAfter", v1alpha1.TTLSpec{CEL: `true`, SecondsAfter: fixed}},
	}
	for _, tc := range mixed {
		err := validateTTL(&tc.ttl)
		if err == nil {
			t.Errorf("%s: mixed TTL accepted (want ErrCELMutuallyExclusive)", tc.name)
		}
	}

	// A syntactically broken expression rejects at validation.
	err := validateTTL(&v1alpha1.TTLSpec{CEL: `timestamp(`})
	if err == nil {
		t.Error("broken CEL expression accepted at validation")
	}

	// A non-boolean output rejects at validation.
	err = validateTTL(&v1alpha1.TTLSpec{CEL: `1`})
	if err == nil {
		t.Error("non-boolean CEL output accepted at validation")
	}
}
