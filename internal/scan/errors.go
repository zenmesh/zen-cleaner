// Copyright 2026 Zen Mesh. All rights reserved.

package scan

// The error classes map to the zen exit-code standard (0 ok · 1 failure ·
// 2 usage · 3 remote non-2xx). scan classifies at the source so the cmd
// layer never string-matches.

// UsageError is a caller mistake (bad flags, unknown recipe, impossible
// combination) — exit 2.
type UsageError struct{ msg string }

func (e *UsageError) Error() string { return e.msg }

// TransportError is a local connection failure (kubeconfig unresolvable,
// cluster unreachable) — exit 1.
type TransportError struct{ cause error }

func (e *TransportError) Error() string { return e.cause.Error() }
func (e *TransportError) Unwrap() error { return e.cause }

// RemoteError is a Kubernetes API server rejection that is not an honest
// skip (non-Forbidden API failures) — exit 3 (remote non-2xx).
type RemoteError struct{ cause error }

func (e *RemoteError) Error() string { return e.cause.Error() }
func (e *RemoteError) Unwrap() error { return e.cause }

// The constructors (exported for the consumer tests — the MCP layer's
// error-mapping test constructs the classes through these).

func NewUsageError(msg string) error      { return &UsageError{msg: msg} }
func NewTransportError(cause error) error { return &TransportError{cause: cause} }
func NewRemoteError(cause error) error    { return &RemoteError{cause: cause} }
