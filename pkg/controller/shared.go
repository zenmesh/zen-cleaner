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
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"

	"github.com/zenmesh/zen-cleaner/internal/backoff"
	cleanerlog "github.com/zenmesh/zen-cleaner/internal/logging"
	"github.com/zenmesh/zen-cleaner/internal/ratelimiter"
	cleanerttl "github.com/zenmesh/zen-cleaner/internal/ttl"
	"github.com/zenmesh/zen-cleaner/pkg/api/v1alpha1"
	"github.com/zenmesh/zen-cleaner/pkg/config"
	cleanererrors "github.com/zenmesh/zen-cleaner/pkg/errors"
)

var (
	// ErrNoDeleter indicates no deleter was provided.
	ErrNoDeleter = errors.New("no deleter provided")

	// ErrResourceInformerCacheSyncFailed indicates resource informer cache sync failed.
	ErrResourceInformerCacheSyncFailed = errors.New("failed to sync resource informer cache")
)

// Constants for deletion reasons and error types.
const (
	// ReasonTTLExpired indicates that a resource's TTL has expired.
	ReasonTTLExpired = "ttl_expired"

	// ReasonNotExpired indicates that a resource's TTL has not expired.
	ReasonNotExpired = "not_expired"

	// ReasonNoTTL indicates that TTL could not be calculated.
	ReasonNoTTL = "no_ttl"

	// ReasonCELExpired indicates that the policy's CEL expiry predicate
	// evaluated TRUE for the resource.
	ReasonCELExpired = "cel_expired"

	// ReasonCELError indicates that the CEL expiry predicate could not be
	// evaluated for this resource (a runtime error). The resource is
	// KEPT (fail closed) and the reason surfaces through the policy's
	// refusal classes.
	ReasonCELError = "cel_eval_error"

	// ReasonConditionNotMet indicates that a resource does not meet the deletion conditions.
	ReasonConditionNotMet = "condition_not_met"

	// DefaultCleanupInterval is the default interval for cleanup runs.
	DefaultCleanupInterval = 1 * time.Minute

	// DefaultMaxDeletionsPerSecond is the default rate limit.
	DefaultMaxDeletionsPerSecond = 10

	// DefaultBatchSize is the default batch size for deletions.
	DefaultBatchSize = 50

	// DefaultCacheSyncTimeout is the default timeout for cache synchronization.
	DefaultCacheSyncTimeout = 30 * time.Second

	// ErrorTypeEvaluationFailed indicates that policy evaluation failed.
	ErrorTypeEvaluationFailed = "evaluation_failed"
)

// Constants for deletion propagation policies.
const (
	// PropagationPolicyForeground indicates foreground deletion propagation.
	PropagationPolicyForeground = "Foreground"

	// PropagationPolicyBackground indicates background deletion propagation.
	PropagationPolicyBackground = "Background"

	// PropagationPolicyOrphan indicates orphan deletion propagation.
	PropagationPolicyOrphan = "Orphan"
)

// Constants for field condition operators.
const (
	// OperatorNotIn indicates a "NotIn" operator for field conditions.
	OperatorNotIn = "NotIn"
)

// Constants for policy phases.
const (
	// PolicyPhaseActive indicates the policy is active and processing resources.
	PolicyPhaseActive = "Active"

	// PolicyPhasePaused indicates the policy is paused.
	PolicyPhasePaused = "Paused"

	// PolicyPhaseError indicates the policy encountered errors during evaluation.
	PolicyPhaseError = "Error"
)

// RateLimiterManager manages rate limiters for policies.
// This interface allows PolicyReconciler to use shared rate limiter logic.
type RateLimiterManager interface {
	getRateLimiters() map[types.UID]*ratelimiter.RateLimiter
	getRateLimitersMu() *sync.RWMutex
	getConfig() *config.ControllerConfig
}

// getOrCreateRateLimiterShared is a shared implementation for getting or creating a rate limiter.
func getOrCreateRateLimiterShared(mgr RateLimiterManager, policy *v1alpha1.ZenCleanerPolicy) *ratelimiter.RateLimiter {
	// Determine rate limit for this policy
	maxDeletionsPerSecond := DefaultMaxDeletionsPerSecond
	if policy.Spec.Behavior.MaxDeletionsPerSecond > 0 {
		maxDeletionsPerSecond = policy.Spec.Behavior.MaxDeletionsPerSecond
	}

	rateLimiters := mgr.getRateLimiters()
	rateLimitersMu := mgr.getRateLimitersMu()

	// Check if rate limiter already exists (with read lock)
	rateLimitersMu.RLock()
	if limiter, ok := rateLimiters[policy.UID]; ok {
		rateLimitersMu.RUnlock()
		// Update rate if it changed and limiter is not nil
		if limiter != nil {
			// Update rate to match policy configuration
			limiter.SetRate(maxDeletionsPerSecond)
			return limiter
		}
		// If limiter is nil, fall through to create a new one
	} else {
		rateLimitersMu.RUnlock()
	}

	// Acquire write lock for creating new rate limiter
	rateLimitersMu.Lock()
	defer rateLimitersMu.Unlock()

	// Double-check after acquiring write lock
	if limiter, ok := rateLimiters[policy.UID]; ok {
		limiter.SetRate(maxDeletionsPerSecond)
		return limiter
	}

	// Create new rate limiter using zen-cleaner/internal
	limiter := ratelimiter.NewRateLimiter(maxDeletionsPerSecond)
	rateLimiters[policy.UID] = limiter

	// Update metrics
	recordRateLimiterCount(len(rateLimiters))

	logger := cleanerlog.NewLogger("zen-cleaner")
	logger.Debug("Created rate limiter for policy", cleanerlog.Operation("get_or_create_rate_limiter"), cleanerlog.String("policy", policy.Namespace+"/"+policy.Name), cleanerlog.String("uid", string(policy.UID)), cleanerlog.Int("rate_per_sec", maxDeletionsPerSecond))
	return limiter
}

// BatchDeleter provides methods needed for batch deletion.
type BatchDeleter interface {
	DeleteResourceWithBackoff(ctx context.Context, resource *unstructured.Unstructured, policy *v1alpha1.ZenCleanerPolicy, rateLimiter *ratelimiter.RateLimiter) error
	GetEventRecorder() *EventRecorder
}

// deleteBatchShared is a shared implementation for deleting a batch of resources.
//
// SUPPORT2-033 §4 (truthful accounting): a deliberate non-deletion
// (safety/policy refusal, stale observation, missing UID, or an API-server
// precondition conflict) is reported through the outcomes map when collected,
// logged, and NOT counted as a deletion nor surfaced as a deletion failure —
// the object survived by design. outcomes may be nil when no per-object
// outcome record is needed.
func deleteBatchShared(
	ctx context.Context,
	batch []*unstructured.Unstructured,
	policy *v1alpha1.ZenCleanerPolicy,
	rateLimiter *ratelimiter.RateLimiter,
	reasons map[string]string,
	deleter BatchDeleter,
	outcomes map[string]DeletionOutcomeRecord,
) (int64, []error) {
	deletedCount := int64(0)
	// Pre-allocate errs slice with batch size (worst case: all deletions fail)
	errs := make([]error, 0, len(batch))

	resourceAPIVersion := policy.Spec.TargetResource.APIVersion
	resourceKind := policy.Spec.TargetResource.Kind

	const contextCheckInterval = 50 // Check context every 50 iterations
	for i, resource := range batch {
		// Check context cancellation periodically to reduce overhead
		if i%contextCheckInterval == 0 {
			select {
			case <-ctx.Done():
				return deletedCount, errs
			default:
			}
		}

		// Rate limiting (per resource)
		if err := rateLimiter.Wait(ctx); err != nil {
			errs = append(errs, fmt.Errorf("rate limiter error: %w", err))
			continue
		}

		// Delete the resource with exponential backoff
		deleteStart := time.Now()
		if err := deleter.DeleteResourceWithBackoff(ctx, resource, policy, rateLimiter); err != nil {
			// Truthful absence: the object was already gone; nothing was
			// deleted by this path. Never counted, never a "deleted" event or
			// metric, never a failure — an honest non-event.
			if errors.Is(err, ErrAlreadyAbsent) {
				if outcomes != nil {
					outcomes[objectKey(resource)] = DeletionOutcomeRecord{Outcome: OutcomeAlreadyAbsent}
				}
				logger := cleanerlog.NewLogger("zen-cleaner")
				logger.Debug("Object already absent; not counted as a deletion",
					cleanerlog.Operation("delete_batch"),
					cleanerlog.String("resource", fmt.Sprintf("%s/%s", resource.GetNamespace(), resource.GetName())),
					cleanerlog.String("policy", fmt.Sprintf("%s/%s", policy.Namespace, policy.Name)),
					cleanerlog.String("policyUID", string(policy.UID)))
				continue
			}
			// Truthful non-deletion: the delete mechanism did not fail — a
			// safety/policy/UID check refused or the API server rejected the
			// preconditions. The object survives by design; never a count and
			// never a deletion failure.
			if refused, isRefusal := isDeletionRefused(err); isRefusal {
				recordRefusedOutcome(outcomes, objectKey(resource), refused)
				logger := cleanerlog.NewLogger("zen-cleaner")
				logger.Info("Resource deletion refused (object survives)",
					cleanerlog.Operation("delete_batch"),
					cleanerlog.String("resource", fmt.Sprintf("%s/%s", resource.GetNamespace(), resource.GetName())),
					cleanerlog.String("reason", refused.Reason),
					cleanerlog.String("detail", refused.Detail),
					cleanerlog.String("policy", fmt.Sprintf("%s/%s", policy.Namespace, policy.Name)),
					cleanerlog.String("policyUID", string(policy.UID)))
				continue
			}
			cleanerErr := cleanererrors.WithResource(
				cleanererrors.WithPolicy(err, policy.Namespace, policy.Name),
				resource.GetNamespace(),
				resource.GetName(),
			)
			cleanerErr.Type = "deletion_failed"
			recordError(policy.Namespace, policy.Name, "deletion_failed")
			errs = append(errs, cleanerErr)
			continue
		}

		// Dry-run: the deleter intentionally performs no deletion, so the
		// resource must not be counted (status/metrics/events) as deleted
		// (SUPPORT2-002: dry-run accounting regression found in qualification).
		if policy.Spec.Behavior.DryRun {
			continue
		}

		deletedCount++
		duration := time.Since(deleteStart).Seconds()
		reason := reasons[string(resource.GetUID())]
		recordResourceDeleted(policy.Namespace, policy.Name, resourceAPIVersion, resourceKind, reason, duration)
		if eventRecorder := deleter.GetEventRecorder(); eventRecorder != nil {
			eventRecorder.RecordResourceDeleted(policy, resource, reason)
		}
		// Logger creation here is acceptable as deletion logging is infrequent
		// Future optimization: pass logger as parameter to avoid allocations
		logger := cleanerlog.NewLogger("zen-cleaner")
		// SUPPORT2-041 audit law: every deletion log must identify the acting
		// policy (name + UID) so operators can attribute destructive effects.
		logger.Info("Deleted resource",
			cleanerlog.Operation("delete_batch"),
			cleanerlog.String("resource", fmt.Sprintf("%s/%s", resource.GetNamespace(), resource.GetName())),
			cleanerlog.String("reason", reason),
			cleanerlog.String("policy", fmt.Sprintf("%s/%s", policy.Namespace, policy.Name)),
			cleanerlog.String("policyUID", string(policy.UID)))
	}

	return deletedCount, errs
}

// TTLCalculator provides methods needed for TTL calculation.
type TTLCalculator interface{}

// calculateExpirationTimeShared is a shared implementation for calculating expiration time.
// This now delegates to zen-cleaner/internal/pkg/gc/ttl for the actual evaluation.
func calculateExpirationTimeShared(resource *unstructured.Unstructured, ttlSpec *v1alpha1.TTLSpec) (time.Time, error) {
	// Convert v1alpha1.TTLSpec to zen-cleaner/internal ttl.Spec
	localSpec := convertToLocalTTLSpec(ttlSpec)
	return cleanerttl.CalculateExpirationTime(resource, localSpec)
}

// convertToLocalTTLSpec converts zen-cleaner's TTLSpec to zen-cleaner/internal's ttl.Spec.
func convertToLocalTTLSpec(gcSpec *v1alpha1.TTLSpec) *cleanerttl.Spec {
	return &cleanerttl.Spec{
		SecondsAfterCreation: gcSpec.SecondsAfterCreation,
		FieldPath:            gcSpec.FieldPath,
		Mappings:             gcSpec.Mappings,
		Default:              gcSpec.Default,
		RelativeTo:           gcSpec.RelativeTo,
		SecondsAfter:         gcSpec.SecondsAfter,
	}
}

// getDeletionPropagationPolicy converts a string policy to metav1.DeletionPropagation.
func getDeletionPropagationPolicy(policyStr string) metav1.DeletionPropagation {
	switch policyStr {
	case PropagationPolicyForeground:
		return PropagationPolicyForeground
	case PropagationPolicyOrphan:
		return PropagationPolicyOrphan
	default:
		return PropagationPolicyBackground
	}
}

// ResourceDeleterWithContext provides the deleteResource method needed for backoff retry (with context).
type ResourceDeleterWithContext interface {
	DeleteResourceWithContext(ctx context.Context, resource *unstructured.Unstructured, policy *v1alpha1.ZenCleanerPolicy, rateLimiter *ratelimiter.RateLimiter) error
}

// ResourceDeleterWithoutContext provides the deleteResource method needed for backoff retry (without context).
type ResourceDeleterWithoutContext interface {
	DeleteResourceWithoutContext(resource *unstructured.Unstructured, policy *v1alpha1.ZenCleanerPolicy, rateLimiter *ratelimiter.RateLimiter) error
}

// deleteResourceWithBackoffShared deletes a resource with exponential backoff retry.
func deleteResourceWithBackoffShared(
	ctx context.Context,
	resource *unstructured.Unstructured,
	policy *v1alpha1.ZenCleanerPolicy,
	rateLimiter *ratelimiter.RateLimiter,
	deleterWithCtx ResourceDeleterWithContext,
	deleterWithoutCtx ResourceDeleterWithoutContext,
) error {
	var lastErr error

	// Use zen-cleaner/internal backoff
	backoffConfig := backoff.DefaultConfig()
	b := backoff.NewBackoff(backoffConfig)

	for !b.IsExhausted() {
		// Check if context is canceled
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		var err error
		switch {
		case deleterWithCtx != nil:
			err = deleterWithCtx.DeleteResourceWithContext(ctx, resource, policy, rateLimiter)
		case deleterWithoutCtx != nil:
			err = deleterWithoutCtx.DeleteResourceWithoutContext(resource, policy, rateLimiter)
		default:
			return fmt.Errorf("%w", ErrNoDeleter)
		}

		if err == nil {
			return nil // success
		}

		// Check if error is retryable
		if k8serrors.IsTimeout(err) || k8serrors.IsServerTimeout(err) ||
			k8serrors.IsTooManyRequests(err) || k8serrors.IsServiceUnavailable(err) {
			lastErr = err
			// Wait for backoff duration before retry
			duration := b.Next()
			if duration == 0 {
				break // exhausted
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(duration):
				// Continue to retry
			}
			continue
		}

		// For NotFound errors, absence is terminal and non-retryable — but it
		// must surface as the TYPED absence signal, never as a bare nil (a
		// nil from this wrapper would be counted by the batch layer as a
		// performed deletion, with event and metric).
		if k8serrors.IsNotFound(err) {
			return fmt.Errorf("%w", ErrAlreadyAbsent)
		}

		// Non-retryable error
		return err
	}

	// Backoff exhausted
	return fmt.Errorf("deletion failed after retries: %w", lastErr)
}

// meetsConditionsShared checks if a resource meets the deletion conditions.
func meetsConditionsShared(resource *unstructured.Unstructured, conditions *v1alpha1.ConditionsSpec) bool {
	if !meetsPhaseConditionsShared(resource, conditions.Phase) {
		return false
	}
	if !meetsLabelConditionsShared(resource, conditions.HasLabels) {
		return false
	}
	if !meetsAnnotationConditionsShared(resource, conditions.HasAnnotations) {
		return false
	}
	if !meetsFieldConditionsShared(resource, conditions.And) {
		return false
	}
	return true
}

// meetsPhaseConditionsShared checks if resource phase matches any of the required phases.
func meetsPhaseConditionsShared(resource *unstructured.Unstructured, phases []string) bool {
	if len(phases) == 0 {
		return true
	}
	phase, found, _ := unstructured.NestedString(resource.Object, "status", "phase")
	if !found {
		return false
	}
	for _, p := range phases {
		if phase == p {
			return true
		}
	}
	return false
}

// meetsLabelConditionsShared checks if resource labels match the required conditions.
func meetsLabelConditionsShared(resource *unstructured.Unstructured, labelConds []v1alpha1.LabelCondition) bool {
	resourceLabels := resource.GetLabels()
	for _, labelCond := range labelConds {
		value, exists := resourceLabels[labelCond.Key]
		switch labelCond.Operator {
		case "Exists":
			if !exists {
				return false
			}
		case "Equals", "":
			if !exists || value != labelCond.Value {
				return false
			}
		case "In":
			if !exists {
				return false
			}
			// Check if value is in the Values list (if Values is set) or matches Value
			found := false
			if labelCond.Value != "" {
				found = value == labelCond.Value
			}
			// LabelCondition doesn't have Values field, so In operator checks against Value only
			// This matches the documented behavior where In checks if label value equals the specified value
			if !found {
				return false
			}
		case OperatorNotIn:
			if !exists {
				// Label doesn't exist, so it's "not in" any value - condition satisfied
				continue
			}
			// Check if value is NOT in the Values list (if Values is set) or doesn't match Value
			if value == labelCond.Value {
				return false
			}
		default:
			// Unknown operator - fail safe by rejecting
			logger := cleanerlog.NewLogger("zen-cleaner")
			logger.Warn("Unknown label condition operator, rejecting match", cleanerlog.Operation("meets_label_conditions"), cleanerlog.String("operator", labelCond.Operator))
			return false
		}
	}
	return true
}

// meetsAnnotationConditionsShared checks if resource annotations match the required conditions.
func meetsAnnotationConditionsShared(resource *unstructured.Unstructured, annConds []v1alpha1.AnnotationCondition) bool {
	resourceAnnotations := resource.GetAnnotations()
	for _, annCond := range annConds {
		value, exists := resourceAnnotations[annCond.Key]
		if !exists || value != annCond.Value {
			return false
		}
	}
	return true
}

// meetsFieldConditionsShared checks if resource fields match the required conditions.
func meetsFieldConditionsShared(resource *unstructured.Unstructured, fieldConds []v1alpha1.FieldCondition) bool {
	for _, fieldCond := range fieldConds {
		fieldPath := parseFieldPath(fieldCond.FieldPath)
		fieldValue, found, _ := unstructured.NestedString(resource.Object, fieldPath...)
		if !found {
			return false
		}
		if !matchesFieldOperatorShared(fieldValue, fieldCond) {
			return false
		}
	}
	return true
}

// matchesFieldOperatorShared checks if field value matches the operator condition.
func matchesFieldOperatorShared(fieldValue string, fieldCond v1alpha1.FieldCondition) bool {
	switch fieldCond.Operator {
	case "Equals":
		return fieldValue == fieldCond.Value
	case "NotEquals":
		return fieldValue != fieldCond.Value
	case "In":
		for _, v := range fieldCond.Values {
			if fieldValue == v {
				return true
			}
		}
		return false
	case OperatorNotIn:
		for _, v := range fieldCond.Values {
			if fieldValue == v {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// matchesSelectorsShared checks if a resource matches the target resource selectors.
func matchesSelectorsShared(resource *unstructured.Unstructured, target *v1alpha1.TargetResourceSpec) bool {
	// Normalize namespace: empty defaults to "*" (cluster-wide) to match webhook behavior
	namespace := target.Namespace
	if namespace == "" {
		namespace = "*"
	}

	// Check namespace
	if namespace != "*" {
		if resource.GetNamespace() != namespace {
			return false
		}
	}

	// Check label selector
	if target.LabelSelector != nil {
		selector, err := metav1.LabelSelectorAsSelector(target.LabelSelector)
		if err != nil {
			cleanerErr := cleanererrors.Wrap(err, "invalid_label_selector", "invalid label selector")
			logger := cleanerlog.NewLogger("zen-cleaner")
			logger.Error(cleanerErr, "Invalid label selector", cleanerlog.Operation("matches_selectors"), cleanerlog.ErrorCode("INVALID_LABEL_SELECTOR"))
			return false
		}

		resourceLabels := labels.Set(resource.GetLabels())
		if !selector.Matches(resourceLabels) {
			return false
		}
	}

	// Check field selector
	// Field selectors are evaluated in-memory only (not pushed down to API server).
	// Unlike label selectors which are sent to the API server to reduce watch/list volume,
	// field selectors are evaluated after resources are fetched. This means:
	// - Field selectors do NOT reduce API server load or network traffic
	// - All resources matching the GVR/namespace/labelSelector are fetched and cached
	// - Field selector filtering happens in the controller's memory
	// For better performance, prefer label selectors when possible.
	if target.FieldSelector != nil {
		for key, value := range target.FieldSelector.MatchFields {
			fieldPath := parseFieldPath(key)
			fieldValue, found, err := unstructured.NestedString(resource.Object, fieldPath...)
			if err != nil || !found || fieldValue != value {
				return false
			}
		}
	}

	return true
}
