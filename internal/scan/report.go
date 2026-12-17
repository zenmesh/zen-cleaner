// Copyright 2026 Zen Mesh. All rights reserved.

package scan

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"sigs.k8s.io/yaml"
)

// RenderTable renders the human report: the candidate rows, the honest
// skip/exclusion sections, and the summary footer (the shareable
// artifact). Deterministic given the same report.
func RenderTable(r *Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "scan: %s | scope: %s | ttl: %s | recipes: %s\n",
		r.Context, r.NamespaceScope, r.OlderThan, strings.Join(r.Recipes, ","))

	if len(r.Candidates) == 0 {
		fmt.Fprintf(&b, "\nno candidates (scanned %d objects; %d excluded; %d skipped probes)\n",
			r.Summary.ScannedObjects, r.Summary.Excluded, r.Summary.SkippedProbes)
	} else {
		fmt.Fprintf(&b, "\n%-14s %-11s %-42s %-8s %-24s %-9s %s\n",
			"NAMESPACE", "KIND", "NAME", "AGE", "RECIPE", "GRADE", "REASON")
		for _, c := range r.Candidates {
			fmt.Fprintf(&b, "%-14s %-11s %-42s %-8s %-24s %-9s %s\n",
				trunc(c.Namespace, 14), trunc(c.Kind, 11), trunc(c.Name, 42), c.Age, c.Recipe, string(c.Grade), c.Reason)
		}
	}

	if len(r.Excluded) > 0 {
		fmt.Fprintf(&b, "\nexcluded (%d) — protected, never candidates:\n", len(r.Excluded))
		for _, e := range r.Excluded {
			fmt.Fprintf(&b, "  %s %s/%s: %s\n", e.Namespace, e.Kind, e.Name, e.Reason)
		}
	}
	if len(r.Skipped) > 0 {
		fmt.Fprintf(&b, "\nskipped (%d) — absence of data is not zero:\n", len(r.Skipped))
		for _, s := range r.Skipped {
			fmt.Fprintf(&b, "  %s %s: %s\n", s.Namespace, s.Kind, s.Reason)
		}
	}

	// the summary footer
	recipes := make([]string, 0, len(r.Summary.PerRecipe))
	for k := range r.Summary.PerRecipe {
		recipes = append(recipes, k)
	}
	sort.Strings(recipes)
	counts := make([]string, 0, len(recipes))
	for _, k := range recipes {
		counts = append(counts, fmt.Sprintf("%s=%d", k, r.Summary.PerRecipe[k]))
	}
	fmt.Fprintf(&b, "\nsummary: %d candidate(s)", r.Summary.TotalCandidates)
	if len(counts) > 0 {
		fmt.Fprintf(&b, " [%s]", strings.Join(counts, ", "))
	}
	fmt.Fprintf(&b, ", %d excluded, %d skipped probes, %d object(s) scanned in %d namespace(s)",
		r.Summary.Excluded, r.Summary.SkippedProbes, r.Summary.ScannedObjects, r.Summary.ScannedNamespaces)
	if r.Truncated {
		fmt.Fprintf(&b, "\ntruncated — resume with --continue %s", r.ContinueToken)
	}
	b.WriteString("\n")
	return b.String()
}

// RenderJSON renders the versioned schema (deterministic field order,
// two-space indent).
func RenderJSON(r *Report) (string, error) {
	buf := &bytes.Buffer{}
	enc := json.NewEncoder(buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(r); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// RenderYAML renders the same document as YAML (JSON→YAML mapping, so
// the schema key carries over).
func RenderYAML(r *Report) (string, error) {
	j, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	out, err := yaml.JSONToYAML(j)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func trunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}
