# go-local-fix-loop

`fix-loop` runs the checks of a repository and, while they fail, asks a local
[Ollama](https://ollama.com) model for edits, writes them and checks again. Only the files you list
can change, and the run stops after a number of rounds or a time limit. The result is a JSON report
with the time and tokens per second of every round.

## Install

Clone this repository, then build the command with Go:

```bash
go build -o fix-loop ./cmd/fix-loop
```

It needs a running Ollama server with the model already pulled, and `sh` in the `PATH` (on Windows,
the one of Git Bash).

## Usage

From the command line:

```bash
fix-loop --editable main.go,internal/parser/parser.go --rounds 5 --timeout 300 --apply ../my-repo
```

Without `--apply` the run works on a temporary copy, which is deleted at the end: the repository does
not change and the report shows the proposed edits.

| Option | Default | Meaning |
| --- | --- | --- |
| `--editable` | required | Comma-separated files the model may change, relative to the repository. No folders or patterns. |
| `--rounds` | `5` | Maximum number of model calls. |
| `--timeout` | `300` | Limit for the whole run, in seconds. |
| `--apply` | off | Change the repository itself. |
| `--check-cmd` | `make ci` | Program and arguments that run the checks, split at spaces. No shell reads it, so quotes, pipes and `&&` have no meaning: put them in a script and pass `sh checks.sh`. |
| `--ollama-url` | `http://localhost:11434` | Base URL of the Ollama API. |
| `--model` | `llama3` | Ollama model name. |

Exit codes: `0` the checks pass, `1` they do not, `2` wrong options.

The report goes to standard output and the log of rejected edits to standard error:

```json
{
  "rounds": [
    {
      "round": 1,
      "total_seconds": 6.4,
      "tokens_per_second": 41.7,
      "generated_tokens": 180,
      "edits": [
        { "path": "main.go", "content": "package main\n", "applied": true },
        { "path": "go.mod", "content": "module x\n", "applied": false, "error": "file not editable" }
      ]
    }
  ],
  "outcome": "success",
  "total_seconds": 7.1
}
```

`outcome` is `success`, `max_rounds`, `timeout` or `error`. There are no rounds when the checks
already pass. A rejected edit carries `"error": "file not editable"`. Limits: the prompt includes at
most the last 32 KiB of check output; editable files are read and written up to 1 MiB; the Ollama
answer is read up to 10 MiB.

## Library

```go
package main

import (
	"context"
	"github.com/Trysac/u1505-go-local-fix-loop"
)

func main() {
	_, _ = golocalfixloop.Run(context.Background(), golocalfixloop.Config{EditablePaths: []string{"main.go"}}, "../my-repo")
}
```

`Run(ctx, Config, repoDir)` returns a `Report` and an error. `err` is only for an invalid
configuration. Everything else is in the report. The `Config` object carries the options listed
above; the example sets `EditablePaths` and leaves `Apply` at its default.

## Safety

The check command runs code the model wrote, also without `--apply`. Read
[docs/SECURITY.md](docs/SECURITY.md) before you use it on a repository you care about.
