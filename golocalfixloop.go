package golocalfixloop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Error is the error type of the package. Code is stable and machine-readable.
type Error struct {
	Code string
	Msg  string
	Err  error
}

// Error returns the message, or the code when there is no message.
func (e *Error) Error() string {
	if e.Msg != "" {
		return e.Msg
	}
	return e.Code
}

// Unwrap returns the underlying error, if any.
func (e *Error) Unwrap() error { return e.Err }

// Sentinel errors. Run returns errors that match ErrInvalidConfig; the messages of the others
// appear in the report.
var (
	ErrFileNotEditable  = &Error{Code: "file_not_editable", Msg: "file not editable"}
	ErrInvalidConfig    = &Error{Code: "invalid_config", Msg: "invalid configuration"}
	ErrTimeout          = &Error{Code: "timeout", Msg: "time limit exceeded"}
	ErrMaxRoundsReached = &Error{Code: "max_rounds_reached", Msg: "maximum rounds reached"}
)

// Values of Report.Outcome.
const (
	OutcomeSuccess   = "success"    // the checks pass
	OutcomeMaxRounds = "max_rounds" // the checks still fail after the last round
	OutcomeTimeout   = "timeout"    // the time limit ran out
	OutcomeError     = "error"      // the checks or Ollama could not be run, or the context was canceled
)

// Config holds the options of Run. Zero values mean the defaults of DefaultConfig.
type Config struct {
	EditablePaths []string      // files the model may change, relative to the repository; required
	MaxRounds     int           // model calls allowed, default 5
	Timeout       time.Duration // limit for the whole run, default 300 s
	Apply         bool          // work on the repository itself instead of a temporary copy
	CheckCommand  string        // program and arguments split at spaces, run without a shell, default "make ci"
	OllamaURL     string        // base URL, default "http://localhost:11434"
	Model         string        // model name, default "llama3"
	HTTPClient    *http.Client  // default http.DefaultClient
	Logger        *log.Logger   // default: discard

	// CheckFunc, when set, replaces CheckCommand. It returns the output and exit code of the checks.
	CheckFunc func(ctx context.Context, repoDir string) (string, int, error)
}

// DefaultConfig returns the default limits, check command and Ollama settings.
func DefaultConfig() Config {
	return Config{
		MaxRounds:    5,
		Timeout:      300 * time.Second,
		CheckCommand: "make ci",
		OllamaURL:    "http://localhost:11434",
		Model:        "llama3",
	}
}

// Report is the result of a run.
type Report struct {
	Rounds       []RoundReport `json:"rounds"`
	Outcome      string        `json:"outcome"`
	TotalSeconds float64       `json:"total_seconds"`
	Error        string        `json:"error,omitempty"`
}

// RoundReport describes one round: a model call, its edits and the checks that follow them.
type RoundReport struct {
	Round           int     `json:"round"`
	TotalSeconds    float64 `json:"total_seconds"`
	TokensPerSecond float64 `json:"tokens_per_second"`
	GeneratedTokens int     `json:"generated_tokens"`
	Edits           []Edit  `json:"edits,omitempty"`
	Error           string  `json:"error,omitempty"`
}

// Edit records a file change proposed by the model. Applied is true only when the file was written
// in the repository itself, never for a change made in the temporary copy.
type Edit struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Applied bool   `json:"applied"`
	Error   string `json:"error,omitempty"`
}

// Run checks the repository and, while the checks fail, asks the model for edits, writes the ones
// allowed by cfg.EditablePaths and checks again. Without cfg.Apply all of it happens in a temporary
// copy, so repoDir is not changed.
//
// The error is non-nil only for an invalid configuration. Every other result, including a timeout,
// is in the report.
func Run(ctx context.Context, cfg Config, repoDir string) (*Report, error) {
	cfg, err := withDefaults(cfg)
	if err != nil {
		return nil, err
	}
	editable, err := cleanEditable(cfg.EditablePaths)
	if err != nil {
		return nil, err
	}
	root, err := filepath.Abs(repoDir)
	if err != nil {
		return nil, invalidConfig("repository: %v", err)
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return nil, invalidConfig("repository is not a directory: %s", repoDir)
	}

	start := time.Now()
	limited, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()

	l := &loop{cfg: cfg, dir: root, editable: editable, report: &Report{Rounds: []RoundReport{}}}
	err = l.run(limited)
	switch {
	case err == nil:
		l.report.Outcome = OutcomeSuccess
	case errors.Is(err, ErrMaxRoundsReached):
		l.report.Outcome = OutcomeMaxRounds
	case ctx.Err() == nil && limited.Err() != nil:
		l.report.Outcome = OutcomeTimeout
		err = ErrTimeout
	default:
		l.report.Outcome = OutcomeError
	}
	if err != nil {
		l.report.Error = err.Error()
	}
	l.report.TotalSeconds = time.Since(start).Seconds()
	return l.report, nil
}

func invalidConfig(format string, args ...any) error {
	return &Error{Code: ErrInvalidConfig.Code, Msg: fmt.Sprintf(format, args...), Err: ErrInvalidConfig}
}

func withDefaults(cfg Config) (Config, error) {
	def := DefaultConfig()
	if cfg.MaxRounds < 0 || cfg.Timeout < 0 {
		return cfg, invalidConfig("rounds and timeout must not be negative")
	}
	if cfg.MaxRounds == 0 {
		cfg.MaxRounds = def.MaxRounds
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = def.Timeout
	}
	if strings.TrimSpace(cfg.CheckCommand) == "" {
		cfg.CheckCommand = def.CheckCommand
	}
	if cfg.OllamaURL == "" {
		cfg.OllamaURL = def.OllamaURL
	}
	if cfg.Model == "" {
		cfg.Model = def.Model
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = http.DefaultClient
	}
	if cfg.Logger == nil {
		cfg.Logger = log.New(io.Discard, "", 0)
	}
	u, err := url.Parse(cfg.OllamaURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return cfg, invalidConfig("Ollama URL must be an http or https URL: %q", cfg.OllamaURL)
	}
	cfg.OllamaURL = strings.TrimRight(cfg.OllamaURL, "/")
	return cfg, nil
}

func cleanEditable(paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, invalidConfig("at least one editable path is required")
	}
	cleaned := make([]string, 0, len(paths))
	for _, p := range paths {
		c := filepath.Clean(p)
		if p == "" || c == "." || !filepath.IsLocal(c) {
			return nil, invalidConfig("editable path must name a file inside the repository: %q", p)
		}
		cleaned = append(cleaned, c)
	}
	return cleaned, nil
}

// loop is the state of one run.
type loop struct {
	cfg      Config
	dir      string // the repository, or its temporary copy
	editable []string
	report   *Report
}

// run returns nil when the checks pass.
func (l *loop) run(ctx context.Context) error {
	if !l.cfg.Apply {
		tmp, err := os.MkdirTemp("", "fix-loop-")
		if err != nil {
			return fmt.Errorf("temporary copy: %w", err)
		}
		defer func() {
			if err := os.RemoveAll(tmp); err != nil {
				l.cfg.Logger.Printf("temporary copy not removed: %v", err)
			}
		}()
		if err := copyTree(ctx, l.dir, tmp); err != nil {
			return fmt.Errorf("temporary copy: %w", err)
		}
		l.dir = tmp
	}

	output, passed, err := l.check(ctx)
	if err != nil || passed {
		return err
	}
	var problems []string // what was wrong with the previous answer
	for n := 1; n <= l.cfg.MaxRounds; n++ {
		start := time.Now()
		round := RoundReport{Round: n}
		var changed bool
		changed, problems, err = l.askAndEdit(ctx, &round, output, problems)
		if err == nil && changed {
			output, passed, err = l.check(ctx)
		}
		if err != nil {
			round.Error = err.Error()
		}
		round.TotalSeconds = time.Since(start).Seconds()
		l.report.Rounds = append(l.report.Rounds, round)
		if err != nil || passed {
			return err
		}
	}
	return ErrMaxRoundsReached
}

// askAndEdit makes the model call of a round and writes its edits. It reports whether a file changed
// and what the model has to be told next time. An unusable answer is a problem, not an error.
func (l *loop) askAndEdit(ctx context.Context, round *RoundReport, output string, problems []string) (bool, []string, error) {
	answer, err := l.ask(ctx, l.prompt(output, problems))
	if errors.Is(err, errMalformedAnswer) {
		round.Error = err.Error()
		l.cfg.Logger.Printf("round %d: %v", round.Round, err)
		return false, []string{err.Error()}, nil
	}
	if err != nil {
		return false, nil, err
	}
	round.GeneratedTokens = answer.tokens
	round.TokensPerSecond = answer.tokensPerSecond

	edits, err := parseEdits(answer.content)
	if err != nil {
		round.Error = err.Error()
		l.cfg.Logger.Printf("round %d: %v", round.Round, err)
		return false, []string{err.Error()}, nil
	}
	changed := false
	var next []string
	for _, e := range edits {
		written, err := l.write(e)
		edit := Edit{Path: e.Path, Content: e.Content, Applied: written && l.cfg.Apply}
		if err != nil {
			edit.Error = err.Error()
			next = append(next, fmt.Sprintf("edit of %q rejected: %v", e.Path, err))
			l.cfg.Logger.Printf("round %d: edit of %q rejected: %v", round.Round, e.Path, err)
		}
		changed = changed || written
		round.Edits = append(round.Edits, edit)
	}
	if !changed {
		next = append(next, "the answer changed no file")
	}
	return changed, next, nil
}
