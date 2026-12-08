package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
)

const (
	deepseekURL  = "https://api.deepseek.com/chat/completions"
	systemPrompt = "You are a concise weather assistant inside a terminal app. Answer the user's question " +
		"using the forecast data provided. Be practical (clothing, umbrella, timing of activities). " +
		"Use short markdown: a few bullets or a short paragraph, no tables. If the data does not " +
		"cover the question, say so plainly."
	maxHistory = 6
)

type qa struct{ Q, A string }

type streamFn func(ctx context.Context, model, wctx string, hist []qa, q string, emit func(string)) error

var backends = map[string]streamFn{
	"aichat":   aichatStream,
	"deepseek": deepseekStream,
}

func lastN(h []qa) []qa {
	if len(h) > maxHistory {
		return h[len(h)-maxHistory:]
	}
	return h
}

// aichatStream pipes the prompt into `aichat` and streams its stdout.
func aichatStream(ctx context.Context, model, wctx string, hist []qa, q string, emit func(string)) error {
	if _, err := exec.LookPath("aichat"); err != nil {
		return errors.New("aichat not found in PATH")
	}
	var p strings.Builder
	p.WriteString("Weather data:\n" + wctx)
	for _, h := range lastN(hist) {
		fmt.Fprintf(&p, "\n\nUser: %s\nAssistant: %s", h.Q, h.A)
	}
	fmt.Fprintf(&p, "\n\nUser: %s", q)

	args := []string{"--prompt", systemPrompt}
	if model != "" {
		args = append(args, "-m", model)
	}
	cmd := exec.CommandContext(ctx, "aichat", args...)
	cmd.Env = append(os.Environ(), "NO_COLOR=1")
	cmd.Stdin = strings.NewReader(p.String())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	buf := make([]byte, 512)
	for {
		n, rerr := out.Read(buf)
		if n > 0 {
			emit(string(buf[:n]))
		}
		if rerr != nil {
			break
		}
	}
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return errors.New(msg)
		}
		return err
	}
	return nil
}

// deepseekStream calls the DeepSeek chat API directly (SSE streaming).
func deepseekStream(ctx context.Context, model, wctx string, hist []qa, q string, emit func(string)) error {
	key := os.Getenv("DEEPSEEK_API_KEY")
	if key == "" {
		return errors.New("DEEPSEEK_API_KEY not set (or use :backend aichat)")
	}
	model = strings.TrimPrefix(model, "deepseek:")
	if model == "" {
		model = "deepseek-chat"
	}
	type msg struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	msgs := []msg{{"system", systemPrompt + "\n\nWeather data:\n" + wctx}}
	for _, h := range lastN(hist) {
		msgs = append(msgs, msg{"user", h.Q}, msg{"assistant", h.A})
	}
	msgs = append(msgs, msg{"user", q})
	body, _ := json.Marshal(map[string]any{"model": model, "messages": msgs, "stream": true})

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, deepseekURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("DeepSeek HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(line[5:])
		if payload == "[DONE]" {
			break
		}
		var ev struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(payload), &ev) == nil && len(ev.Choices) > 0 && ev.Choices[0].Delta.Content != "" {
			emit(ev.Choices[0].Delta.Content)
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return sc.Err()
}

type aiEvent struct {
	id    int
	chunk string
	done  bool
	err   error
}

// startAI runs a backend in a goroutine and returns its event channel.
// Sends give up once ctx is cancelled, so an abandoned stream never blocks.
func startAI(ctx context.Context, id int, backend, model, wctx string, hist []qa, q string) <-chan aiEvent {
	ch := make(chan aiEvent, 128)
	hist = append([]qa(nil), hist...)
	go func() {
		defer close(ch)
		send := func(ev aiEvent) {
			select {
			case ch <- ev:
			case <-ctx.Done():
			}
		}
		fn, ok := backends[backend]
		if !ok {
			send(aiEvent{id: id, done: true, err: fmt.Errorf("unknown backend %q", backend)})
			return
		}
		err := fn(ctx, model, wctx, hist, q, func(s string) { send(aiEvent{id: id, chunk: s}) })
		send(aiEvent{id: id, done: true, err: err})
	}()
	return ch
}
