// Command fix-loop asks a local Ollama model to fix the failing checks of a repository.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strings"
	"time"

	golocalfixloop "github.com/Trysac/u1505-go-local-fix-loop"
)

// Exit codes.
const (
	exitFixed    = 0 // the checks pass
	exitNotFixed = 1 // rounds or time ran out, or the checks or Ollama could not be run
	exitUsage    = 2 // wrong options
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	def := golocalfixloop.DefaultConfig()
	flags := flag.NewFlagSet("fix-loop", flag.ContinueOnError)
	flags.SetOutput(stderr)
	editable := flags.String("editable", "", "comma-separated `list` of files the model may change, relative to REPO (required)")
	rounds := flags.Int("rounds", def.MaxRounds, "maximum number of model calls")
	timeout := flags.Int("timeout", int(def.Timeout/time.Second), "limit for the whole run, in `seconds`")
	apply := flags.Bool("apply", false, "change REPO itself; without it the run works on a temporary copy")
	checkCmd := flags.String("check-cmd", def.CheckCommand, "`command` that runs the checks, split at spaces and run without a shell")
	ollamaURL := flags.String("ollama-url", def.OllamaURL, "base `URL` of the Ollama API")
	model := flags.String("model", def.Model, "Ollama model `name`")
	flags.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "usage: fix-loop --editable LIST [--rounds N] [--timeout S] [--apply] REPO")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitFixed
		}
		return exitUsage
	}
	if flags.NArg() != 1 {
		flags.Usage()
		return exitUsage
	}
	if *editable == "" || *rounds < 1 || *timeout < 1 {
		_, _ = fmt.Fprintln(stderr, "fix-loop: --editable is required; --rounds and --timeout must be at least 1")
		return exitUsage
	}
	paths := strings.Split(*editable, ",")
	for i := range paths {
		paths[i] = strings.TrimSpace(paths[i])
	}

	report, err := golocalfixloop.Run(ctx, golocalfixloop.Config{
		EditablePaths: paths,
		MaxRounds:     *rounds,
		Timeout:       time.Duration(*timeout) * time.Second,
		Apply:         *apply,
		CheckCommand:  *checkCmd,
		OllamaURL:     *ollamaURL,
		Model:         *model,
		Logger:        log.New(stderr, "fix-loop: ", 0),
	}, flags.Arg(0))
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "fix-loop: %v\n", err)
		return exitUsage
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(report); err != nil {
		_, _ = fmt.Fprintf(stderr, "fix-loop: report: %v\n", err)
		return exitNotFixed
	}
	if report.Outcome != golocalfixloop.OutcomeSuccess {
		_, _ = fmt.Fprintf(stderr, "fix-loop: %s\n", report.Error)
		return exitNotFixed
	}
	return exitFixed
}
