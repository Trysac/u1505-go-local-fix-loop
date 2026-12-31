# Architecture

One Go package, `golocalfixloop`, with the command `cmd/fix-loop` on top of it. It uses only the
standard library.

| File | Content |
| --- | --- |
| `golocalfixloop.go` | `Config`, `Report`, `Run` and the loop |
| `ollama.go` | The prompt, the `/api/chat` call and the parsing of the answer |
| `repo.go` | The check command, file reads and writes, the temporary copy |
| `cmd/fix-loop/main.go` | Options, JSON output and exit codes |

## The loop

1. `Run` validates the configuration. Without `Apply` it copies the repository to a temporary folder
   and works there ([decision 0003](decisions/0003-run-without-apply-in-a-temporary-copy.md)).
2. It runs the checks. If they pass, the outcome is `success`, with no rounds.
3. A round is one model call. The prompt has the end of the check output, the content of the editable
   files and what was wrong with the previous answer. The answer must be JSON with an `edits` array.
4. Each edit is written or rejected. A path that is not in the editable list gets
   `file not editable`, in the log and in the report.
5. If a file changed, the checks run again. If not, the next round starts at once.
6. The loop ends when the checks pass, the rounds run out or the time limit is reached.

A malformed answer costs one round and is reported back to the model. A failed connection or an HTTP
error status ends the run with the outcome `error`.

## Measures

`tokens_per_second` is `eval_count` divided by `eval_duration`, both reported by Ollama. If Ollama
does not report the duration, the time of the request is used. `total_seconds` covers the model call,
the edits and the checks after them.

## Limits

| What | Limit |
| --- | --- |
| Check output in the prompt | last 32 KiB |
| Editable file, read or written | 1 MiB |
| Ollama answer | 10 MiB |

## Tests

`CheckFunc`, `HTTPClient` and `Logger` can be replaced
([decision 0002](decisions/0002-use-configuration-object-with-injectable-dependencies-for-te.md)).
The tests use a local HTTP server that replays recorded answers, and check that no connection goes to
Ollama's port. The command is built and run as a process.
