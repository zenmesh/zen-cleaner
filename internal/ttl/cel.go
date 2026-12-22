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
	prg, err := celEnv.Program(ast)
	if err != nil {
		return false, fmt.Errorf("%w: %s", ErrCELEval, err)
	}
	out, _, err := prg.Eval(map[string]any{
		"resource": resource.Object,
		"now":      now,
	})
	if err != nil {
		return false, fmt.Errorf("%w: %s", ErrCELEval, err)
	}
	result, ok := out.Value().(bool)
	if !ok {
		return false, fmt.Errorf("%w: the expression returned %T, want bool", ErrCELEval, out.Value())
	}
	return result, nil
}

// IsCELTTL reports whether a raw TTL spec uses the CEL mode (option 5).
// The caller passes the CEL expression text (empty = not CEL mode).
func IsCELTTL(expr string) bool {
	return expr != ""
}
