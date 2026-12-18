// Copyright 2026 Zen Mesh. All rights reserved.

// The scan MCP server (the 12-18 MCP ticket): exactly three read-only
// tools — scan, explain_candidate, emit_policy — over the shared stdio
// transport. THE PRINCIPLE: scan is facts, deletion is policy,
// remediation is product. Nothing reachable through this server can
// delete, apply, schedule, or mutate: there is no write path in this
// file (pinned by the source-contract test), the emit tool returns
// dryRun-only text (the renderer hardcodes it; no input can turn it
// off), and the caller's authority is exactly the operator's RBAC —
// the server adds no privilege of its own.
//
// The boundary law: the advanced product's feature family (scheduling,
// fleet aggregation, costing, notifications, approvals, remediation
// orchestration) stays OUT of this server — none of it here, not even as
// "small extras".
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/zenmesh/zen-cleaner/internal/scan"
)

// Scan bounds (the bounded law — documented so an agent looping scan
// cannot become a load generator against the API server):
//
//   - ToolTimeout bounds every tool call server-side (default 60s).
//   - MaxNamespaces caps -A scans: an all-namespaces request over the cap
//     is a structured error telling the agent to scope down.
//   - MaxObjects caps the objects a scan may touch (honest truncation
//     with a continue token, inherited from the engine).
//   - ResultTextCap bounds the returned text; truncation is stated in
//     the result, never silent.
const (
	DefaultToolTimeout = 60 * time.Second
	DefaultMaxObjects  = 20000
	MaxNamespaces      = 64
	ResultTextCap      = 1 << 20 // 1 MiB of tool-result text
)

// ScanToolNames is the EXACT tool family (the ticket: "exactly these
// three; no others").
var ScanToolNames = []string{"scan", "explain_candidate", "emit_policy"}

// ScanOptions carries the server construction inputs (the caller's
// kubeconfig/context — the agent's authority is the operator's RBAC).
type ScanOptions struct {
	Kubeconfig  string
	Context     string
	ToolTimeout time.Duration
	MaxObjects  int64
}

// ScanHandler is the scan MCP server (one instance per process).
type ScanHandler struct {
	opts    ScanOptions
	clients *scan.Clients
	tools   []Tool
}

// toolUsage is the machine-readable usage failure (code + message, never
// interactive).
func toolUsage(msg string) *rpcError { return &rpcError{Code: -32000, Message: "usage: " + msg} }

func toolRemote(msg string) *rpcError { return &rpcError{Code: -32003, Message: "remote: " + msg} }

func toolFailure(msg string) *rpcError { return &rpcError{Code: -32001, Message: "failure: " + msg} }

// NewScan builds the scan MCP server. Clients are constructed once
// (fail-fast at startup: a broken kubeconfig is a startup failure, not a
// per-call surprise).
func NewScan(opts ScanOptions) (*ScanHandler, error) {
	if opts.ToolTimeout <= 0 {
		opts.ToolTimeout = DefaultToolTimeout
	}
	if opts.MaxObjects <= 0 {
		opts.MaxObjects = DefaultMaxObjects
	}
	clients, err := scan.NewClients(opts.Kubeconfig, opts.Context)
	if err != nil {
		return nil, err
	}
	return newScanWithClients(clients, opts), nil
}

// newScanWithClients is the injection point the handler tests use (the
// fake clientsets stand in for the cluster; every line of the tool logic
// runs for real).
func newScanWithClients(clients *scan.Clients, opts ScanOptions) *ScanHandler {
	if opts.ToolTimeout <= 0 {
		opts.ToolTimeout = DefaultToolTimeout
	}
	if opts.MaxObjects <= 0 {
		opts.MaxObjects = DefaultMaxObjects
	}
	schema := func(props string) string {
		return `{"type":"object","properties":` + props + `,"additionalProperties":false}`
	}
	return &ScanHandler{
		opts:    opts,
		clients: clients,
		tools: []Tool{
			{
				Name:        "scan",
				Description: "Read-only cluster scan: grades cleanup candidates (completed/failed jobs, dead pods, empty replicasets, unreferenced configmaps/secrets). Returns the versioned zen-cleaner.scan/v1 JSON. ConfigMaps and Secrets are listed metadata-only — their values are never received. Unlistable namespaces appear as honest skipped entries. READ-ONLY: nothing is deleted, patched, or applied.",
				InputSchema: schema(`{"all_namespaces":{"type":"boolean","description":"scan every namespace visible to the identity (cap " + fmt.Sprint(MaxNamespaces) + " namespaces; scope with namespace otherwise)"},"namespace":{"type":"string","description":"one namespace (default: the kubeconfig context's default namespace)"},"recipes":{"type":"array","items":{"type":"string","enum":["completed-jobs","failed-jobs","dead-pods","empty-replicasets","unreferenced-configmaps","unreferenced-secrets"]}},"older_than":{"type":"string","description":"the TTL applied to every recipe, a positive Go duration (default 24h)"},"limit":{"type":"integer","description":"per-List page size (default 500)"},"max_objects":{"type":"integer","description":"total-object cap before an honest truncation (default 20000)"}}`),
			},
			{
				Name:        "explain_candidate",
				Description: "Explain why one object grades the way scan grades it: existence, exclusion-label status, owner, age vs the recipe TTL, terminal state, and the reference checks performed (with their limits). Facts only — the verdict is exactly what scan's recipe computes. A missing or unreadable object is an honest result, not an error.",
				InputSchema: schema(`{"kind":{"type":"string","enum":["Pod","Job","ReplicaSet","ConfigMap","Secret"]},"namespace":{"type":"string"},"name":{"type":"string"},"recipe":{"type":"string","enum":["completed-jobs","failed-jobs","dead-pods","empty-replicasets","unreferenced-configmaps","unreferenced-secrets"]},"older_than":{"type":"string","description":"the TTL context (default 24h)"}}`),
			},
			{
				Name:        "emit_policy",
				Description: "Return dryRun-only ZenCleanerPolicy YAML (as text) for a scan scope, using the same emit law as the CLI: one policy per kind+namespace with exact shared-label selectors where verdict-faithful, commented review templates elsewhere. dryRun: true is unconditional — no input removes it. The tool never applies anything.",
				InputSchema: schema(`{"namespace":{"type":"string"},"all_namespaces":{"type":"boolean","description":"scan every namespace (cap " + fmt.Sprint(MaxNamespaces) + "; policies are returned per namespace)"},"recipes":{"type":"array","items":{"type":"string"}},"older_than":{"type":"string"}}`),
			},
		},
	}
}

// RunStdio serves the scan MCP session over the process stdio (blocks
// until the input closes).
func (s *ScanHandler) RunStdio(in io.Reader, out io.Writer) error {
	return ServeStdio(in, out, s)
}

// ServerName implements Handler.
func (s *ScanHandler) ServerName() string { return "zen-cleaner-scan" }

// Tools implements Handler (exactly the three tools, always — the
// explicit `mcp serve` invocation is the opt-in; no env gate).
func (s *ScanHandler) Tools() []Tool { return s.tools }

// Call implements Handler: the tool dispatch with the server-side
// timeout bounding every call.
func (s *ScanHandler) Call(name string, args json.RawMessage) (string, *rpcError) {
	ctx, cancel := context.WithTimeout(context.Background(), s.opts.ToolTimeout)
	defer cancel()
	switch name {
	case "scan":
		return s.callScan(ctx, args)
	case "explain_candidate":
		return s.callExplain(ctx, args)
	case "emit_policy":
		return s.callEmit(ctx, args)
	case "":
		return "", toolUsage("missing tool name")
	default:
		return "", toolUsage(fmt.Sprintf("unknown tool %q (the scan server serves exactly: %v)", name, ScanToolNames))
	}
}

// scanArgs is the shared input shape of the scan/emit tools.
type scanArgs struct {
	AllNamespaces bool     `json:"all_namespaces"`
	Namespace     string   `json:"namespace"`
	Recipes       []string `json:"recipes"`
	OlderThan     string   `json:"older_than"`
	Limit         int64    `json:"limit"`
	MaxObjects    int64    `json:"max_objects"`
}

func (a *scanArgs) olderThan() (time.Duration, *rpcError) {
	spec := a.OlderThan
	if spec == "" {
		spec = "24h"
	}
	d, err := time.ParseDuration(spec)
	if err != nil || d <= 0 {
		return 0, toolUsage(fmt.Sprintf("invalid older_than %q (a positive Go duration, e.g. 24h, 168h)", spec))
	}
	return d, nil
}

func (a *scanArgs) recipeNames() ([]scan.RecipeName, *rpcError) {
	spec := ""
	if len(a.Recipes) > 0 {
		spec = stringsJoinComma(a.Recipes)
	}
	names, err := scan.ParseRecipes(spec)
	if err != nil {
		return nil, toolUsage(err.Error())
	}
	return names, nil
}

func stringsJoinComma(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += ","
		}
		out += p
	}
	return out
}

// resolveToolScope applies the namespace bound (the -A cap) and returns
// the engine options.
func (s *ScanHandler) resolveToolScope(a *scanArgs, olderThan time.Duration, recipes []scan.RecipeName) (scan.Options, *rpcError) {
	opts := scan.Options{
		Namespace:  a.Namespace,
		Kubeconfig: s.opts.Kubeconfig,
		Context:    s.opts.Context,
		Recipes:    recipes,
		OlderThan:  olderThan,
		Limit:      a.Limit,
		MaxObjects: a.MaxObjects,
	}
	if opts.MaxObjects <= 0 || opts.MaxObjects > s.opts.MaxObjects {
		opts.MaxObjects = s.opts.MaxObjects
	}
	if a.AllNamespaces {
		opts.AllNamespaces = true
		namespaces, err := s.clients.NamespaceList(context.Background())
		if err != nil {
			return opts, toolRemote("list namespaces: " + err.Error())
		}
		if len(namespaces) > MaxNamespaces {
			return opts, toolUsage(fmt.Sprintf("the identity sees %d namespaces and the server caps all-namespaces scans at %d — scope with the namespace argument", len(namespaces), MaxNamespaces))
		}
	}
	return opts, nil
}

// callScan runs the scan engine and returns the versioned JSON — the
// SAME bytes the CLI's -o json renders for the same scope.
func (s *ScanHandler) callScan(ctx context.Context, args json.RawMessage) (string, *rpcError) {
	var a scanArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return "", toolUsage("invalid arguments: " + err.Error())
	}
	olderThan, terr := a.olderThan()
	if terr != nil {
		return "", terr
	}
	recipes, terr := a.recipeNames()
	if terr != nil {
		return "", terr
	}
	opts, terr := s.resolveToolScope(&a, olderThan, recipes)
	if terr != nil {
		return "", terr
	}
	result, err := scan.RunWithClients(ctx, s.clients, opts)
	if err != nil {
		return "", scanErrToTool(err)
	}
	text, err := renderScanJSON(&result.Report)
	if err != nil {
		return "", toolFailure("render: " + err.Error())
	}
	return capText(text), nil
}

// callEmit runs the scan for the scope and returns the emitted policy
// documents as text (--- separated), exactly the CLI's stdout form.
// dryRun: true is hardcoded by the renderer; no input reaches it.
func (s *ScanHandler) callEmit(ctx context.Context, args json.RawMessage) (string, *rpcError) {
	var a scanArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return "", toolUsage("invalid arguments: " + err.Error())
	}
	olderThan, terr := a.olderThan()
	if terr != nil {
		return "", terr
	}
	recipes, terr := a.recipeNames()
	if terr != nil {
		return "", terr
	}
	opts, terr := s.resolveToolScope(&a, olderThan, recipes)
	if terr != nil {
		return "", terr
	}
	result, err := scan.RunWithClients(ctx, s.clients, opts)
	if err != nil {
		return "", scanErrToTool(err)
	}
	if result.Report.Summary.TotalCandidates == 0 {
		return "no candidates in scope — nothing to emit (scan finds; the controller enforces)", nil
	}
	groups := scan.BuildEmitGroups(&result.Report, olderThan, result.LabelsForEmit)
	parts := make([]string, 0, len(groups))
	for i := range groups {
		parts = append(parts, scan.RenderPolicies(&groups[i]))
	}
	return capText(stringsJoinSep(parts, "---\n")), nil
}

func stringsJoinSep(parts []string, sep string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += sep
		}
		out += p
	}
	return out
}

// callExplain answers WHY one object grades the way it does by calling
// scan.Explain — the SAME evaluators the scan uses, no second
// implementation, no drift.
func (s *ScanHandler) callExplain(ctx context.Context, args json.RawMessage) (string, *rpcError) {
	var a struct {
		Kind      string `json:"kind"`
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
		Recipe    string `json:"recipe"`
		OlderThan string `json:"older_than"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", toolUsage("invalid arguments: " + err.Error())
	}
	if a.Kind == "" || a.Namespace == "" || a.Name == "" {
		return "", toolUsage("kind, namespace and name are required")
	}
	olderThan := 24 * time.Hour
	if a.OlderThan != "" {
		d, err := time.ParseDuration(a.OlderThan)
		if err != nil || d <= 0 {
			return "", toolUsage(fmt.Sprintf("invalid older_than %q", a.OlderThan))
		}
		olderThan = d
	}
	text, err := scan.Explain(ctx, s.clients, a.Kind, a.Namespace, a.Name, a.Recipe, olderThan)
	if err != nil {
		return "", scanErrToTool(err)
	}
	return capText(text), nil
}

// scanErrToTool maps the engine's typed errors// scanErrToTool maps the engine's typed errors onto the machine-readable
// tool error codes.
func scanErrToTool(err error) *rpcError {
	var usage *scan.UsageError
	var remote *scan.RemoteError
	var transport *scan.TransportError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		// the server-side per-call bound: a machine-readable timeout code
		// the agent can branch on
		return &rpcError{Code: -32004, Message: "timeout: the tool call exceeded the server's tool-timeout bound (scope down or raise --tool-timeout)"}
	case asScanError(err, &usage):
		return toolUsage(err.Error())
	case asScanError(err, &remote):
		return toolRemote(err.Error())
	case asScanError(err, &transport):
		return toolFailure(err.Error())
	default:
		return toolFailure(err.Error())
	}
}

// fetchOne reads one object through the RIGHT client: ConfigMap/Secret
// via the METADATA client (values never received), Pod/Job/ReplicaSet via
// the typed client (status the evaluators need). Returns the object as
// metav1.Object plus the typed list wrapper for the evaluators (nil for
// the metadata kinds).
// asScanError is errors.As scoped to the engine's typed errors.
func asScanError(err error, target any) bool { return errors.As(err, target) }

// renderScanJSON is the shared renderer binding (the CLI's -o json and
// the scan tool use the SAME function — the no-fork guard for the
// zen-cleaner.scan/v1 schema).
var renderScanJSON = scan.RenderJSON

// capText bounds the result text (the bounded law): over the cap the
// text is truncated WITH a stated marker, never silently.
func capText(text string) string {
	if len(text) <= ResultTextCap {
		return text
	}
	return text[:ResultTextCap] + "\n... [truncated at the 1 MiB result cap]"
}
