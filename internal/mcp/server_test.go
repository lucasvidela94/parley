package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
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

type blockingH struct {
	started   chan struct{}
	cancelled chan struct{}
}

func (b *blockingH) Name() string       { return "fake" }
func (b *blockingH) Spec() harness.Spec { return harness.Spec{Bin: "fake"} }
func (b *blockingH) Start(ctx context.Context, p string, o harness.Options) (harness.Reply, error) {
	close(b.started)
	<-ctx.Done()
	close(b.cancelled)
	return harness.Reply{}, ctx.Err()
}
func (b *blockingH) Continue(ctx context.Context, p string, o harness.Options) (harness.Reply, error) {
	return b.Start(ctx, p, o)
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

func withLiveBin(t *testing.T) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "parley-live")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PARLEY_LIVE_BIN", bin)
}

func serveLines(t *testing.T, s *Server, input string, responses int) []string {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var logs bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- s.Serve(context.Background(), inR, outW, &logs) }()
	go func() {
		_, _ = io.WriteString(inW, input)
	}()
	reader := bufio.NewReader(outR)
	lines := make([]string, 0, responses)
	deadline := time.After(5 * time.Second)
	for len(lines) < responses {
		type result struct {
			line string
			err  error
		}
		ch := make(chan result, 1)
		go func() {
			line, err := reader.ReadString('\n')
			ch <- result{line, err}
		}()
		select {
		case r := <-ch:
			if r.err != nil {
				t.Fatalf("read response: %v\n%s", r.err, logs.String())
			}
			lines = append(lines, strings.TrimSpace(r.line))
		case <-deadline:
			t.Fatalf("timed out after %d/%d responses\n%s", len(lines), responses, logs.String())
		}
	}
	_ = inW.Close()
	_ = outR.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after stdin closed")
	}
	return lines
}

func TestServe(t *testing.T) {
	withLiveBin(t)
	e := newEngine(t)
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"send_message","arguments":{"to":"claude","message":"hi"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"participants","arguments":{}}}`,
	}, "\n") + "\n"
	lines := serveLines(t, New(e, "test"), in, 4)
	byID := map[string]json.RawMessage{}
	for _, line := range lines {
		var env struct {
			ID     json.RawMessage `json:"id"`
			Result json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatal(err)
		}
		byID[string(env.ID)] = env.Result
	}

	var init struct {
		ProtocolVersion string
		ServerInfo      struct{ Name string }
	}
	if err := json.Unmarshal(byID["1"], &init); err != nil {
		t.Fatal(err)
	}
	if init.ProtocolVersion != "2025-06-18" || init.ServerInfo.Name != "parley" {
		t.Fatalf("%+v", init)
	}

	var list struct {
		Tools []struct{ Name string }
	}
	if err := json.Unmarshal(byID["2"], &list); err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range list.Tools {
		names[tool.Name] = true
	}
	for _, want := range []string{"participants", "open_conversation", "send_message", "read_conversation", "close_conversation", "usage", "live_list", "live_ask"} {
		if !names[want] {
			t.Fatalf("missing tool %q in %v", want, names)
		}
	}

	var call struct {
		Content []struct{ Text string }
		IsError bool
	}
	if err := json.Unmarshal(byID["3"], &call); err != nil {
		t.Fatal(err)
	}
	if call.IsError || !strings.HasPrefix(call.Content[0].Text, "answer") {
		t.Fatalf("%+v", call)
	}

	var parts struct {
		Content []struct{ Text string }
	}
	if err := json.Unmarshal(byID["4"], &parts); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(parts.Content[0].Text, "(claude,") {
		t.Fatalf("participants does not show the harness: %s", parts.Content[0].Text)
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

func TestValidateToolArgumentsRejectsWrongTypesAndUnknownKeys(t *testing.T) {
	s := New(newEngine(t), "test")
	for _, raw := range []string{
		`{"name":"open_conversation","arguments":{"topic":"t","max_turns":"6"}}`,
		`{"name":"read_conversation","arguments":{"id":"cnv_x","limit":1.5}}`,
		`{"name":"send_message","arguments":{"to":"claude","message":"hi","bogus":1}}`,
		`{"name":"send_message","arguments":{"message":"hi"}}`,
		`{"name":"send_message","arguments":{"to":null,"message":"hi"}}`,
	} {
		resp := s.call(context.Background(), json.RawMessage(raw))
		rawResp, _ := json.Marshal(resp.Result)
		if !strings.Contains(string(rawResp), `"isError":true`) {
			t.Fatalf("expected a tool error for %s, got %s", raw, rawResp)
		}
	}
	if err := validateToolArgs("send_message", map[string]any{"to": "claude", "message": "hi", "context": nil}); err != nil {
		t.Fatalf("optional null argument must be absent: %v", err)
	}
}

func TestLiveToolsAreHiddenWithoutTheAdapter(t *testing.T) {
	t.Setenv("PARLEY_LIVE_BIN", filepath.Join(t.TempDir(), "missing"))
	list := New(newEngine(t), "test").tools()
	for _, t0 := range list {
		if name, _ := t0.(map[string]any)["name"].(string); strings.HasPrefix(name, "live_") {
			t.Fatalf("live tool %q shown without parley-live", name)
		}
	}
	withLiveBin(t)
	list = New(newEngine(t), "test").tools()
	found := false
	for _, t0 := range list {
		if name, _ := t0.(map[string]any)["name"].(string); name == "live_ask" {
			found = true
		}
	}
	if !found {
		t.Fatal("live_ask hidden even with the adapter available")
	}
}

func TestInitializeFallsBackToASupportedProtocolVersion(t *testing.T) {
	s := New(newEngine(t), "test")
	resp := s.handle(context.Background(), request{Method: "initialize", Params: json.RawMessage(`{"protocolVersion":"1999-01-01"}`)})
	raw, _ := json.Marshal(resp.Result)
	if !strings.Contains(string(raw), `"protocolVersion":"2025-06-18"`) {
		t.Fatalf("%s", raw)
	}
}

func TestPingAnswersMidTurnAndCancelNotificationStopsIt(t *testing.T) {
	h := &blockingH{started: make(chan struct{}), cancelled: make(chan struct{})}
	e := newEngineWith(t, h)
	s := New(e, "test")
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var logs bytes.Buffer
	done := make(chan error, 1)
	go func() {
		err := s.Serve(context.Background(), inR, outW, &logs)
		_ = outW.Close()
		done <- err
	}()
	reader := bufio.NewReader(outR)
	write := func(line string) {
		t.Helper()
		if _, err := io.WriteString(inW, line+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"send_message","arguments":{"to":"claude","message":"hi"}}}`)
	<-h.started
	write(`{"jsonrpc":"2.0","id":8,"method":"ping"}`)
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("ping response: %v\n%s", err, logs.String())
	}
	if !strings.Contains(line, `"id":8`) {
		t.Fatalf("expected the ping response while the turn was blocked, got %s", line)
	}
	write(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7}}`)
	select {
	case <-h.cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("cancel notification did not stop the turn")
	}
	_ = inW.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not finish after client closed stdin")
	}
	rest, _ := io.ReadAll(reader)
	if strings.Contains(string(rest), `"id":7`) {
		t.Fatalf("a cancelled request must not answer: %s", rest)
	}
}

func TestPingBeforeEOFStillAnswers(t *testing.T) {
	s := New(newEngine(t), "test")
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var logs bytes.Buffer
	done := make(chan error, 1)
	go func() {
		err := s.Serve(context.Background(), inR, outW, &logs)
		_ = outW.Close()
		done <- err
	}()
	if _, err := io.WriteString(inW, `{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	_ = inW.Close()
	lineCh := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(outR).ReadString('\n')
		lineCh <- line
	}()
	select {
	case line := <-lineCh:
		if !strings.Contains(line, `"id":1`) {
			t.Fatalf("unexpected ping reply: %q", line)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ping reply was lost after EOF")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not return")
	}
}

func TestEOFClientCancelsRunningTurn(t *testing.T) {
	h := &blockingH{started: make(chan struct{}), cancelled: make(chan struct{})}
	s := New(newEngineWith(t, h), "test")
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var logs bytes.Buffer
	done := make(chan error, 1)
	go func() {
		err := s.Serve(context.Background(), inR, outW, &logs)
		_ = outW.Close()
		done <- err
	}()
	go func() {
		_, _ = io.Copy(io.Discard, outR)
	}()
	if _, err := io.WriteString(inW, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"send_message","arguments":{"to":"claude","message":"hi"}}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.started:
	case <-time.After(2 * time.Second):
		t.Fatal("turn never started")
	}
	_ = inW.Close()
	select {
	case <-h.cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("closing stdin did not cancel the turn")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not return after stdin closed")
	}
}

func TestUnknownMethod(t *testing.T) {
	e := newEngine(t)
	in := `{"jsonrpc":"2.0","id":1,"method":"nope"}` + "\n"
	out := serveLines(t, New(e, "test"), in, 1)
	if !strings.Contains(out[0], "-32601") {
		t.Fatalf("%s", out[0])
	}
}
