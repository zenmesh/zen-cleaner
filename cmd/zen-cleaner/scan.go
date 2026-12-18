// Copyright 2026 Zen Mesh. All rights reserved.

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zenmesh/zen-cleaner/internal/scan"
)

// scanHelp is STATIC text — byte-identical on every invocation surface
// (zen cleaner scan / zen-cleaner scan / kubectl zen-cleaner scan): the
// argv[0]-agnostic law. Scan is read-only: it never deletes, never
// patches; its only write is a local file the user redirects.
const scanHelp = `zen-cleaner scan — read-only cluster scan: policy generator + report

Scan lists cleanup candidates the ZenCleanerPolicy controller could
enforce and can emit dryRun-only policy YAML tailored to what actually
exists. It never deletes or patches anything (the only write is a local
file you redirect), never requires the controller, and reads Secrets
metadata-only: Secret VALUES are never received, not merely not printed.

Invocations (identical behavior, same binary):
  zen cleaner scan ...            # via the zen dispatcher
  zen-cleaner scan ...            # standalone
  kubectl zen-cleaner scan ...    # the krew-installed kubectl plugin

Usage:
  scan -A
  scan -n <namespace> [--recipe a,b] [--older-than 168h]
  scan -A -o json
  scan -n <ns> --emit-policy > policy.yaml
  scan -n <ns> --emit-policy --emit-helm-values > values.yaml

Flags:`
const scanFlagsHelp = `
  -A, --all-namespaces       scan every namespace visible to the kubeconfig
  -n, --namespace <ns>       scan one namespace (default: the kubeconfig
                             context's default namespace, reported as such)
      --recipe <a,b>         restrict to recipes (default: all):
                             completed-jobs, failed-jobs, dead-pods,
                             empty-replicasets, unreferenced-configmaps,
                             unreferenced-secrets
      --older-than <dur>     the TTL applied to every recipe (default 24h;
                             Go duration: 24h, 168h, 30m)
  -o, --output <fmt>         table (default) | json | yaml (schema
                             zen-cleaner.scan/v1 for json/yaml)
      --kubeconfig <path>    explicit kubeconfig (default: standard rules)
      --context <name>       kubeconfig context override
      --limit <n>            per-List page size (default 500; every list
                             request is bounded — never one unbounded list)
      --max-objects <n>      total-object cap before an honest truncation
                             (default 50000; a continue token is returned)
      --continue <token>     resume a truncated scan (the token from -o json)
      --emit-policy          emit dryRun-only ZenCleanerPolicy YAML (one per
                             kind+namespace group; requires an explicit
                             namespace — with -A also pass --emit-policy-dir)
      --emit-policy-dir <d>  write one policy file per namespace into d
      --emit-helm-values     emit the matching rbac.targetKinds /
                             rbac.deleteNamespaces chart values
      --fail-on-candidates   exit 1 when candidates exist (opt-in CI gate)
      --dry-run              accepted and ignored: scan is already
                             read-only — the flag is an affirmation

Exit codes (the zen standard): 0 ok · 1 failure (--fail-on-candidates
included) · 2 usage · 3 remote non-2xx. Finding candidates is success.
`

// scanInvocation is the parsed, validated scan call (the three surfaces
// translate their argv into exactly this).
type scanInvocation struct {
	all              bool
	ns               string
	out              string
	olderThan        time.Duration
	kubeconfig       string
	kubeContext      string
	recipes          string
	limit            int64
	maxObjects       int64
	continueToken    string
	emitPolicy       bool
	emitPolicyDir    string
	emitValues       bool
	failOnCandidates bool
}

// scanParseFlags parses and validates the scan argv. Non-zero code means
// a usage error (exit 2) — the message is already on stderr.
func scanParseFlags(args []string) (*scanInvocation, int) {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() { fmt.Fprint(os.Stderr, scanHelp+scanFlagsHelp) }

	inv := &scanInvocation{}
	fs.BoolVar(&inv.all, "all-namespaces", false, "")
	fs.BoolVar(&inv.all, "A", false, "")
	fs.StringVar(&inv.ns, "namespace", "", "")
	fs.StringVar(&inv.ns, "n", "", "")
	fs.StringVar(&inv.out, "output", "table", "")
	fs.StringVar(&inv.out, "o", "table", "")
	recipes := fs.String("recipe", "", "")
	olderThan := fs.String("older-than", "24h", "")
	fs.StringVar(&inv.kubeconfig, "kubeconfig", "", "")
	fs.StringVar(&inv.kubeContext, "context", "", "")
	fs.Int64Var(&inv.limit, "limit", 500, "")
	fs.Int64Var(&inv.maxObjects, "max-objects", 50000, "")
	fs.StringVar(&inv.continueToken, "continue", "", "")
	fs.BoolVar(&inv.emitPolicy, "emit-policy", false, "")
	fs.StringVar(&inv.emitPolicyDir, "emit-policy-dir", "", "")
	fs.BoolVar(&inv.emitValues, "emit-helm-values", false, "")
	fs.BoolVar(&inv.failOnCandidates, "fail-on-candidates", false, "")
	dryRun := fs.Bool("dry-run", false, "")
	_ = dryRun // the affirmation: scan is read-only by construction

	if err := fs.Parse(args); err != nil {
		fmt.Fprint(os.Stderr, scanHelp+scanFlagsHelp)
		return nil, 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "scan: unexpected argument %q\n", fs.Arg(0))
		fmt.Fprint(os.Stderr, scanHelp+scanFlagsHelp)
		return nil, 2
	}
	if inv.all && strings.TrimSpace(inv.ns) != "" {
		fmt.Fprintln(os.Stderr, "scan: -A and -n are mutually exclusive")
		return nil, 2
	}
	ttl, err := time.ParseDuration(*olderThan)
	if err != nil || ttl <= 0 {
		fmt.Fprintf(os.Stderr, "scan: invalid --older-than %q (use a positive Go duration, e.g. 24h, 168h)\n", *olderThan)
		return nil, 2
	}
	inv.olderThan = ttl
	switch inv.out {
	case "table", "json", "yaml":
	default:
		fmt.Fprintf(os.Stderr, "scan: invalid -o %q (table|json|yaml)\n", inv.out)
		return nil, 2
	}
	if _, err := scan.ParseRecipes(*recipes); err != nil {
		fmt.Fprintf(os.Stderr, "scan: %v\n", err)
		return nil, 2
	}
	inv.recipes = *recipes
	if inv.emitPolicy && inv.all && strings.TrimSpace(inv.emitPolicyDir) == "" {
		fmt.Fprintln(os.Stderr, "scan: --emit-policy with -A requires --emit-policy-dir (one file per namespace; no cluster-wide policy is invented)")
		return nil, 2
	}
	return inv, 0
}

// scanMain is the scan entry (the grammar front door routes `scan` here;
// the standalone and krew paths arrive at the same function through the
// pre-parser because the argument shape is identical). It never inspects
// argv[0]. Returns the process exit code.
func scanMain(args []string) int {
	inv, code := scanParseFlags(args)
	if code != 0 {
		return code
	}
	selected, err := scan.ParseRecipes(inv.recipes)
	if err != nil {
		fmt.Fprintf(os.Stderr, "scan: %v\n", err)
		return 2
	}
	result, err := scan.Run(context.Background(), scan.Options{
		AllNamespaces: inv.all,
		Namespace:     inv.ns,
		Kubeconfig:    inv.kubeconfig,
		Context:       inv.kubeContext,
		Recipes:       selected,
		OlderThan:     inv.olderThan,
		Limit:         inv.limit,
		MaxObjects:    inv.maxObjects,
		ContinueToken: inv.continueToken,
	})
	if err != nil {
		return scanExitError(err)
	}
	if inv.emitPolicy || inv.emitValues {
		return scanEmit(result, inv.emitPolicy, inv.emitPolicyDir, inv.emitValues, inv.olderThan)
	}
	if err := scanRender(result, inv.out); err != nil {
		fmt.Fprintf(os.Stderr, "scan: %v\n", err)
		return 1
	}
	if inv.failOnCandidates && result.Candidate {
		fmt.Fprintf(os.Stderr, "scan: candidates exist and --fail-on-candidates is set\n")
		return 1
	}
	return 0
}

// scanRender writes the report in the requested format.
func scanRender(result *scan.ScanResult, out string) error {
	switch out {
	case "json":
		text, err := scan.RenderJSON(&result.Report)
		if err != nil {
			return err
		}
		fmt.Print(text)
	case "yaml":
		text, err := scan.RenderYAML(&result.Report)
		if err != nil {
			return err
		}
		fmt.Print(text)
	default:
		fmt.Print(scan.RenderTable(&result.Report))
	}
	return nil
}

// scanEmit renders the policy/values bridge. Policies go to stdout (one
// concatenated stream, --- separated) or one file per namespace under
// --emit-policy-dir; values always go to stdout.
func scanEmit(result *scan.ScanResult, emitPolicy bool, policyDir string, emitValues bool, ttl time.Duration) int {
	groups := scan.BuildEmitGroups(&result.Report, ttl, result.LabelsForEmit)

	if emitValues {
		fmt.Print(scan.RenderHelmValues(groups))
		if !emitPolicy {
			return 0
		}
	}
	if !emitPolicy {
		return 0
	}

	if len(groups) == 0 {
		fmt.Fprintln(os.Stderr, "scan: no candidates — nothing to emit (the controller enforces; scan creates demand)")
		return 0
	}

	if policyDir != "" {
		if err := os.MkdirAll(policyDir, 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "scan: emit dir: %v\n", err)
			return 1
		}
		// one file per NAMESPACE (the -A contract), policies concatenated inside
		byNS := map[string][]string{}
		nsOrder := []string{}
		for _, g := range groups {
			if _, ok := byNS[g.Namespace]; !ok {
				nsOrder = append(nsOrder, g.Namespace)
			}
			byNS[g.Namespace] = append(byNS[g.Namespace], scan.RenderPolicies(&g))
		}
		sortStrings(nsOrder)
		for _, ns := range nsOrder {
			doc := strings.Join(byNS[ns], "\n")
			path := filepath.Join(policyDir, "zen-cleaner-scan-"+ns+".yaml")
			if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
				fmt.Fprintf(os.Stderr, "scan: write %s: %v\n", path, err)
				return 1
			}
			fmt.Fprintf(os.Stderr, "scan: wrote %s\n", path)
		}
		return 0
	}

	// stdout: one --- separated stream
	parts := make([]string, 0, len(groups))
	for i := range groups {
		parts = append(parts, scan.RenderPolicies(&groups[i]))
	}
	fmt.Print(strings.Join(parts, "---\n"))
	return 0
}

// scanExitError maps the typed scan errors onto the zen exit-code
// standard (no string matching).
func scanExitError(err error) int {
	var usage *scan.UsageError
	var remote *scan.RemoteError
	switch {
	case errors.As(err, &usage):
		fmt.Fprintf(os.Stderr, "scan: %v\n", err)
		return 2
	case errors.As(err, &remote):
		fmt.Fprintf(os.Stderr, "scan: %v\n", err)
		return 3
	default:
		fmt.Fprintf(os.Stderr, "scan: %v\n", err)
		return 1
	}
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}
