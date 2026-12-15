// Copyright 2026 Zen Mesh. All rights reserved.

package main

import (
	"os"
	"strings"
	"testing"
)

// The zen grammar's translation law: the resource words set the
// equivalent flag verbs and fall through to the ONE flag flow.
func TestApplyZenGrammar_Translations(t *testing.T) {
	old := os.Args
	defer func() { os.Args = old }()

	handled, code := applyZenGrammar([]string{"entitlements", "get"})
	if handled || code != 0 {
		t.Fatalf("entitlements get: handled=%v code=%d, want fall-through to the flag flow", handled, code)
	}
	if len(os.Args) < 2 || os.Args[1] != "-entitlement-status" {
		t.Fatalf("os.Args = %v, want -entitlement-status injected", os.Args)
	}

	os.Args = old
	handled, code = applyZenGrammar([]string{"health", "get"})
	if handled || code != 0 {
		t.Fatalf("health get: handled=%v code=%d", handled, code)
	}
	if len(os.Args) < 2 || os.Args[1] != "-health-summary" {
		t.Fatalf("os.Args = %v, want -health-summary injected", os.Args)
	}
}

// TestApplyZenGrammar_Refusals — the bounded usage refusals.
func TestApplyZenGrammar_Refusals(t *testing.T) {
	for _, args := range [][]string{
		{"entitlements"},
		{"health"},
		{"config"},
		{"entitlements", "delete"}, // the deletion verb does not exist (MUTATION ops are k8s-native)
	} {
		if handled, _ := applyZenGrammar(args); !handled {
			t.Fatalf("%v: expected the grammar to handle (bounded refusal)", args)
		}
	}
}

// TestApplyZenGrammar_FallThrough — non-grammar invocations fall through
// (the controller flags flow untouched).
func TestApplyZenGrammar_FallThrough(t *testing.T) {
	for _, args := range [][]string{{"-metrics-addr", ":0"}, {}} {
		if handled, _ := applyZenGrammar(args); handled {
			t.Fatalf("%v: the plain flag flow must not be captured", args)
		}
	}
}

// TestCompleteZen — the position-derived completions.
func TestCompleteZen(t *testing.T) {
	if out := completeZen([]string{""}); !contains(out, "entitlements") || !contains(out, "health") {
		t.Fatalf("resource completions = %q", out)
	}
	if out := completeZen([]string{"health", ""}); !contains(out, "get") {
		t.Fatalf("verb completions = %q", out)
	}
}

func contains(haystack, needle string) bool {
	return strings.Contains(haystack, needle)
}
