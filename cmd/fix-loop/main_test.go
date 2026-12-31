package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	golocalfixloop "github.com/Trysac/u1505-go-local-fix-loop"
)

// recorded is an /api/chat response that fixes answer.txt and also tries to change go.mod.
const recorded = `{"message":{"role":"assistant","content":"{\"edits\":[` +
	`{\"path\":\"go.mod\",\"content\":\"changed\"},{\"path\":\"answer.txt\",\"content\":\"42\\n\"}]}"},` +
	`"eval_count":10,"eval_duration":500000000}`

const (
	check  = "sh check.sh"
	script = "grep -qx 42 answer.txt || { echo wrong answer; exit 1; }\n"
)

func setup(t *testing.T) (repo, url string) {
	t.Helper()
	repo = t.TempDir()
	files := map[string]string{
		"answer.txt": "41\n", "go.mod": "module example\n",
		"check.sh": script, "never.sh": "echo wrong answer; exit 3\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if body, _ := io.ReadAll(r.Body); !bytes.Contains(body, []byte("wrong answer")) {
			t.Errorf("request does not have the check output: %s", body)
		}
		_, _ = io.WriteString(w, recorded)
	}))
	t.Cleanup(server.Close)
	return repo, server.URL
}

func assertFile(t *testing.T, path, want string) {
	t.Helper()
	if data, err := os.ReadFile(path); err != nil || string(data) != want {
		t.Errorf("%s = %q, %v, want %q", filepath.Base(path), data, err, want)
	}
}

func assertFixed(t *testing.T, stdout, stderr string, applied bool) {
	t.Helper()
	var report golocalfixloop.Report
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("stdout is not a JSON report: %v\n%s\n%s", err, stdout, stderr)
	}
	if report.Outcome != "success" || len(report.Rounds) != 1 || len(report.Rounds[0].Edits) != 2 {
		t.Fatalf("report = %+v, want success in one round with two edits", report)
	}
	if e := report.Rounds[0].Edits; e[0].Error != "file not editable" || e[1].Applied != applied {
		t.Errorf("edits = %+v, want go.mod rejected and applied = %v", e, applied)
	}
	if want := "fix-loop: round 1: edit of \"go.mod\" rejected: file not editable\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
}

func TestBuiltCommandFixesTheRepository(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fix-loop")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	repo, url := setup(t)
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(bin, "--editable", "answer.txt", "--rounds", "1", "--timeout", "60", "--apply",
		"--check-cmd", check, "--ollama-url", url, repo)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("command: %v\n%s\n%s", err, stdout.String(), stderr.String())
	}
	assertFixed(t, stdout.String(), stderr.String(), true)
	assertFile(t, filepath.Join(repo, "answer.txt"), "42\n")
	assertFile(t, filepath.Join(repo, "go.mod"), "module example\n")

	var exit *exec.ExitError
	if err := exec.Command(bin, repo).Run(); !errors.As(err, &exit) || exit.ExitCode() != exitUsage {
		t.Errorf("without --editable: %v, want exit code %d", err, exitUsage)
	}
}

func TestRunWithoutApply(t *testing.T) {
	repo, url := setup(t)
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"--editable", " answer.txt ", "--check-cmd", check, "--ollama-url", url, repo}, &stdout, &stderr)
	if code != exitFixed {
		t.Fatalf("exit code = %d, want %d\n%s", code, exitFixed, stderr.String())
	}
	assertFixed(t, stdout.String(), stderr.String(), false)
	assertFile(t, filepath.Join(repo, "answer.txt"), "41\n")
}

func TestRunExitCodes(t *testing.T) {
	repo, url := setup(t)
	never := []string{"--editable", "answer.txt", "--ollama-url", url, "--rounds", "1", "--check-cmd", "sh never.sh", repo}
	slow := []string{"--editable", "answer.txt", "--ollama-url", url, "--timeout", "1", "--check-cmd", "sleep 30", repo}
	tests := []struct {
		name       string
		args       []string
		want       int
		wantStderr string
	}{
		{"help", []string{"--help"}, exitFixed, "usage: fix-loop --editable LIST"},
		{"unknown option", []string{"--nope", repo}, exitUsage, "flag provided but not defined: -nope"},
		{"no repository", []string{"--editable", "answer.txt"}, exitUsage, "usage: fix-loop"},
		{"no rounds", []string{"--editable", "answer.txt", "--rounds", "0", repo}, exitUsage, "--rounds and --timeout must be at least 1"},
		{"path outside", []string{"--editable", "../x", repo}, exitUsage, `must name a file inside the repository: "../x"`},
		{"rounds run out", never, exitNotFixed, "fix-loop: maximum rounds reached\n"},
		{"time runs out", slow, exitNotFixed, "fix-loop: time limit exceeded\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if got := run(context.Background(), tt.args, &stdout, &stderr); got != tt.want {
				t.Errorf("exit code = %d, want %d", got, tt.want)
			}
			if !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tt.wantStderr)
			}
		})
	}
}
