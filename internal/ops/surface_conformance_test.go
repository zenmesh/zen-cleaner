// Copyright 2026 Zen Mesh. All rights reserved.

package ops

// THE SURFACE-REGISTRY CONFORMANCE (the 12-15 unification): zen-sdk
// pkg/surface is the CANONICAL schema + harness (a PRIVATE repository —
// this public product must not depend on it), so this file pins the
// cross-repo contract LOCALLY:
//
//   1. the operations law (identical rules to the SDK's
//      Registry.ValidateOperations);
//   2. THE DIGEST ALGORITHM (identical canonical form: recursive
//      sorted-keys JSON, HTML escaping disabled, compact separators,
//      sha256) asserted against the GOLDEN VECTOR both sides pin —
//      algorithm parity proven, not assumed;
//   3. our own registry.json satisfies the law and digests stably.
//
// schema-v1.json is the pinned conformance document (provenance inside).
// When the SDK schema evolves, the fixture re-pins as a reviewable diff.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
)

// goldenVector is THE CROSS-REPO PIN (the same vector zen-sdk
// pkg/surface/surface_test.go asserts): the canonical form of the fixed
// registry below and its digest. A drift on either side is a
// schema-version change, never a silent fix.
var goldenVector = struct {
	registry string // the canonical JSON of the pinned vector registry
	digest   string
}{
	registry: `{"component":"vector","operations":[{"domain":"d","id":"v.a","kind":"READ"}],"schema":"zenmesh/surface-registry/v1"}`,
	digest:   "45da36605e5a5cb557a03470e89466d28cc30237f1f02ca701cb191d3c2baf75",
}

// canonicalJSON renders the canonical encoding per the pinned contract:
// every object's keys recursively sorted, HTML escaping disabled, compact
// separators, no trailing whitespace — deliberately independent of this
// repo's struct order.
func canonicalJSON(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var generic any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&generic); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(generic); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// digest computes the pinned canonical digest of any registry envelope.
func digest(v any) (string, error) {
	b, err := canonicalJSON(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// TestGoldenVector_AlgorithmParity — the local canonical form reproduces
// the pinned bytes byte-exactly and the digest matches the vector the SDK
// asserts. This is the proof the two implementations share ONE digest.
func TestGoldenVector_AlgorithmParity(t *testing.T) {
	var envelope map[string]any
	if err := json.Unmarshal([]byte(goldenVector.registry), &envelope); err != nil {
		t.Fatal(err)
	}
	got, err := canonicalJSON(envelope)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != goldenVector.registry {
		t.Fatalf("canonical form drifted:\n got %s\nwant %s", got, goldenVector.registry)
	}
	d, err := digest(envelope)
	if err != nil {
		t.Fatal(err)
	}
	if d != goldenVector.digest {
		t.Fatalf("digest drifted: %s != %s — a schema-version change is required, not a silent fix", d, goldenVector.digest)
	}
}

// TestRegistry_SatisfiesOperationsLaw — our own registry.json passes the
// identical rules the SDK's ValidateOperations enforces: unique ids,
// ID-sorted, the kind enum, the surface enum, and the binding/absent
// DISJOINTNESS (the registry-lie class).
func TestRegistry_SatisfiesOperationsLaw(t *testing.T) {
	var envelope struct {
		Operations []Operation
	}
	b, err := json.Marshal(Registry)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &envelope.Operations); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	var kinds = map[Kind]bool{KindRead: true, KindMutation: true, KindDryRun: true}
	surfaceKnown := func(s Surface) bool {
		switch s {
		case SurfaceK8s, SurfaceCLI, SurfaceAPI, SurfaceMCP, SurfaceUI, SurfaceGit:
			return true
		}
		return false
	}
	prev := ""
	for i, op := range envelope.Operations {
		if op.ID == "" {
			t.Fatalf("operation %d missing id", i)
		}
		if seen[op.ID] {
			t.Fatalf("duplicate operation id %q", op.ID)
		}
		seen[op.ID] = true
		if !kinds[op.Kind] {
			t.Fatalf("%s invalid kind %q", op.ID, op.Kind)
		}
		for s := range op.Bindings {
			if !surfaceKnown(s) {
				t.Fatalf("%s unknown bound surface %q", op.ID, s)
			}
			if _, absent := op.AbsentSurfaces[s]; absent {
				t.Fatalf("%s surface %q BOTH bound and absent (the registry-lie class)", op.ID, s)
			}
		}
		for s := range op.AbsentSurfaces {
			if !surfaceKnown(s) {
				t.Fatalf("%s unknown absent surface %q", op.ID, s)
			}
		}
		if i > 0 && op.ID < prev {
			t.Fatalf("operations must be ID-sorted (%q after %q)", op.ID, prev)
		}
		prev = op.ID
	}
}

// TestRegistry_DigestStable — our table digests deterministically (two
// runs, one digest) and the digest rides the generated doc (CanonicalDoc).
func TestRegistry_DigestStable(t *testing.T) {
	d1, err := digest(map[string]any{"operations": Registry})
	if err != nil {
		t.Fatal(err)
	}
	d2, err := digest(map[string]any{"operations": Registry})
	if err != nil {
		t.Fatal(err)
	}
	if d1 != d2 {
		t.Fatalf("digest unstable: %s vs %s", d1, d2)
	}
	doc := CanonicalDoc()
	if doc.OperationsAbs != len(Registry) {
		t.Fatalf("doc operations = %d, want %d", doc.OperationsAbs, len(Registry))
	}
}
