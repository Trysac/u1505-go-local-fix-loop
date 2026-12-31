package golocalfixloop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	maxAnswerBytes = 10 << 20 // response body of Ollama
	maxOutputBytes = 32 << 10 // check output sent to the model; the end is kept
	maxErrorBytes  = 300      // error body quoted in the report
)

const systemPrompt = `You fix the files of a repository so that its checks pass. ` +
	`Answer only with a JSON object: {"edits":[{"path":"...","content":"..."}]}. ` +
	`"content" is the complete new content of the file. Change only the files listed as editable.`

var errMalformedAnswer = errors.New("malformed model answer")

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
	Format   string        `json:"format"`
	Stream   bool          `json:"stream"`
}

type chatResponse struct {
	Message      chatMessage `json:"message"`
	EvalCount    int         `json:"eval_count"`
	EvalDuration int64       `json:"eval_duration"` // nanoseconds
}

type answer struct {
	content         string
	tokens          int
	tokensPerSecond float64
}

type editRequest struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// prompt builds the user message: check output, current editable files and earlier problems.
func (l *loop) prompt(output string, problems []string) string {
	var b strings.Builder
	if len(output) > maxOutputBytes {
		output = "[start cut]\n" + strings.ToValidUTF8(output[len(output)-maxOutputBytes:], "")
	}
	fmt.Fprintf(&b, "The checks failed with this output:\n%s\n", output)
	if len(problems) > 0 {
		fmt.Fprintf(&b, "\nProblems with your previous answer:\n- %s\n", strings.Join(problems, "\n- "))
	}
	b.WriteString("\nEditable files:\n")
	for _, path := range l.editable {
		content, exists, err := l.read(path)
		switch {
		case err != nil:
			fmt.Fprintf(&b, "\n%s (cannot be edited: %v)\n", path, err)
		case !exists:
			fmt.Fprintf(&b, "\n%s (does not exist yet)\n", path)
		default:
			fmt.Fprintf(&b, "\n%s\n<<<\n%s\n>>>\n", path, content)
		}
	}
	return b.String()
}

// ask sends one chat request to Ollama. An answer that cannot be read matches errMalformedAnswer.
func (l *loop) ask(ctx context.Context, prompt string) (*answer, error) {
	body, err := json.Marshal(chatRequest{
		Model:    l.cfg.Model,
		Messages: []chatMessage{{Role: "system", Content: systemPrompt}, {Role: "user", Content: prompt}},
		Format:   "json",
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.cfg.OllamaURL+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	start := time.Now()
	resp, err := l.cfg.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ollama: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswerBytes+1))
	if err != nil {
		return nil, fmt.Errorf("ollama: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		detail := strings.TrimSpace(string(data[:min(len(data), maxErrorBytes)]))
		return nil, fmt.Errorf("ollama: status %d: %s", resp.StatusCode, detail)
	}
	if len(data) > maxAnswerBytes {
		return nil, fmt.Errorf("%w: larger than %d bytes", errMalformedAnswer, maxAnswerBytes)
	}
	var chat chatResponse
	if err := json.Unmarshal(data, &chat); err != nil {
		return nil, fmt.Errorf("%w: %v", errMalformedAnswer, err)
	}

	seconds := time.Duration(chat.EvalDuration).Seconds()
	if seconds <= 0 { // not reported: use the time of the whole request
		seconds = time.Since(start).Seconds()
	}
	a := &answer{content: chat.Message.Content, tokens: chat.EvalCount}
	if chat.EvalCount > 0 && seconds > 0 {
		a.tokensPerSecond = float64(chat.EvalCount) / seconds
	}
	return a, nil
}

// parseEdits reads the edits from the answer: a JSON object, bare or inside a Markdown fence.
func parseEdits(content string) ([]editRequest, error) {
	text := strings.TrimSpace(content)
	if _, fenced, ok := strings.Cut(text, "```json"); ok {
		if end := strings.LastIndex(fenced, "```"); end >= 0 && !strings.HasPrefix(text, "{") {
			text = fenced[:end]
		}
	}
	var parsed struct {
		Edits []editRequest `json:"edits"`
	}
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		return nil, fmt.Errorf("%w: %v", errMalformedAnswer, err)
	}
	if parsed.Edits == nil {
		return nil, fmt.Errorf(`%w: no "edits" array`, errMalformedAnswer)
	}
	return parsed.Edits, nil
}
