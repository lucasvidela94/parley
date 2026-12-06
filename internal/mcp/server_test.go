package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lucasvidela94/parley/internal/config"
	"github.com/lucasvidela94/parley/internal/core"
	"github.com/lucasvidela94/parley/internal/harness"
	"github.com/lucasvidela94/parley/internal/store"
)

type fakeH struct {
	answer    string
	lastModel string // the model of the last call, to see what reached the harness
}

func (f *fakeH) Name() string       { return "fake" }
func (f *fakeH) Spec() harness.Spec { return harness.Spec{Bin: "fake"} }
func (f *fakeH) Start(ctx context.Context, p string, o harness.Options) (harness.Reply, error) {
	f.lastModel = o.Model
	return harness.Reply{Text: f.answer}, nil
}
func (f *fakeH) Continue(ctx context.Context, p string, o harness.Options) (harness.Reply, error) {
	f.lastModel = o.Model
	return harness.Reply{Text: f.answer}, nil
}

func newEngine(t *testing.T) *core.Engine {
	t.Helper()
	return newEngineWith(t, &fakeH{answer: "answer"})
}

func newEngineWith(t *testing.T, h harness.Harness) *core.Engine {
	t.Helper()
	t.Chdir(t.TempDir())
	cfg := config.Default()
	cfg.Participants = map[string]config.Participant{"claude": {Harness: "claude"}, "opencode": {Harness: "opencode"}}
	cfg.Store = filepath.Join(t.TempDir(), "p.db")
	st, err := store.Open(cfg.Store)
	if err != nil {
		t.Fatal(err)
	}
	e := core.NewWith(cfg, st, func(config.Participant) harness.Harness { return h })
	t.Cleanup(func() { e.Shutdown() })
	return e
}

func TestLiveTools(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "parley-live")
	script := `#!/bin/sh
case "$1" in
list)
  printf '[{"environment":"hc","address":"t1","agent":"opencode","status":"idle"}]\n' ;;
ask)
  answer=""; prev=""
  for a in "$@"; do
    [ "$prev" = "--answer" ] && answer="$a"
    prev="$a"
  done
  [ -n "$answer" ] && printf 'OK\n' > "$answer"
  printf '{"target":"t1","environment":"hc","delivered":"yes","decision":"eligible","reply":true,"body":"OK","elapsed_ms":42}\n' ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PARLEY_LIVE_BIN", bin)
	s := New(newEngine(t), "test")
	out, err := s.dispatch(context.Background(), "live_list", map[string]any{"env": "hc"})
	if err != nil || !strings.Contains(out, "t1") {
		t.Fatalf("%q %v", out, err)
	}
	out, err = s.dispatch(context.Background(), "live_ask", map[string]any{"target": "t1", "question": "q"})
	if err != nil || !strings.Contains(out, "OK") || !strings.Contains(out, "delivered yes") {
		t.Fatalf("%q %v", out, err)
	}
}

func TestServe(t *testing.T) {
	e := newEngine(t)
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"send_message","arguments":{"to":"claude","message":"hi"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"participants","arguments":{}}}`,
	}, "\n") + "\n"

	var out, logs bytes.Buffer
	if err := New(e, "test").Serve(context.Background(), strings.NewReader(in), &out, &logs); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 responses (notifications get no reply): %d\n%s", len(lines), out.String())
	}

	var init struct {
		Result struct {
			ProtocolVersion string                `json:"protocolVersion"`
			ServerInfo      struct{ Name string } `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &init); err != nil {
		t.Fatal(err)
	}
	if init.Result.ProtocolVersion != "2025-06-18" || init.Result.ServerInfo.Name != "parley" {
		t.Fatalf("%+v", init.Result)
	}

	var list struct {
		Result struct {
			Tools []struct{ Name string } `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &list); err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range list.Result.Tools {
		names[tool.Name] = true
	}
	for _, want := range []string{"participants", "open_conversation", "send_message", "read_conversation", "close_conversation", "usage", "live_list", "live_ask"} {
		if !names[want] {
			t.Fatalf("missing tool %q in %v", want, names)
		}
	}

	var call struct {
		Result struct {
			Content []struct{ Text string } `json:"content"`
			IsError bool                    `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &call); err != nil {
		t.Fatal(err)
	}
	if call.Result.IsError || !strings.HasPrefix(call.Result.Content[0].Text, "answer") {
		t.Fatalf("%+v", call.Result)
	}

	var parts struct {
		Result struct {
			Content []struct{ Text string } `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[3]), &parts); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(parts.Result.Content[0].Text, "(claude,") {
		t.Fatalf("participants does not show the harness: %s", parts.Result.Content[0].Text)
	}
}

func TestSendMessageModelReachesTheHarness(t *testing.T) {
	h := &fakeH{answer: "answer"}
	e := newEngineWith(t, h)
	s := New(e, "test")
	ctx := context.Background()
	if _, err := s.dispatch(ctx, "send_message", map[string]any{"to": "claude", "message": "hi", "model": "opus"}); err != nil {
		t.Fatal(err)
	}
	if h.lastModel != "opus" {
		t.Fatalf("the model argument never reached the harness: %q", h.lastModel)
	}
	if _, err := s.dispatch(ctx, "send_message", map[string]any{"to": "claude", "message": "again"}); err != nil {
		t.Fatal(err)
	}
	if h.lastModel != "" {
		t.Fatalf("a call without model must not inherit the previous override: %q", h.lastModel)
	}
}

func TestServerPicksUpAnEditedConfigBetweenCalls(t *testing.T) {
	t.Chdir(t.TempDir())
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("PARLEY_CONFIG", path)
	write := func(participants string, at time.Time) {
		t.Helper()
		body := `{"store":"` + filepath.Join(filepath.Dir(path), "p.db") + `","participants":` + participants + `}`
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	write(`{"claude":{"harness":"claude"}}`, now)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(cfg.StorePath())
	if err != nil {
		t.Fatal(err)
	}
	e := core.NewWith(cfg, st, func(config.Participant) harness.Harness { return &fakeH{answer: "answer"} })
	t.Cleanup(func() { e.Shutdown() })
	s := New(e, "test")

	listed := func() string {
		t.Helper()
		resp := s.call(context.Background(), json.RawMessage(`{"name":"participants","arguments":{}}`))
		raw, _ := json.Marshal(resp.Result)
		return string(raw)
	}
	if got := listed(); strings.Contains(got, "cursor-opus") {
		t.Fatalf("not configured yet: %s", got)
	}
	write(`{"claude":{"harness":"claude"},"cursor-opus":{"harness":"cursor","model":"claude-opus-5-5-high"}}`, now.Add(time.Hour))
	if got := listed(); !strings.Contains(got, "cursor-opus") || !strings.Contains(got, "claude-opus-5-5-high") {
		t.Fatalf("the edit must show up on the next call without restarting the server: %s", got)
	}

	write(`{ broken`, now.Add(2*time.Hour))
	resp := s.call(context.Background(), json.RawMessage(`{"name":"participants","arguments":{}}`))
	raw, _ := json.Marshal(resp.Result)
	if !strings.Contains(string(raw), `"isError":true`) || !strings.Contains(string(raw), "keeping the previous one") {
		t.Fatalf("a broken edit must be an error that says what happened: %s", raw)
	}
}

func TestUsageToolAnswersAndRejectsABadWindow(t *testing.T) {
	s := New(newEngine(t), "test")
	if _, err := s.dispatch(context.Background(), "usage", map[string]any{"since": "yesterday"}); err == nil {
		t.Fatal("an invalid window must be reported")
	}
	out, err := s.dispatch(context.Background(), "usage", map[string]any{"since": "7d"})
	if err != nil || !strings.Contains(out, "usage since") {
		t.Fatalf("valid window: %q %v", out, err)
	}
}

func TestModelsToolReportsTheHarnessListing(t *testing.T) {
	s := New(newEngine(t), "test")
	if _, err := s.dispatch(context.Background(), "models", map[string]any{"participant": "ghost"}); err == nil || !strings.Contains(err.Error(), "unknown participant") {
		t.Fatalf("an unknown participant must be reported: %v", err)
	}
	// claude's spec has no models_args: the answer must still say how to pick one.
	out, err := s.dispatch(context.Background(), "models", map[string]any{"participant": "claude"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"configured model: none", "harness default", "no listing"} {
		if !strings.Contains(out, want) {
			t.Fatalf("a harness with no listing must still answer (%q missing):\n%s", want, out)
		}
	}
}

func TestReadPagesAndCloseConfirms(t *testing.T) {
	e := newEngine(t)
	s := New(e, "test")
	ctx := context.Background()
	if _, err := s.dispatch(ctx, "open_conversation", map[string]any{"topic": "t", "max_turns": float64(5)}); err != nil {
		t.Fatal(err)
	}
	list, err := e.List(ctx, "", 1)
	if err != nil || len(list) != 1 {
		t.Fatalf("%+v %v", list, err)
	}
	id := list[0].ID
	for _, q := range []string{"q1", "q2"} {
		if _, err := s.dispatch(ctx, "send_message", map[string]any{"to": "claude", "conversation_id": id, "message": q}); err != nil {
			t.Fatal(err)
		}
	}
	read, err := s.dispatch(ctx, "read_conversation", map[string]any{"id": id, "tail": float64(1)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read, "messages 4–4 of 4") || strings.Contains(read, "q1") || !strings.Contains(read, "turns: 2/5") {
		t.Fatalf("tail read:\n%s", read)
	}
	closed, err := s.dispatch(ctx, "close_conversation", map[string]any{"id": id, "note": "done"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(closed, "closed "+id) || !strings.Contains(closed, "note: done") || strings.Contains(closed, "answer") {
		t.Fatalf("close output: %q", closed)
	}
}

func TestUnknownMethod(t *testing.T) {
	e := newEngine(t)
	var out, logs bytes.Buffer
	in := `{"jsonrpc":"2.0","id":1,"method":"nope"}` + "\n"
	if err := New(e, "test").Serve(context.Background(), strings.NewReader(in), &out, &logs); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "-32601") {
		t.Fatalf("%s", out.String())
	}
}
