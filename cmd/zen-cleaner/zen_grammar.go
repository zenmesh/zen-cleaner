// Copyright 2026 Zen Mesh. All rights reserved.

package main

// THE ZEN GRAMMAR (the 12-15 unified CLI, the fleet standard — the design:
// coordination/DESIGN-ZEN-CLI-20261215.md): zen-cleaner's binary name
// already matches the zen plugin convention, so the grammar is a
// PRE-PARSER over os.Args: the resource words translate to the
// equivalent flag verbs before flag.Parse runs. The flag flow stays the
// single implementation — the grammar is a front door, never a second
// engine.
//
//   zen cleaner entitlements get   → -entitlement-status (the CleanerGate
//                                    posture; the read-only family)
//   zen cleaner health get         → -health-summary (the process posture)
//   zen cleaner scan ...           → the read-only scan (the policy
//                                    generator; its own flag flow)
//   zen cleaner __complete ...     → the completion entries
//
// The exit codes are the fleet law (0/1/2/3).

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// zenResources is the grammar's resource vocabulary (the typed absent
// surfaces live in internal/ops — a resource outside this set is a new
// OPERATION requiring its own admission, per the ops registry law).
var zenResources = []string{"entitlements", "health", "config"}

// applyZenGrammar translates the zen-grammar arguments into the
// equivalent flag verbs. Returns true when the grammar handled the
// invocation (main exits with the returned code); false when the args
// fall through to the plain flag flow.
func applyZenGrammar(args []string) (bool, int) {
	if len(args) == 0 {
		return false, 0
	}
	switch args[0] {
	case "scan":
		// the process verb: the scan owns its flag flow (it needs
		// kubeconfig/context/-A/-n/-o — the controller's flagset would
		// collide). Same function for every invocation surface: the
		// behavior is argv[0]-agnostic.
		return true, scanMain(args[1:])
	case "mcp":
		// the resource `mcp` + the process verb `serve`: the scan MCP
		// server (stdio; exactly three read-only tools). Explicit
		// invocation IS the opt-in — no env gate on this surface.
		if len(args) >= 2 && args[1] == "serve" {
			return true, mcpServeMain(args[2:])
		}
		fmt.Fprintln(os.Stderr, "usage: zen cleaner mcp serve")
		return true, 2
	case "entitlements":
		if len(args) >= 2 && args[1] == "get" {
			rest := []string{}
			rest = append(rest, args[2:]...)
			os.Args = append([]string{os.Args[0], "-entitlement-status"}, rest...)
			return false, 0 // fall through to the flag flow with the verb set
		}
		fmt.Fprintln(os.Stderr, "usage: zen cleaner entitlements get")
		return true, 2
	case "health":
		if len(args) >= 2 && args[1] == "get" {
			os.Args = append([]string{os.Args[0], "-health-summary"}, args[2:]...)
			return false, 0
		}
		fmt.Fprintln(os.Stderr, "usage: zen cleaner health get")
		return true, 2
	case "config":
		if len(args) >= 2 && (args[1] == "validate" || args[1] == "validate-examples") {
			// the dedicated validator binary owns this op (the ops
			// registry's binding: cmd/validate-examples)
			path, err := os.Executable()
			if err == nil {
				validator := filepath.Join(filepath.Dir(path), "validate-examples")
				if _, statErr := os.Stat(validator); statErr == nil {
					if err := runValidator(append([]string{validator}, args[2:]...)); err != nil {
						return true, 1
					}
					return true, 0
				}
			}
			fmt.Fprintln(os.Stderr, "zen cleaner config validate: the validate-examples binary is not installed alongside zen-cleaner (install it from the same release)")
			return true, 1
		}
		fmt.Fprintln(os.Stderr, "usage: zen cleaner config validate")
		return true, 2
	case "__complete":
		fmt.Print(completeZen(args[1:]))
		return true, 0
	}
	return false, 0
}

// completeZen returns the position-derived completions (the resources,
// then the verbs — bounded, per the grammar law).
func completeZen(args []string) string {
	toComplete := ""
	if len(args) > 0 {
		toComplete = args[len(args)-1]
	}
	var out []string
	if len(args) <= 1 {
		out = append([]string{"scan", "mcp"}, zenResources...)
	} else if args[0] == "scan" || args[0] == "mcp" {
		out = nil // the scan/mcp-serve flags complete through --help (the static text)
	} else {
		switch args[0] {
		case "entitlements", "health":
			out = []string{"get"}
		case "config":
			out = []string{"validate"}
		}
	}
	lines := make([]string, 0, len(out))
	for _, c := range out {
		if strings.HasPrefix(c, toComplete) {
			lines = append(lines, c)
		}
	}
	return strings.Join(lines, "\n")
}

// runValidator execs the validate-examples binary (the grammar front door
// never re-implements the operation).
func runValidator(argv []string) error {
	fmt.Fprintf(os.Stderr, "zen cleaner: delegating to %s\n", argv[0])
	proc := exec.Command(argv[0], argv[1:]...)
	proc.Stdin = os.Stdin
	proc.Stdout = os.Stdout
	proc.Stderr = os.Stderr
	return proc.Run()
}
