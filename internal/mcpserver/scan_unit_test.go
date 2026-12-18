// Copyright 2026 Zen Mesh. All rights reserved.

package mcpserver

import (
	"context"
	"errors"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	"github.com/zenmesh/zen-cleaner/internal/scan"
)

// TestScanErrToToolMapping pins the error-class → machine-code mapping
// (an agent branches on these codes; the mapping is the contract).
func TestScanErrToToolMapping(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"usage", scan.NewUsageError("bad input"), -32000},
		{"remote", scan.NewRemoteError(errors.New("api server 500")), -32003},
		{"transport", scan.NewTransportError(errors.New("connection refused")), -32001},
	}
	for _, tc := range cases {
		got := scanErrToTool(tc.err)
		if got.Code != tc.want {
			t.Errorf("%s: code %d, want %d (%s)", tc.name, got.Code, tc.want, got.Message)
		}
	}
	// the deadline class: the server-side bound surfaces as its own code
	got := scanErrToTool(context.DeadlineExceeded)
	if got.Code != -32004 {
		t.Errorf("deadline: code %d, want -32004", got.Code)
	}
	if !strings.Contains(got.Message, "tool-timeout") {
		t.Errorf("deadline message must name the bound: %s", got.Message)
	}
}

// TestScanHandlerStdioLoop drives the FULL stdio loop (initialize →
// tools/list → tools/call) over a pipe against the fake-cluster handler
// — the transport coverage for the scan server.
func TestScanHandlerStdioLoop(t *testing.T) {
	// the fake-cluster handler (no kubeconfig dependency — the loop runs
	// for real against the injected clients)
	clients := &scan.Clients{
		Typed:    k8sfake.NewSimpleClientset(),
		Metadata: &stubMetadata{byGVR: map[schema.GroupVersionResource][]*metav1.PartialObjectMetadata{}},
		Context:  "test-fixture",
	}
	srv := newScanWithClients(clients, ScanOptions{})
	in, out := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}
{"jsonrpc":"2.0","id":2,"method":"tools/list"}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"does_not_exist","arguments":{}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
`), &strings.Builder{}
	if err := srv.RunStdio(in, out); err != nil {
		t.Fatalf("the stdio loop failed: %v", err)
	}
	outText := out.String()
	if !strings.Contains(outText, `"zen-cleaner-scan"`) {
		t.Fatalf("the initialize handshake must name the scan server:\n%s", outText[:200])
	}
	if !strings.Contains(outText, `"scan"`) || !strings.Contains(outText, `"explain_candidate"`) || !strings.Contains(outText, `"emit_policy"`) {
		t.Fatalf("the tool list must carry the three tools:\n%s", outText[:300])
	}
	if !strings.Contains(outText, `-32000`) {
		t.Fatalf("the unknown-tool call must be the structured usage error:\n%s", outText)
	}
	// the notification must never be answered (4 calls in, 3 responses out)
	if got := strings.Count(outText, `"id":`); got != 3 {
		t.Fatalf("the notification must not be answered: %d responses for 3 calls", got)
	}
}

// TestExplainErrorsAreTyped pins the explain-side usage/typed errors
// (the JSON fact-sheet law: honest absence in-band, refusal by class).
func TestExplainErrorsAreTyped(t *testing.T) {
	if _, err := scan.Explain(context.Background(), nil, "Pod", "ns", "x", "bogus-recipe", 0); err == nil {
		t.Fatal("an unknown recipe must be refused")
	} else if _, ok := err.(*scan.UsageError); !ok {
		t.Fatalf("the unknown recipe must be a UsageError, got %T", err)
	}
	if _, err := scan.Explain(context.Background(), nil, "Deployment", "ns", "x", "dead-pods", 0); err == nil {
		t.Fatal("a non-scan kind must be refused")
	} else if _, ok := err.(*scan.UsageError); !ok {
		t.Fatalf("the non-scan kind must be a UsageError, got %T", err)
	}
}
