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
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
)

// celCostEstimator feeds cel-go's runtime cost tracking. CEL provides
// reasonable costs for its own standard library, so this estimator adds
// nothing per call — the guard is the contract's CostLimit applied via
// cel.CostLimit, which errors the evaluation (keep + report) when the
// expression's actual cost exceeds the budget. A custom CallCost belongs
// here only if a non-standard function ever joins the grammar.
type celCostEstimator struct{}

// CallCost returns nil: the standard library's own costs are used.
func (celCostEstimator) CallCost(function, overloadID string, args []ref.Val, result ref.Val) *uint64 {
	return nil
}

// compile-time reference keep the types import honest if the signature
// above changes shape.
var _ = types.BoolType
