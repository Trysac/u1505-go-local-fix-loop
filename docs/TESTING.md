# Testing

## Running

```sh
go test -cover .          # tests with coverage summary
go run ./scripts/check    # every gate, as CI and the factory run it
```

## Policy

- Tests live in package `golocalfixloop_test` and exercise the public API only. They assert return values, returned errors (`errors.Is`) and their messages.
- Tests are deterministic: no network, no wall clock, no dependence on test order.
- The suite verifies that no HTTP connection is made to Ollama's port. `TestMakesNoConnectionToOllama` covers this.
- Each bug fix starts with a failing test that reproduces it.

## Tiers

- Local tier (every gate run): `TestRecordedScenarios` replays six recorded model answers: fixes at the first round, fixes in 3 rounds, exhausts 5 rounds, exhausts 300 seconds, malformed answer, and an attempt to edit a protected file. `TestWithoutApplyRepoIsUnchanged` checks that without `--apply` every file in the original repository keeps the same SHA-256 hash. `TestReportHasTokensPerSecondPerRound` checks that each round reports tokens per second and total seconds in the JSON report. `TestDefaultLimits` checks the default caps of 5 rounds and 300 seconds.
- CI tier: the same gates; no test makes an HTTP call to Ollama.

## Layout

`<file>_test.go` sits next to the file it tests. Fixtures and golden files go in `testdata/`.
