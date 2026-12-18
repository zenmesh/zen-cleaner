// Copyright 2026 Zen Mesh. All rights reserved.

// The stdio transport (R051 N3 continuation): the JSON-RPC lines over
// the process stdio — the initialize handshake, tools/list, and the
// tools/call for the read-only family. DEFAULT-DENY: without the mode
// env the transport refuses every call with the typed denial (the
// tools neither enumerate nor answer).
package mcpserver

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
)

// rpcRequest is one JSON-RPC 2.0 message. ID == nil marks a
// notification (no response is ever written for it — the JSON-RPC law
// strict clients rely on for notifications/initialized).
type rpcRequest struct {
	ID     *int            `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Handler is the tool-family seam behind the shared stdio loop: the
// controller-posture adapter (entitlement/health) and the scan server
// (scan / explain_candidate / emit_policy) both ride it. CallErrors must
// carry a machine-readable code+message (the structured-error law).
type Handler interface {
	ServerName() string
	Tools() []Tool // nil = the family is denied (tools/list refuses)
	Call(name string, args json.RawMessage) (resultText string, callErr *rpcError)
}

// ServeStdio is the shared JSON-RPC loop: initialize (the handshake),
// tools/list, tools/call — dispatching every tool call through the
// Handler. Blocks until the input closes. Notifications (id == nil) are
// never answered (the JSON-RPC law).
func ServeStdio(in io.Reader, out io.Writer, h Handler) error {
	scanner := bufio.NewScanner(in)
	enc := json.NewEncoder(out)
	for scanner.Scan() {
		var req rpcRequest
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			continue // not JSON: skip the line (the transport's tolerance)
		}
		if req.ID == nil {
			continue // a notification: never answered (the JSON-RPC law)
		}
		switch req.Method {
		case "initialize":
			res := map[string]interface{}{
				"protocolVersion": "2025-03-26",
				"capabilities":    map[string]interface{}{"tools": map[string]bool{"listChanged": false}},
				"serverInfo":      map[string]string{"name": h.ServerName(), "version": "0.1.0"},
			}
			b, _ := json.Marshal(res)
			_ = enc.Encode(map[string]interface{}{"jsonrpc": "2.0", "id": *req.ID, "result": json.RawMessage(b)})
		case "tools/list":
			tools := h.Tools()
			if tools == nil {
				_ = enc.Encode(map[string]interface{}{"jsonrpc": "2.0", "id": *req.ID,
					"error": rpcError{Code: -32601, Message: "not enabled (default-deny)"}})
				continue
			}
			b, _ := json.Marshal(map[string]interface{}{"tools": tools})
			_ = enc.Encode(map[string]interface{}{"jsonrpc": "2.0", "id": *req.ID, "result": json.RawMessage(b)})
		case "tools/call":
			var call struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments,omitempty"`
			}
			_ = json.Unmarshal(req.Params, &call)
			// the MCP convention: the tool's arguments live UNDER
			// params.arguments — the handler receives exactly those
			text, callErr := h.Call(call.Name, call.Arguments)
			if callErr != nil {
				_ = enc.Encode(map[string]interface{}{"jsonrpc": "2.0", "id": *req.ID,
					"error": *callErr})
				continue
			}
			b, _ := json.Marshal(map[string]interface{}{"content": []map[string]string{{"type": "text", "text": text}}})
			_ = enc.Encode(map[string]interface{}{"jsonrpc": "2.0", "id": *req.ID, "result": json.RawMessage(b)})
		default:
			_ = enc.Encode(map[string]interface{}{"jsonrpc": "2.0", "id": *req.ID,
				"error": rpcError{Code: -32601, Message: fmt.Sprintf("unknown method %q", req.Method)}})
		}
	}
	return scanner.Err()
}

// RunStdio serves the JSON-RPC transport on the process stdio (blocks
// until the input closes). The calls are typed: initialize (the
// handshake), tools/list (the read-only family or the typed denial),
// tools/call (the read-only tools only).
func (a *Adapter) RunStdio(in io.Reader, out io.Writer) error {
	return ServeStdio(in, out, adapterHandler{a})
}

// adapterHandler adapts the controller-posture adapter to the shared
// loop, preserving its exact contract: the default-deny denials and the
// EMPTY-body stdio posture (81fa94e) for unwired providers.
type adapterHandler struct{ a *Adapter }

func (h adapterHandler) ServerName() string { return "zen-cleaner" }

func (h adapterHandler) Tools() []Tool { return h.a.Tools() }

func (h adapterHandler) Call(name string, _ json.RawMessage) (string, *rpcError) {
	if !h.a.enabled {
		return "", &rpcError{Code: -32601, Message: ErrNotEnabled.Error()}
	}
	// The stdio posture (81fa94e's contract): with no provider wired, the
	// read-only tools answer the EMPTY body — never a panic, never a
	// fabricated posture.
	switch name {
	case "entitlement_status":
		if h.a.ent == nil {
			return "{}", nil
		}
		return h.a.ent.EntitlementSummary(), nil
	case "health_summary":
		if h.a.health == nil {
			return "{}", nil
		}
		return h.a.health.HealthSummary(), nil
	default:
		return "{}", nil
	}
}

var _ = fmt.Sprintf
