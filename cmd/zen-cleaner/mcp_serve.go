// Copyright 2026 Zen Mesh. All rights reserved.

package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/zenmesh/zen-cleaner/internal/mcpserver"
)

// mcpServeHelp is STATIC — byte-identical across the three invocation
// surfaces (the argv[0]-agnostic law). Stdio transport ONLY: there is no
// HTTP listener and this tranche must never grow one (the ticket's
// boundary law — a standing network API on a tool that inventories
// Secret metadata is an attack surface OSS cleaner does not need).
const mcpServeHelp = `zen-cleaner mcp serve — the read-only scan MCP server (stdio)

Serves exactly three tools to an AI agent over the MCP stdio transport:

  scan              the read-only cluster scan (the zen-cleaner.scan/v1
                    JSON; ConfigMaps/Secrets listed metadata-only — their
                    values are never received; unlistable namespaces are
                    honest skipped entries)
  explain_candidate why one object grades the way it does (facts only:
                    exclusion status, owner, age vs the TTL, terminal
                    state, the reference checks and their limits)
  emit_policy       dryRun-only ZenCleanerPolicy YAML as text (one per
                    kind+namespace; selectors never broader than the
                    scan). dryRun: true is unconditional — no input
                    removes it. The tool never applies anything.

Read-only, always: there is no delete/patch/apply path in this server.
The agent's authority is exactly the operator's RBAC — the server adds
no privilege of its own.

Invocations (identical behavior, same binary):
  zen cleaner mcp serve ...       # via the zen dispatcher
  zen-cleaner mcp serve ...       # standalone
  kubectl zen_cleaner mcp serve   # the krew-installed plugin

Flags:
      --kubeconfig <path>   explicit kubeconfig (default: standard rules)
      --context <name>      kubeconfig context override
      --tool-timeout <dur>  the server-side bound per tool call (default
                            60s — an agent looping scan must not become
                            a load generator)
      --max-objects <n>     the total-object cap per scan tool call
                            (default 20000; truncation is honest)

Exit codes: 0 the stdio session ended · 1 failure · 2 usage.
`

// mcpServeMain is the `mcp serve` entry (the grammar front door routes
// it; all three surfaces arrive at the same function). It never inspects
// argv[0]. Returns the process exit code.
func mcpServeMain(args []string) int {
	fs := flag.NewFlagSet("mcp-serve", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() { fmt.Fprint(os.Stderr, mcpServeHelp) }
	kubeconfig := fs.String("kubeconfig", "", "")
	kubeContext := fs.String("context", "", "")
	toolTimeout := fs.String("tool-timeout", "60s", "")
	maxObjects := fs.Int64("max-objects", 20000, "")
	if err := fs.Parse(args); err != nil {
		fmt.Fprint(os.Stderr, mcpServeHelp)
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "mcp serve: unexpected argument %q\n", fs.Arg(0))
		fmt.Fprint(os.Stderr, mcpServeHelp)
		return 2
	}
	timeout, err := time.ParseDuration(*toolTimeout)
	if err != nil || timeout <= 0 {
		fmt.Fprintf(os.Stderr, "mcp serve: invalid --tool-timeout %q (a positive Go duration)\n", *toolTimeout)
		return 2
	}
	server, err := mcpserver.NewScan(mcpserver.ScanOptions{
		Kubeconfig:  *kubeconfig,
		Context:     *kubeContext,
		ToolTimeout: timeout,
		MaxObjects:  *maxObjects,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "mcp serve: %v\n", err)
		return 1
	}
	fmt.Fprintf(os.Stderr, "mcp serve: ready — %d read-only tools (scan, explain_candidate, emit_policy); stdio only\n", len(server.Tools()))
	if err := server.RunStdio(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "mcp serve: the stdio session failed: %v\n", err)
		return 1
	}
	return 0
}
