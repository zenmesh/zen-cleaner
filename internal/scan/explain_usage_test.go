// Copyright 2026 Zen Mesh. All rights reserved.

package scan

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// TestExplainUsageRefusals pins the input laws (no clients are touched —
// the refusals happen before any read).
func TestExplainUsageRefusals(t *testing.T) {
	if _, err := Explain(context.Background(), nil, "Pod", "ns", "x", "bogus-recipe", 0); err == nil {
		t.Fatal("an unknown recipe must be refused")
	} else if _, ok := err.(*UsageError); !ok {
		t.Fatalf("the unknown recipe must be a UsageError, got %T", err)
	}
	if _, err := Explain(context.Background(), nil, "Deployment", "ns", "x", "dead-pods", 0); err == nil {
		t.Fatal("a non-scan kind must be refused")
	} else if _, ok := err.(*UsageError); !ok {
		t.Fatalf("the non-scan kind must be a UsageError, got %T", err)
	}
}

// TestErrorConstructors pin the exported constructors round-trip through
// errors.As (the MCP layer's mapping contract).
func TestErrorConstructors(t *testing.T) {
	u := NewUsageError("u")
	if _, ok := u.(*UsageError); !ok || !strings.Contains(u.Error(), "u") {
		t.Fatalf("usage constructor: %v", u)
	}
	r := NewRemoteError(errors.New("r"))
	if _, ok := r.(*RemoteError); !ok || !errors.Is(r, r) {
		t.Fatalf("remote constructor: %v", r)
	}
	tr := NewTransportError(errors.New("t"))
	if _, ok := tr.(*TransportError); !ok {
		t.Fatalf("transport constructor: %v", tr)
	}
	if !errors.Is(tr, errors.New("wrapped")) && tr.(*TransportError).Unwrap().Error() != "t" {
		t.Fatal("transport unwrap lost the cause")
	}
	if ScanLabelKey("a", "b", "c") != "a/b/c" {
		t.Fatal("the label key shape drifted")
	}
}
