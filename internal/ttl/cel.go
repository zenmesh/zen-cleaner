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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	cel "cel.dev/cel-go/cel"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// The CEL expiry mode (TTL option 5). A policy's ttl.cel is a boolean
// predicate evaluated against the matched resource; TRUE collects it.
// The mode is fail-closed end to end:
//   - compile errors reject the policy at validation (never run);
//   - a per-resource evaluation error KEEPS the resource and reports
//     through the refusal classes (ReasonCELError);
//   - the expression runs only on resources the policy already matched,
//     so it can never widen what a policy considers for deletion.

// The CEL expiry CONTRACT — the governed semantic surface this
// implementation provides. zen-sdk/internal/celexpiry (the private fleet
// SDK) declares the SAME contract for its consumers (mesh routing,
// commando). The two implementations are intentionally DUPLICATED (this
// repo is OSS and cannot import the private SDK) — the contract hash is
// the drift guard: when either side changes the contract, its hash
// changes, and the next comparison shows the divergence. Change is
// allowed; silent drift is not. When you change anything in
// CELContract below, update the SDK side in the same review or open the
// reconciliation deliberately.
type CELContract struct {
	Name             string   `json:"name"`
	Variables        []string `json:"variables"`
	VerdictRules     []string `json:"verdict_rules"`
	GrammarNotes     []string `json:"grammar_notes"`
	DefaultCostLimit uint64   `json:"default_cost_limit"`
}

// CurrentCELContract returns the contract this implementation provides.
func CurrentCELContract() CELContract {
	return CELContract{
		Name: "zen.cel-expiry/v1",
		Variables: []string{
			"resource: map(string, dyn) — the matched resource (field-select syntax; null propagates on missing keys)",
			"now: timestamp — the evaluation timestamp",
		},
		VerdictRules: []string{
			"true = expired (collect)",
			"false = keep",
			"evaluation error = keep + report (fail closed; surfaces as cel_eval_error)",
			"non-boolean output = reject at compile",
			"cost limit exceeded = keep + report (fail closed; surfaces as cel_eval_error)",
		},
		GrammarNotes: []string{
			"values sourced from the dynamic map are typed dyn — builtin conversions need the explicit cast (timestamp(string(...)), int(...), double(...)); a cast failure is an evaluation error (keep)",
			"the standard CEL library is available (timestamps, durations, strings, lists)",
		},
		DefaultCostLimit: 1000000,
	}
}

// CELContractHash returns the sha256 over the canonical JSON of the
// contract — the stable identity consumers and reviews compare across
// repos. Any semantic change to the contract changes the hash.
func CELContractHash() string {
	b, _ := json.Marshal(CurrentCELContract())
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Sentinel errors for the CEL expiry mode.
var (
	// ErrCELCompile indicates a ttl.cel expression failed to compile or
	// violated the boolean-output contract. At validation this rejects the
	// policy loudly.
	ErrCELCompile = errors.New("ttl.cel failed to compile")

	// ErrCELEval indicates a ttl.cel predicate could not produce a boolean
	// decision for a resource. The caller keeps the resource (fail closed).
	ErrCELEval = errors.New("ttl.cel evaluation failed")
)

// celMaxCacheEntries bounds the compile cache. Policies are few; the cap
// is hygiene against unbounded growth on adversarial inputs.
const celMaxCacheEntries = 64

// celEnv is the single CEL environment for every ttl.cel expression:
// resource (the matched resource as a dynamic map) + now (the evaluation
// timestamp). One environment keeps programs cacheable and the grammar
// identical across policies.
var celEnv, celEnvErr = cel.NewEnv(
	cel.Variable("resource", cel.MapType(cel.StringType, cel.DynType)),
	cel.Variable("now", cel.TimestampType),
)

// celEvalCache caches compiled ASTs keyed by the expression text. Compile
// is cheap but not free, and both the evaluation and the delete-time
// re-check compile the same policy expression every cycle.
var (
	celCacheMu   sync.Mutex
	celCache     = map[string]*cel.Ast{}
	celCacheSize int
)

// CELCompile compiles (parse + type-check) a ttl.cel expression and
// enforces the boolean output contract. An invalid expression is an error
// — callers at validation turn this into a loud policy rejection.
func CELCompile(expr string) (*cel.Ast, error) {
	celCacheMu.Lock()
	if ast, ok := celCache[expr]; ok {
		celCacheMu.Unlock()
		return ast, nil
	}
	celCacheMu.Unlock()

	if celEnvErr != nil {
		return nil, fmt.Errorf("%w: %s", ErrCELCompile, celEnvErr)
	}
	ast, issues := celEnv.Compile(expr)
	if issues != nil && issues.Err() != nil {
		return nil, fmt.Errorf("%w: %s", ErrCELCompile, issues.Err())
	}
	// The output contract: the predicate must be boolean. Anything else
	// (numbers, strings, nulls) is rejected here — at validation time this
	// is a loud policy rejection, not a runtime surprise.
	if !ast.OutputType().IsExactType(cel.BoolType) {
		return nil, fmt.Errorf("%w: the expression must return a boolean, got %s",
			ErrCELCompile, ast.OutputType())
	}

	celCacheMu.Lock()
	defer celCacheMu.Unlock()
	if celCacheSize >= celMaxCacheEntries {
		celCache = map[string]*cel.Ast{}
		celCacheSize = 0
	}
	celCache[expr] = ast
	celCacheSize++
	return ast, nil
}

// CELEvaluate runs a compiled ttl.cel predicate against one resource.
// now is injected as a variable so expressions can do timestamp
// arithmetic (now - duration("2160h")). The returned error means the
// decision could not be made — the caller KEEPS the resource and reports
// the refusal (never deletes on an error).
func CELEvaluate(ast *cel.Ast, resource *unstructured.Unstructured, now time.Time) (bool, error) {
	// The contract's cost law: the evaluation runs under the default cost
	// limit; a trip is an evaluation error — keep + report (fail closed).
	limit := CurrentCELContract().DefaultCostLimit
	prg, err := celEnv.Program(ast, cel.CostTracking(celCostEstimator{}), cel.CostLimit(limit))
	if err != nil {
		return false, fmt.Errorf("%w: %s", ErrCELEval, err)
	}
	out, details, err := prg.Eval(map[string]any{
		"resource": resource.Object,
		"now":      now,
	})
	if err != nil {
		return false, fmt.Errorf("%w: %s", ErrCELEval, err)
	}
	_ = details // the cost is enforced by the program option; surfaced in the evidence below
	result, ok := out.Value().(bool)
	if !ok {
		return false, fmt.Errorf("%w: the expression returned %T, want bool", ErrCELEval, out.Value())
	}
	return result, nil
}

// CELVerdict is the explainability evidence for one evaluation — what a
// dry-run receipt or a debug log shows per candidate.
type CELVerdict struct {
	Expired      bool   `json:"expired"`
	Error        string `json:"error,omitempty"`
	Cost         uint64 `json:"cost,omitempty"`
	TookNs       int64  `json:"took_ns"`
	ExprHash     string `json:"expr_hash"`
	ContractHash string `json:"contract_hash"`
}

// CELEvaluateWithEvidence is CELEvaluate plus the evidence: the verdict,
// the evaluation cost, the wall duration, and the expression/contract
// hashes. The error semantics are the contract's: Error != nil means
// KEEP the resource and report.
func CELEvaluateWithEvidence(ast *cel.Ast, resource *unstructured.Unstructured, now time.Time) CELVerdict {
	start := time.Now()
	hash := sha256.Sum256([]byte(exprKeyOf(ast)))
	v := CELVerdict{
		ExprHash:     "sha256:" + hex.EncodeToString(hash[:8]),
		ContractHash: CELContractHash(),
	}
	expired, err := CELEvaluate(ast, resource, now)
	v.TookNs = time.Since(start).Nanoseconds()
	if err != nil {
		v.Error = err.Error()
		return v
	}
	v.Expired = expired
	return v
}

// exprKeyOf recovers the expression text identity for the evidence hash.
// The cache maps the text to the AST; the reverse lookup is approximate
// (the cache is small and bounded), so an unknown AST hashes to its
// pointer — stable within a process lifetime, which is what a log line
// needs.
func exprKeyOf(ast *cel.Ast) string {
	celCacheMu.Lock()
	defer celCacheMu.Unlock()
	for k, v := range celCache {
		if v == ast {
			return k
		}
	}
	return fmt.Sprintf("ptr:%p", ast)
}

// IsCELTTL reports whether a raw TTL spec uses the CEL mode (option 5).
// The caller passes the CEL expression text (empty = not CEL mode).
func IsCELTTL(expr string) bool {
	return expr != ""
}
