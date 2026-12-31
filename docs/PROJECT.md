# Project record

- **Name**: go-local-fix-loop
- **Purpose**: bounded fix loop using a local Ollama model, restricted to an editable file list, with per-round metrics.
- **Language**: Go (>=1.23)
- **License**: See repository LICENSE
- **Repository**: https://github.com/Trysac/u1505-go-local-fix-loop

## Objective

Provide a Go library (`golocalfixloop`) and CLI (`fix-loop`) that run a repository's checks, ask a local Ollama model for fixes in rounds, apply edits only to a listed set of files, stop at a round or time cap, and report per-round timing and token speed.

## Scope

- Run repository checks and feed their failures back to the model between rounds.
- Ask a local Ollama server over its HTTP API for edits.
- Restrict edits to the exact files in the editable list; reject other paths with `file not editable`.
- Support a dry-run mode when `--apply` is not set by working on a temporary copy.
- Default caps of 5 rounds and 300 seconds.
- Emit a JSON report with per-round `total_seconds`, `tokens_per_second`, `generated_tokens`, edits and the final `outcome`.

## Out of scope

- Cloud model providers.
- Commits and pushes.
- Edits outside the editable file list.
