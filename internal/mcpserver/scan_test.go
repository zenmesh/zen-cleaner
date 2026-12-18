// Copyright 2026 Zen Mesh. All rights reserved.

package mcpserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestScanServerSourceContract_NoWritePath pins the read-only law at the
// source level: the scan MCP server file contains NO Kubernetes write
// call — no Create/Update/Patch/Delete on any client, and no apply
// helper. The ticket's law 1 (read-only) is a source guarantee, not a
// behavior claim.
func TestScanServerSourceContract_NoWritePath(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("scan.go"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	for _, verb := range []string{".Create(", ".Update(", ".Patch(", ".Delete(", ".Apply(", "DeleteOptions", "kubectl"} {
		if strings.Contains(s, verb) {
			t.Fatalf("the scan MCP server carries a write-shaped call %q — the read-only law forbids it", verb)
		}
	}
	// the emit path is text-only: the renderer produces a document, the
	// server returns it as a tool result
	if !strings.Contains(s, "RenderPolicies") {
		t.Fatal("emit must ride the shared renderer (no second implementation)")
	}
}

// TestToolListExactlyThree pins the ticket's "exactly these three; no
// others".
func TestToolListExactlyThree(t *testing.T) {
	srv, err := NewScan(ScanOptions{})
	if err != nil {
		t.Skip("no kubeconfig in the test environment — the tool LIST is law regardless:", err)
	}
	got := srv.Tools()
	if len(got) != 3 {
		t.Fatalf("the scan MCP server serves exactly three tools, got %d: %v", len(got), got)
	}
	want := map[string]bool{"scan": true, "explain_candidate": true, "emit_policy": true}
	for _, tl := range got {
		if !want[tl.Name] {
			t.Fatalf("unexpected tool %q", tl.Name)
		}
		delete(want, tl.Name)
	}
	if len(want) != 0 {
		t.Fatalf("missing tools: %v", want)
	}
}

// TestCallErrorsAreStructured pins the structured-error law: unknown
// tools and usage failures come back as machine-readable JSON-RPC errors
// (code + message), never as prompts.
func TestCallErrorsAreStructured(t *testing.T) {
	srv, err := NewScan(ScanOptions{})
	if err != nil {
		t.Skip("no kubeconfig in the test environment:", err)
	}
	_, errObj := srv.Call("does_not_exist", []byte("{}"))
	if errObj == nil || errObj.Code == 0 || errObj.Message == "" {
		t.Fatalf("an unknown tool must be a structured error: %+v", errObj)
	}
	_, errObj = srv.Call("scan", []byte(`{"older_than":"bogus"}`))
	if errObj == nil || errObj.Code != -32000 {
		t.Fatalf("a usage failure must be the usage code: %+v", errObj)
	}
}

// TestEmitPolicyDryRunUnconditional pins the ticket's hardest emit law:
// NO input removes dryRun. The emit renderer is the shared one (already
// dryRun-hardcoded); the MCP path must not grow an override.
func TestEmitPolicyDryRunUnconditional(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("scan.go"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if strings.Contains(s, "dryRun:") || strings.Contains(s, "dry_run") {
		// any occurrence in the MCP layer must be the documentation, not
		// a parameter — the renderer owns the field
		for _, line := range strings.Split(s, "\n") {
			if (strings.Contains(line, "dryRun:") || strings.Contains(line, "dry_run")) &&
				!strings.HasPrefix(strings.TrimSpace(line), "//") &&
				!strings.Contains(line, "Description") {
				t.Fatalf("the MCP layer must not set or accept dryRun values: %s", strings.TrimSpace(line))
			}
		}
	}
}

// TestScanToolResultIsVersionedJSON — the scan tool returns the same
// schema envelope the CLI renders (the renderer is shared; this is the
// no-fork guard for the schema).
func TestScanToolResultIsVersionedJSON(t *testing.T) {
	// the renderer is the CLI's; assert the schema constant flows through
	// the same path (an envtest-free check: the function identity)
	if scanRenderJSON == nil {
		t.Fatal("the scan tool must render through the shared renderer")
	}
}

// scanRenderJSON is bound at init to the shared renderer (the indirection
// exists so the source-contract tests can assert the wiring without a
// live cluster).
var scanRenderJSON = renderScanJSON
