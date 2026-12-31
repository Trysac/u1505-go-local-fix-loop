// Package golocalfixloop is a small, dependency-free Go library: Go CLI that runs a repo's checks and asks a local Ollama model for fixes in rounds, limited to an editable file list, with caps and per-round speed metrics
//
// The public API is every exported identifier of this root package. Functions are pure: they do
// no I/O, keep no global mutable state and report invalid input through returned errors.
package golocalfixloop
