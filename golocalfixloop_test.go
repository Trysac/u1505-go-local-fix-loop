package golocalfixloop_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	golocalfixloop "github.com/Trysac/u1505-go-local-fix-loop"
)

// chat is a recorded /api/chat response body: 10 tokens generated in half a second.
func chat(content string) string {
	message, err := json.Marshal(content)
	if err != nil {
		panic(err)
	}
	return `{"model":"llama3","message":{"role":"assistant","content":` + string(message) +
		`},"done":true,"eval_count":10,"eval_duration":500000000}`
}

func edits(pathsAndContents ...string) string {
	type edit struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	list := []edit{}
	for i := 0; i < len(pathsAndContents); i += 2 {
		list = append(list, edit{pathsAndContents[i], pathsAndContents[i+1]})
	}
	data, err := json.Marshal(map[string]any{"edits": list})
	if err != nil {
		panic(err)
	}
	return string(data)
}

// hang is a recording entry that never answers: the server waits until the client gives up.
const hang = "hang"

// replay is a local HTTP server that answers with recorded responses, in order.
type replay struct {
	url     string
	client  *http.Client
	mu      sync.Mutex
	prompts []string // user message of every request
	dialed  []string // address of every connection opened by client
}

func newReplay(t *testing.T, recorded ...string) *replay {
	t.Helper()
	r := &replay{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Model    string
			Stream   bool
			Messages []struct{ Role, Content string }
		}
		data, _ := io.ReadAll(req.Body)
		if err := json.Unmarshal(data, &body); err != nil || req.Method != http.MethodPost ||
			req.URL.Path != "/api/chat" || body.Model == "" || body.Stream || len(body.Messages) != 2 {
			t.Errorf("unexpected request %s %s: %s", req.Method, req.URL.Path, data)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		r.mu.Lock()
		n := len(r.prompts)
		r.prompts = append(r.prompts, body.Messages[1].Content)
		r.mu.Unlock()
		if n >= len(recorded) {
			http.Error(w, `{"error":"no recorded response left"}`, http.StatusInternalServerError)
			return
		}
		if recorded[n] == hang {
			<-req.Context().Done()
			return
		}
		time.Sleep(20 * time.Millisecond) // longer than one tick of the Windows clock
		_, _ = io.WriteString(w, recorded[n])
	}))
	t.Cleanup(server.Close)
	transport := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		r.mu.Lock()
		r.dialed = append(r.dialed, addr)
		r.mu.Unlock()
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}
	t.Cleanup(transport.CloseIdleConnections)
	r.url, r.client = server.URL, &http.Client{Transport: transport}
	return r
}

// sent returns the prompts so far; a cancelled request may still be in its handler.
func (r *replay) sent() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.prompts)
}

func (r *replay) connections() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.dialed)
}

// newRepo creates a repository with main.go ("broken"), go.mod and a file in a subdirectory.
func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "main.go"), "broken")
	writeFile(t, filepath.Join(dir, "go.mod"), "module example")
	writeFile(t, filepath.Join(dir, "pkg", "a.txt"), "a")
	return dir
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// hashes returns the SHA-256 of every file below dir.
func hashes(t *testing.T, dir string) map[string][32]byte {
	t.Helper()
	found := map[string][32]byte{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		found[path] = sha256.Sum256(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// mainIsFixed is a check that passes when main.go contains exactly "fixed".
func mainIsFixed(_ context.Context, dir string) (string, int, error) {
	data, err := os.ReadFile(filepath.Join(dir, "main.go"))
	if err != nil {
		return "", 0, err
	}
	if string(data) == "fixed" {
		return "ok", 0, nil
	}
	return fmt.Sprintf("main.go is %q", data), 1, nil
}

func (r *replay) config() golocalfixloop.Config {
	return golocalfixloop.Config{
		EditablePaths: []string{"main.go"},
		Apply:         true,
		OllamaURL:     r.url,
		HTTPClient:    r.client,
		CheckFunc:     mainIsFixed,
	}
}

func mustRun(t *testing.T, cfg golocalfixloop.Config, dir string) *golocalfixloop.Report {
	t.Helper()
	report, err := golocalfixloop.Run(context.Background(), cfg, dir)
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	return report
}

type scenario struct {
	name        string
	recorded    []string
	timeout     time.Duration // 0 means the default, 300 s
	wantOutcome string
	wantError   string
	wantRounds  int
	wantMain    string
}

// recordedScenarios are the six situations the loop has to handle.
func recordedScenarios() []scenario {
	return []scenario{
		{
			name:        "fixes at the first attempt",
			recorded:    []string{chat(edits("main.go", "fixed"))},
			wantOutcome: "success", wantRounds: 1, wantMain: "fixed",
		},
		{
			name:        "fixes in 3 rounds",
			recorded:    []string{chat(edits("main.go", "bad1")), chat(edits("main.go", "bad2")), chat(edits("main.go", "fixed"))},
			wantOutcome: "success", wantRounds: 3, wantMain: "fixed",
		},
		{
			name: "exhausts 5 rounds",
			recorded: []string{
				chat(edits("main.go", "bad1")), chat(edits("main.go", "bad2")), chat(edits("main.go", "bad3")),
				chat(edits("main.go", "bad4")), chat(edits("main.go", "bad5")), chat(edits("main.go", "fixed")),
			},
			wantOutcome: "max_rounds", wantError: "maximum rounds reached", wantRounds: 5, wantMain: "bad5",
		},
		{
			// The limit is 300 seconds by default (TestDefaultLimits); here it is shortened.
			name:        "exhausts the time limit",
			recorded:    []string{hang},
			timeout:     200 * time.Millisecond,
			wantOutcome: "timeout", wantError: "time limit exceeded", wantRounds: 1, wantMain: "broken",
		},
		{
			name:        "malformed answer",
			recorded:    []string{chat("Sure! Change main.go."), chat(edits("main.go", "fixed"))},
			wantOutcome: "success", wantRounds: 2, wantMain: "fixed",
		},
		{
			name:        "tries to edit a protected file",
			recorded:    []string{chat(edits("go.mod", "module changed", "main.go", "fixed"))},
			wantOutcome: "success", wantRounds: 1, wantMain: "fixed",
		},
	}
}

func (s scenario) run(t *testing.T) (*replay, *golocalfixloop.Report, string) {
	t.Helper()
	r, dir := newReplay(t, s.recorded...), newRepo(t)
	cfg := r.config()
	cfg.Timeout = s.timeout
	return r, mustRun(t, cfg, dir), dir
}

func TestRecordedScenarios(t *testing.T) {
	for _, s := range recordedScenarios() {
		t.Run(s.name, func(t *testing.T) {
			r, report, dir := s.run(t)
			if report.Outcome != s.wantOutcome || report.Error != s.wantError {
				t.Errorf("outcome = %q, error = %q, want %q, %q", report.Outcome, report.Error, s.wantOutcome, s.wantError)
			}
			if len(report.Rounds) != s.wantRounds || len(r.sent()) != s.wantRounds {
				t.Errorf("rounds = %d, model calls = %d, want %d", len(report.Rounds), len(r.sent()), s.wantRounds)
			}
			if got := readFile(t, filepath.Join(dir, "main.go")); got != s.wantMain {
				t.Errorf("main.go = %q, want %q", got, s.wantMain)
			}
			if got := readFile(t, filepath.Join(dir, "go.mod")); got != "module example" {
				t.Errorf("go.mod = %q, want it unchanged", got)
			}
		})
	}
}

func TestMakesNoConnectionToOllama(t *testing.T) {
	for _, s := range recordedScenarios() {
		t.Run(s.name, func(t *testing.T) {
			r, _, _ := s.run(t)
			if len(r.connections()) == 0 {
				t.Fatal("no connection recorded, want the ones to the replay server")
			}
			for _, addr := range r.connections() {
				if "http://"+addr != r.url || strings.HasSuffix(addr, ":11434") {
					t.Errorf("connection to %s, want only the replay server %s", addr, r.url)
				}
			}
		})
	}
	t.Run("passing checks need no model", func(t *testing.T) {
		r, dir := newReplay(t), newRepo(t)
		writeFile(t, filepath.Join(dir, "main.go"), "fixed")
		report := mustRun(t, r.config(), dir)
		if report.Outcome != "success" || len(report.Rounds) != 0 || len(r.connections()) != 0 {
			t.Errorf("outcome = %q, rounds = %d, connections = %v, want success, 0, none",
				report.Outcome, len(report.Rounds), r.connections())
		}
	})
}

func TestProtectedFileIsRejectedAndLogged(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside.txt")
	for _, path := range []string{"go.mod", "../outside.txt", outside, "pkg/a.txt", ""} {
		t.Run(path, func(t *testing.T) {
			r, dir := newReplay(t, chat(edits(path, "changed")), chat(edits("main.go", "fixed"))), newRepo(t)
			before := hashes(t, dir)
			var logged bytes.Buffer
			cfg := r.config()
			cfg.MaxRounds = 1
			cfg.Logger = log.New(&logged, "", 0)
			report := mustRun(t, cfg, dir)

			got := report.Rounds[0].Edits
			if len(got) != 1 || got[0].Path != path || got[0].Error != "file not editable" || got[0].Applied {
				t.Errorf("edits = %+v, want one rejected with %q", got, "file not editable")
			}
			want := fmt.Sprintf("round 1: edit of %q rejected: file not editable\n", path)
			if logged.String() != want {
				t.Errorf("log = %q, want %q", logged.String(), want)
			}
			if !maps.Equal(before, hashes(t, dir)) {
				t.Error("a file changed")
			}
		})
	}
	if _, err := os.Stat(outside); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("file outside the repository: %v, want it not to exist", err)
	}
}

func TestWithoutApplyRepoIsUnchanged(t *testing.T) {
	r, dir := newReplay(t, chat(edits("main.go", "bad", "new/file.txt", "n")), chat(edits("main.go", "fixed"))), newRepo(t)
	before := hashes(t, dir)
	cfg := r.config()
	cfg.EditablePaths = []string{"main.go", "new/file.txt"}
	cfg.Apply = false
	var workDir string
	cfg.CheckFunc = func(ctx context.Context, checked string) (string, int, error) {
		workDir = checked
		if got := readFile(t, filepath.Join(checked, "pkg", "a.txt")); got != "a" {
			t.Errorf("copied pkg/a.txt = %q, want %q", got, "a")
		}
		writeFile(t, filepath.Join(checked, "build.log"), "left by the checks")
		return mainIsFixed(ctx, checked)
	}
	report := mustRun(t, cfg, dir)

	if !maps.Equal(before, hashes(t, dir)) {
		t.Error("the repository changed without Apply")
	}
	if report.Outcome != "success" || len(report.Rounds) != 2 {
		t.Fatalf("outcome = %q, rounds = %d, want success, 2: the copy must keep the edits", report.Outcome, len(report.Rounds))
	}
	for _, round := range report.Rounds {
		for _, e := range round.Edits {
			if e.Applied || e.Error != "" {
				t.Errorf("edit = %+v, want not applied and no error", e)
			}
		}
	}
	if _, err := os.Stat(workDir); workDir == dir || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("work directory %s: %v, want a temporary copy that was removed", workDir, err)
	}
}

func TestReportHasTokensPerSecondPerRound(t *testing.T) {
	noDuration := strings.Replace(chat(edits("main.go", "fixed")), `"eval_duration":500000000`, `"eval_duration":0`, 1)
	r := newReplay(t, chat(edits("main.go", "bad")), noDuration)
	data, err := json.Marshal(mustRun(t, r.config(), newRepo(t)))
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		TotalSeconds float64 `json:"total_seconds"`
		Rounds       []struct {
			Round           int     `json:"round"`
			TotalSeconds    float64 `json:"total_seconds"`
			TokensPerSecond float64 `json:"tokens_per_second"`
			GeneratedTokens int     `json:"generated_tokens"`
		} `json:"rounds"`
	}
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Rounds) != 2 {
		t.Fatalf("rounds = %d, want 2", len(report.Rounds))
	}
	sum := 0.0
	for i, round := range report.Rounds {
		sum += round.TotalSeconds
		if round.Round != i+1 || round.TotalSeconds <= 0 || round.TokensPerSecond <= 0 || round.GeneratedTokens != 10 {
			t.Errorf("round %d = %+v, want its number, times above 0 and 10 tokens", i+1, round)
		}
	}
	if got := report.Rounds[0].TokensPerSecond; got != 20 {
		t.Errorf("tokens per second = %v, want 20 (10 tokens in 0.5 s)", got)
	}
	if report.TotalSeconds < sum {
		t.Errorf("total seconds = %v, want at least the %v of the rounds", report.TotalSeconds, sum)
	}
}

func TestDefaultLimits(t *testing.T) {
	def := golocalfixloop.DefaultConfig()
	if def.MaxRounds != 5 || def.Timeout != 300*time.Second {
		t.Errorf("limits = %d rounds, %v, want 5 rounds, 300 s", def.MaxRounds, def.Timeout)
	}
	// Run uses the same limits when the configuration sets none.
	r := newReplay(t, chat(edits()), chat(edits()), chat(edits()), chat(edits()), chat(edits()), chat(edits()))
	cfg := r.config()
	cfg.CheckFunc = func(ctx context.Context, _ string) (string, int, error) {
		deadline, ok := ctx.Deadline()
		if left := time.Until(deadline); !ok || left > 300*time.Second || left < 290*time.Second {
			t.Errorf("time left = %v, want about 300 s", left)
		}
		return "failed", 1, nil
	}
	if report := mustRun(t, cfg, newRepo(t)); len(report.Rounds) != 5 {
		t.Errorf("rounds = %d, want 5", len(report.Rounds))
	}
}

func TestPromptFeedsFailuresBack(t *testing.T) {
	r := newReplay(t, chat("no JSON"), chat(edits("go.mod", "x")), chat("```json\n"+edits("main.go", "bad")+"\n```"), chat(edits("main.go", "fixed")))
	cfg := r.config()
	cfg.EditablePaths = []string{"main.go", "missing.go", "pkg"}
	report := mustRun(t, cfg, newRepo(t))
	if report.Outcome != "success" || len(r.sent()) != 4 {
		t.Fatalf("outcome = %q, model calls = %d, want success, 4", report.Outcome, len(r.sent()))
	}
	for i, wanted := range [][]string{
		{`main.go is "broken"`, "\nmain.go\n<<<\nbroken\n>>>\n", "missing.go (does not exist yet)", "pkg (cannot be edited: not a regular file"},
		{"malformed model answer"},
		{`edit of "go.mod" rejected: file not editable`, "the answer changed no file"},
		{`main.go is "bad"`, "\nmain.go\n<<<\nbad\n>>>\n"},
	} {
		for _, want := range wanted {
			if !strings.Contains(r.sent()[i], want) {
				t.Errorf("prompt %d does not contain %q:\n%s", i+1, want, r.sent()[i])
			}
		}
	}
	if strings.Contains(r.sent()[3], "Problems with your previous answer") {
		t.Error("prompt 4 repeats problems that no longer apply")
	}
}

func TestLongCheckOutputKeepsTheEnd(t *testing.T) {
	r := newReplay(t, chat(edits()))
	cfg := r.config()
	cfg.MaxRounds = 1
	cfg.CheckFunc = func(context.Context, string) (string, int, error) {
		return "FIRST" + strings.Repeat("x", 64<<10) + "LAST", 1, nil
	}
	mustRun(t, cfg, newRepo(t))
	if p := r.sent()[0]; strings.Contains(p, "FIRST") || !strings.Contains(p, "[start cut]") || !strings.Contains(p, "LAST\n") {
		t.Errorf("prompt has %d bytes, want the end of the output and a note", len(p))
	}
}

func TestMalformedAnswers(t *testing.T) {
	tests := map[string]string{
		"body is not JSON": "<html>",
		"no edits array":   chat(`{"files":[]}`),
		"open fence":       chat("```json\n{"),
		"too large":        strings.Repeat(" ", 10<<20+1),
	}
	for name, recorded := range tests {
		t.Run(name, func(t *testing.T) {
			cfg := newReplay(t, recorded).config()
			cfg.MaxRounds = 1
			report := mustRun(t, cfg, newRepo(t))
			if report.Outcome != "max_rounds" || !strings.HasPrefix(report.Rounds[0].Error, "malformed model answer: ") {
				t.Errorf("outcome = %q, round error = %q, want max_rounds and a malformed answer", report.Outcome, report.Rounds[0].Error)
			}
		})
	}
}

func TestRefusedFiles(t *testing.T) {
	big := strings.Repeat("x", 1<<20+1)
	tests := map[string]struct{ path, content, want string }{
		"directory":        {"pkg", "x", "not a regular file inside the repository"},
		"below a file":     {"go.mod/x", "x", "not a regular file inside the repository"},
		"large file":       {"big.txt", "x", "file is larger than 1048576 bytes"},
		"large content":    {"main.go", big, "new content is larger than 1048576 bytes"},
		"unchanged":        {"main.go", "broken", ""},
		"dots in the name": {"..notes", "x", ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			cfg := newReplay(t, chat(edits(tt.path, tt.content))).config()
			cfg.EditablePaths = []string{tt.path}
			cfg.MaxRounds = 1
			dir := newRepo(t)
			writeFile(t, filepath.Join(dir, "big.txt"), big)
			edit := mustRun(t, cfg, dir).Rounds[0].Edits[0]
			if edit.Error != tt.want || edit.Applied != (name == "dots in the name") {
				t.Errorf("applied = %v, error = %q, want error %q", edit.Applied, edit.Error, tt.want)
			}
		})
	}
}

func TestLinksAreNotFollowed(t *testing.T) {
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "secret.txt"), "secret")
	dir := newRepo(t)
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(dir, "file")); err != nil {
		t.Skipf("symbolic links are not available: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "folder")); err != nil {
		t.Fatal(err)
	}
	for _, apply := range []bool{true, false} {
		r := newReplay(t, chat(edits("file", "changed", "folder/secret.txt", "changed")))
		cfg := r.config()
		cfg.Apply = apply
		cfg.MaxRounds = 1
		cfg.EditablePaths = []string{"file", "folder/secret.txt"}
		for _, e := range mustRun(t, cfg, dir).Rounds[0].Edits {
			if e.Error != "not a regular file inside the repository" {
				t.Errorf("apply %v: edit of %s: error = %q, want it refused", apply, e.Path, e.Error)
			}
		}
		if strings.Contains(r.sent()[0], "<<<\nsecret") {
			t.Errorf("apply %v: the prompt has the content of a file outside the repository", apply)
		}
	}
	if got := readFile(t, filepath.Join(outside, "secret.txt")); got != "secret" {
		t.Errorf("file outside the repository = %q, want it unchanged", got)
	}
}

func TestErrorsEndTheRun(t *testing.T) {
	t.Run("Ollama answers with an error status", func(t *testing.T) {
		report := mustRun(t, newReplay(t).config(), newRepo(t))
		want := `ollama: status 500: {"error":"no recorded response left"}`
		if report.Outcome != "error" || report.Error != want || len(report.Rounds) != 1 {
			t.Errorf("report = %+v, want one round and error %q", report, want)
		}
	})
	t.Run("the checks cannot run", func(t *testing.T) {
		cfg := newReplay(t).config()
		cfg.CheckFunc = func(context.Context, string) (string, int, error) { return "", 0, errors.New("no shell") }
		report := mustRun(t, cfg, newRepo(t))
		if report.Outcome != "error" || report.Error != "no shell" || len(report.Rounds) != 0 {
			t.Errorf("report = %+v, want no rounds and error %q", report, "no shell")
		}
	})
	t.Run("the caller cancels", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		cfg := newReplay(t).config()
		cfg.Apply = false
		report, err := golocalfixloop.Run(ctx, cfg, newRepo(t))
		if err != nil || report.Outcome != "error" || !strings.Contains(report.Error, "canceled") {
			t.Errorf("report = %+v, error = %v, want a canceled run", report, err)
		}
	})
}

func TestInvalidConfig(t *testing.T) {
	tests := map[string]func(*golocalfixloop.Config){
		"no editable files": func(c *golocalfixloop.Config) { c.EditablePaths = nil },
		"empty path":        func(c *golocalfixloop.Config) { c.EditablePaths = []string{""} },
		"repository itself": func(c *golocalfixloop.Config) { c.EditablePaths = []string{"."} },
		"parent directory":  func(c *golocalfixloop.Config) { c.EditablePaths = []string{"a/../../b"} },
		"negative rounds":   func(c *golocalfixloop.Config) { c.MaxRounds = -1 },
		"negative timeout":  func(c *golocalfixloop.Config) { c.Timeout = -time.Second },
		"URL scheme":        func(c *golocalfixloop.Config) { c.OllamaURL = "localhost:11434" },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			cfg := newReplay(t).config()
			change(&cfg)
			report, err := golocalfixloop.Run(context.Background(), cfg, newRepo(t))
			var typed *golocalfixloop.Error
			if report != nil || !errors.Is(err, golocalfixloop.ErrInvalidConfig) || !errors.As(err, &typed) || typed.Code != "invalid_config" {
				t.Errorf("report = %v, error = %v, want ErrInvalidConfig", report, err)
			}
		})
	}
	_, err := golocalfixloop.Run(context.Background(), newReplay(t).config(), filepath.Join(t.TempDir(), "missing"))
	if !errors.Is(err, golocalfixloop.ErrInvalidConfig) {
		t.Errorf("missing repository: error = %v, want ErrInvalidConfig", err)
	}
}
