# Use configuration object with injectable dependencies for testability

Status: accepted (generated, pending human review)

## Context

The fix loop must be testable without real network or file system access. The specification requires replaying recorded Ollama responses and verifying repository state changes.

## Decision

Define a Config struct that includes EditablePaths, limits, optional CheckFunc, HTTPClient, and Logger. The Run function uses these injected dependencies when provided; otherwise it falls back to real implementations (shell command, default HTTP client, discard logger).

## Consequences

Tests can simulate check sequences and Ollama responses with httptest servers and custom check functions. Production code remains straightforward with defaults. The HTTP client and checker are abstracted, making the core loop deterministic and independent of external services.
