package core

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lucasvidela94/parley/internal/config"
	"github.com/lucasvidela94/parley/internal/harness"
	"github.com/lucasvidela94/parley/internal/store"
)

// fake replies from a script. "ERR:<msg>" fails the turn; "BLOCK" signals
// running and waits for the context to end, like a harness mid-turn.
type fake struct {
	name    string
	mu      sync.Mutex
	script  []string
	prompts []string
	opts    []harness.Options
	calls   int
	started int
	cont    int
	running chan struct{}
	reports string // the model the harness says it used, like claude does

	tokensIn, tokensOut   int       // usage the harness reports, 0 = nothing
	cacheRead, cacheWrite int       // cache usage the harness reports, 0 = nothing
	costs                 []float64 // cost the harness reports, per call

	// "GATE" in a script holds the call until gate is closed, and announces it
	// on entered; active/maxActive count harness calls running at once.
	gate      chan struct{}
	gateReply string
	entered   chan struct{}
	active    int
	maxActive int
}

func (f *fake) Name() string       { return f.name }
func (f *fake) Spec() harness.Spec { return harness.Spec{Bin: f.name} }

func (f *fake) reply(ctx context.Context, prompt string, o harness.Options, cont bool) (harness.Reply, error) {
	f.mu.Lock()
	if cont {
		f.cont++
	} else {
		f.started++
	}
	f.prompts = append(f.prompts, prompt)
	f.opts = append(f.opts, o)
	i := f.calls
	f.calls++
	out := "ok"
	if i < len(f.script) {
		out = f.script[i]
	}
	f.active++
	f.maxActive = max(f.maxActive, f.active)
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.active--
		f.mu.Unlock()
	}()
	switch {
	case out == "GATE":
		f.entered <- struct{}{}
		<-f.gate
		out = "gated"
		if f.gateReply != "" {
			out = f.gateReply
		}
	case out == "BLOCK":
		close(f.running)
		<-ctx.Done()
		return harness.Reply{}, context.Cause(ctx)
	case out == "PANIC":
		panic("harness bug") //nolint:forbidigo // the fake stands in for a bug that panics mid-turn
	case strings.HasPrefix(out, "ERR:"):
		return harness.Reply{}, errors.New(strings.TrimPrefix(out, "ERR:"))
	}
	reply := harness.Reply{Text: out, Model: f.reports, InputTokens: f.tokensIn, OutputTokens: f.tokensOut, CacheReadTokens: f.cacheRead, CacheWriteTokens: f.cacheWrite}
	if i < len(f.costs) {
		reply.CostUSD = f.costs[i]
	}
	return reply, nil
}

func (f *fake) Start(ctx context.Context, prompt string, o harness.Options) (harness.Reply, error) {
	return f.reply(ctx, prompt, o, false)
}

func (f *fake) Continue(ctx context.Context, prompt string, o harness.Options) (harness.Reply, error) {
	return f.reply(ctx, prompt, o, true)
}

func (f *fake) lastOpts() harness.Options {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.opts[len(f.opts)-1]
}

func (f *fake) lastPrompt() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.prompts) == 0 {
		return ""
	}
	return f.prompts[len(f.prompts)-1]
}

type testEnv struct {
	e       *Engine
	fakes   map[string]*fake
	scripts map[string][]string
}

func newTestEngine(t *testing.T, scripts map[string][]string) *testEnv {
	t.Helper()
	return newTestEngineModel(t, scripts, "")
}

// newTestEngineModel pins the model this process declares it runs, the way
// PARLEY_MODEL does for a real one.
func newTestEngineModel(t *testing.T, scripts map[string][]string, declared string) *testEnv {
	t.Helper()
	t.Chdir(t.TempDir())
	t.Setenv("PARLEY_IDENTITY", "opencode")
	t.Setenv("PARLEY_MODEL", declared)
	t.Setenv("PARLEY_CHAIN", "")
	t.Setenv("PARLEY_DEPTH", "")

	cfg := config.Default()
	cfg.Participants = map[string]config.Participant{
		"claude":   {Harness: "claude"},
		"opencode": {Harness: "opencode"},
	}
	cfg.Store = filepath.Join(t.TempDir(), "p.db")
	cfg.DefaultTimeoutS = 30
	st, err := store.Open(cfg.Store)
	if err != nil {
		t.Fatal(err)
	}
	byHarness := map[string]*fake{}
	for name, script := range scripts {
		byHarness[name] = &fake{name: name, script: script, running: make(chan struct{})}
	}
	e := NewWith(cfg, st, func(p config.Participant) harness.Harness {
		return byHarness[p.Harness]
	})
	t.Cleanup(func() { e.Shutdown() })
	return &testEnv{e: e, fakes: byHarness, scripts: scripts}
}

func TestSendEphemeral(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"hi"}})
	res, err := env.e.Send(context.Background(), SendRequest{To: "claude", Message: "are you there?"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reply.Body != "hi" {
		t.Fatalf("%q", res.Reply.Body)
	}
	if res.Conversation.Status != "closed" {
		t.Fatalf("ephemeral should be closed: %s", res.Conversation.Status)
	}
	view, err := env.e.Read(context.Background(), res.Conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Messages) != 2 {
		t.Fatalf("messages: %d", len(view.Messages))
	}
}

func TestConversationFlow(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"first", "second"}})
	view, err := env.e.Open(context.Background(), "choose a cache", "repo at /tmp/x", 0)
	if err != nil {
		t.Fatal(err)
	}
	id := view.Conversation.ID

	if _, err := env.e.Send(context.Background(), SendRequest{ConversationID: id, To: "claude", Message: "Redis or in-memory?"}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.e.Send(context.Background(), SendRequest{ConversationID: id, To: "claude", Message: "and at 10k rps?"}); err != nil {
		t.Fatal(err)
	}
	// the second turn must see the first one
	if p := env.fakes["claude"].lastPrompt(); !strings.Contains(p, "Redis or in-memory?") || !strings.Contains(p, "first") {
		t.Fatalf("recipient did not see the history:\n%s", p)
	}
	view, err = env.e.Close(context.Background(), id, "keep memory, benchmark pending")
	if err != nil {
		t.Fatal(err)
	}
	if view.Conversation.Status != "closed" {
		t.Fatalf("estado: %s", view.Conversation.Status)
	}
	if _, err := env.e.Send(context.Background(), SendRequest{ConversationID: id, To: "claude", Message: "again"}); err == nil {
		t.Fatal("must not accept messages after closing")
	}
}

func TestSendCarriesTheConversationContext(t *testing.T) {
	tests := []struct {
		name   string
		open   string
		extra  string
		counts map[string]int
	}{
		{
			name:   "shared context from open reaches the harness",
			open:   "repo at /tmp/x",
			counts: map[string]int{"repo at /tmp/x": 1},
		},
		{
			name:   "per-send context is added to the shared one",
			open:   "repo at /tmp/x",
			extra:  "the service is Go",
			counts: map[string]int{"repo at /tmp/x": 1, "the service is Go": 1},
		},
		{
			name:   "ephemeral context is sent once",
			extra:  "only once",
			counts: map[string]int{"only once": 1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newTestEngine(t, map[string][]string{"claude": {"ok"}})
			req := SendRequest{To: "claude", Message: "which cache?", Context: tt.extra}
			if tt.open != "" {
				view, err := env.e.Open(context.Background(), "choose a cache", tt.open, 0)
				if err != nil {
					t.Fatal(err)
				}
				req.ConversationID = view.Conversation.ID
			}
			if _, err := env.e.Send(context.Background(), req); err != nil {
				t.Fatal(err)
			}
			prompt := env.fakes["claude"].lastPrompt()
			for want, n := range tt.counts {
				if got := strings.Count(prompt, want); got != n {
					t.Fatalf("prompt has %q %d times, want %d:\n%s", want, got, n, prompt)
				}
			}
		})
	}
}

func TestSendErrorIsRecordedAndReturned(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"ERR:timeout"}})
	res, err := env.e.Send(context.Background(), SendRequest{To: "claude", Message: "q"})
	if err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("the harness error must be returned: %v", err)
	}
	view, rerr := env.e.Read(context.Background(), res.Conversation.ID)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if view.Conversation.Status != "closed" {
		t.Fatalf("a failed ephemeral conversation must still be closed: %s", view.Conversation.Status)
	}
	// The question and then the failure, which is never taken for an answer.
	if len(view.Messages) != 2 || view.Messages[1].Kind != "error" || !strings.Contains(view.Messages[1].Body, "timeout") {
		t.Fatalf("the failure must be in the transcript as an error: %+v", view.Messages)
	}
}

func TestLoopGuard(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"ok"}})
	env.e.chain = []string{"opencode", "claude"}
	_, err := env.e.Send(context.Background(), SendRequest{To: "claude", Message: "q"})
	if !errors.Is(err, ErrLoop) {
		t.Fatalf("expected ErrLoop: %v", err)
	}
}

func TestDepthGuard(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"ok"}})
	env.e.depth = env.e.cfg.MaxDepth
	_, err := env.e.Send(context.Background(), SendRequest{To: "claude", Message: "q"})
	if !errors.Is(err, ErrDepth) {
		t.Fatalf("expected ErrDepth: %v", err)
	}
}

func TestSendRetriesFreshSession(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"ERR:No conversation found with session ID abc", "fresh answer"}})
	dir, _ := os.Getwd()
	env.e.cfg.Participants["claude"] = config.Participant{Harness: "claude", Dir: dir, SessionScope: "directory"}
	if err := env.e.st.SetSession(context.Background(), "claude", dir, "abc"); err != nil {
		t.Fatal(err)
	}
	res, err := env.e.Send(context.Background(), SendRequest{To: "claude", Message: "q"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reply.Body != "fresh answer" {
		t.Fatalf("%q", res.Reply.Body)
	}
	if f := env.fakes["claude"]; f.cont != 1 || f.started != 1 {
		t.Fatalf("cont=%d started=%d", f.cont, f.started)
	}
	sid, _, _ := env.e.st.Session(context.Background(), "claude", dir)
	if sid == "abc" {
		t.Fatal("did not store the new session")
	}
}

func TestParticipantsAreSortedAndNameTheirHarness(t *testing.T) {
	env := newTestEngine(t, map[string][]string{})
	env.e.cfg.Participants["aaa"] = config.Participant{Spec: &harness.Spec{Bin: "mytool", Start: []string{"run"}}}
	var names, harnesses []string
	for _, p := range env.e.Participants(context.Background()) {
		names = append(names, p["name"])
		harnesses = append(harnesses, p["harness"])
	}
	if got, want := strings.Join(names, ","), "aaa,claude,opencode"; got != want {
		t.Fatalf("participants must come sorted: %s", got)
	}
	if got, want := strings.Join(harnesses, ","), "custom,claude,opencode"; got != want {
		t.Fatalf("a participant with only an inline spec is a custom harness: %s", got)
	}
}

func TestUnknownParticipant(t *testing.T) {
	env := newTestEngine(t, map[string][]string{})
	_, err := env.e.Send(context.Background(), SendRequest{To: "nadie", Message: "q"})
	if err == nil || !strings.Contains(err.Error(), `"nadie"`) || !strings.Contains(err.Error(), "claude, opencode") {
		t.Fatalf("the error must name the participant and list the valid ones: %v", err)
	}
}

func TestSendDoesNotSpendATurnWhenTheMessageCannotBeRecorded(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"ok"}})
	db, err := sql.Open("sqlite", "file:"+env.e.cfg.StorePath()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`CREATE TRIGGER reject_message BEFORE INSERT ON messages
BEGIN SELECT RAISE(ABORT, 'store is read-only'); END;`); err != nil {
		t.Fatal(err)
	}

	if _, err := env.e.Send(context.Background(), SendRequest{To: "claude", Message: "q"}); err == nil || !strings.Contains(err.Error(), "store is read-only") {
		t.Fatalf("expected the store error to survive, got %v", err)
	}
	if calls := env.fakes["claude"].calls; calls != 0 {
		t.Fatalf("the harness ran %d time(s); a message that cannot be stored must not cost a turn", calls)
	}
}

func TestReadOnlyDefault(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"ok"}})
	if _, err := env.e.Send(context.Background(), SendRequest{To: "claude", Message: "q"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(env.fakes["claude"].lastPrompt(), "read-only") {
		t.Fatal("the prompt should declare read-only")
	}
	if !env.fakes["claude"].lastOpts().ReadOnly {
		t.Fatal("the harness must be told to run read-only, not only the prompt")
	}
}

func TestTwoModelsOfOneHarnessShareAConversation(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"opencode": {"from deepseek", "from kimi"}})
	env.e.cfg.Participants["deepseek"] = config.Participant{Harness: "opencode", Model: "deepseek/v4"}
	env.e.cfg.Participants["kimi"] = config.Participant{Harness: "opencode", Model: "opencode-go/kimi-k3", Args: []string{"--variant", "high"}}
	ctx := context.Background()
	view, err := env.e.Open(ctx, "spec", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	id := view.Conversation.ID

	if _, err := env.e.Send(ctx, SendRequest{ConversationID: id, To: "deepseek", Message: "position?"}); err != nil {
		t.Fatal(err)
	}
	if o := env.fakes["opencode"].lastOpts(); o.Model != "deepseek/v4" {
		t.Fatalf("deepseek ran with model %q", o.Model)
	}
	if _, err := env.e.Send(ctx, SendRequest{ConversationID: id, To: "kimi", Message: "and you?"}); err != nil {
		t.Fatal(err)
	}
	if o := env.fakes["opencode"].lastOpts(); o.Model != "opencode-go/kimi-k3" || strings.Join(o.Args, " ") != "--variant high" {
		t.Fatalf("kimi ran with %+v", o)
	}

	view, err = env.e.Read(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	md := view.Markdown()
	for _, want := range []string{"### deepseek · deepseek/v4", "### kimi · opencode-go/kimi-k3", "### opencode", "from kimi"} {
		if !strings.Contains(md, want) {
			t.Fatalf("transcript lacks %q:\n%s", want, md)
		}
	}
	if !strings.Contains(md, "Participants: opencode, deepseek (deepseek/v4), kimi (opencode-go/kimi-k3)") {
		t.Fatalf("header does not list who took part:\n%s", md)
	}
}

func TestMaxTurnsRefusesTheNextTurn(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"one", "two", "three"}})
	ctx := context.Background()
	view, err := env.e.Open(ctx, "budget", "", 2)
	if err != nil {
		t.Fatal(err)
	}
	id := view.Conversation.ID
	for range 2 {
		if _, err := env.e.Send(ctx, SendRequest{ConversationID: id, To: "claude", Message: "q"}); err != nil {
			t.Fatal(err)
		}
	}
	_, err = env.e.Send(ctx, SendRequest{ConversationID: id, To: "claude", Message: "q3"})
	if !errors.Is(err, ErrTurnLimit) {
		t.Fatalf("expected ErrTurnLimit, got %v", err)
	}
	if calls := env.fakes["claude"].calls; calls != 2 {
		t.Fatalf("the harness ran %d times", calls)
	}
	view, err = env.e.Read(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if view.Total != 4 {
		t.Fatalf("a refused turn must leave no message behind: %d messages", view.Total)
	}
	if !strings.Contains(view.Markdown(), "turns: 2/2") {
		t.Fatalf("read should show the turns spent:\n%s", view.Markdown())
	}
}

func TestCancelStopsARunningTurn(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"BLOCK"}})
	env.e.pollEvery = 20 * time.Millisecond
	ctx := context.Background()
	view, err := env.e.Open(ctx, "slow", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	id := view.Conversation.ID
	if _, err := env.e.Cancel(ctx, id); err == nil {
		t.Fatal("cancel with nothing running must say so")
	}

	done := make(chan error, 1)
	go func() {
		_, err := env.e.Send(ctx, SendRequest{ConversationID: id, To: "claude", Message: "q"})
		done <- err
	}()
	<-env.fakes["claude"].running
	turns, err := env.e.Cancel(ctx, id)
	if err != nil || len(turns) != 1 || turns[0].Participant != "claude" {
		t.Fatalf("cancel: %+v %v", turns, err)
	}
	if err := <-done; !errors.Is(err, ErrCancelled) {
		t.Fatalf("expected ErrCancelled, got %v", err)
	}
	view, err = env.e.Read(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if last := view.Messages[len(view.Messages)-1]; last.Kind != "error" {
		t.Fatalf("a cancelled turn must be recorded as an error, got %+v", last)
	}
	if _, err := env.e.Cancel(ctx, id); err == nil {
		t.Fatal("the finished turn is still registered as running")
	}
}

func TestReadShowsATurnInProgress(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"BLOCK"}})
	env.e.pollEvery = 20 * time.Millisecond
	ctx := context.Background()
	view, err := env.e.Open(ctx, "slow", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	id := view.Conversation.ID
	if strings.Contains(view.Markdown(), "in progress") {
		t.Fatalf("nothing is running yet:\n%s", view.Markdown())
	}

	done := make(chan error, 1)
	go func() {
		_, err := env.e.Send(ctx, SendRequest{ConversationID: id, To: "claude", Message: "q"})
		done <- err
	}()
	<-env.fakes["claude"].running
	view, err = env.e.Read(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Running) != 1 || view.Running[0].Participant != "claude" {
		t.Fatalf("running turns: %+v", view.Running)
	}
	if !strings.Contains(view.Markdown(), "turn in progress: claude, since ") {
		t.Fatalf("read must say who is working:\n%s", view.Markdown())
	}

	if _, err := env.e.Cancel(ctx, id); err != nil {
		t.Fatal(err)
	}
	<-done
	view, _ = env.e.Read(ctx, id)
	if len(view.Running) != 0 || strings.Contains(view.Markdown(), "in progress") {
		t.Fatalf("a finished turn is not in progress:\n%s", view.Markdown())
	}
}

func TestCloseSummaryConfirmsTheClose(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"a long peer reply"}})
	ctx := context.Background()
	view, err := env.e.Open(ctx, "t", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	id := view.Conversation.ID
	if _, err := env.e.Send(ctx, SendRequest{ConversationID: id, To: "claude", Message: "q"}); err != nil {
		t.Fatal(err)
	}
	view, err = env.e.Close(ctx, id, "decided X")
	if err != nil {
		t.Fatal(err)
	}
	got := view.CloseSummary()
	if !strings.HasPrefix(got, "closed "+id) || !strings.Contains(got, "note: decided X") || strings.Contains(got, "peer reply") {
		t.Fatalf("summary: %q", got)
	}
	list, err := env.e.List(ctx, "", 10)
	if err != nil || list[0].Status != "closed" {
		t.Fatalf("list disagrees with close: %+v %v", list, err)
	}
	if _, err := env.e.Close(ctx, id, ""); err == nil {
		t.Fatal("closing twice must fail")
	}
}

func TestPage(t *testing.T) {
	v := View{Total: 5}
	for _, b := range []string{"m0", "m1", "m2", "m3", "m4"} {
		v.Messages = append(v.Messages, store.Message{Body: b, Kind: "message"})
	}
	cases := []struct {
		offset, limit, tail int
		want                string
		wantOffset          int
	}{
		{0, 0, 0, "m0 m1 m2 m3 m4", 0},
		{0, 0, 2, "m3 m4", 3},
		{1, 2, 0, "m1 m2", 1},
		{4, 10, 0, "m4", 4},
		{9, 0, 0, "", 5},
		{0, 0, 9, "m0 m1 m2 m3 m4", 0},
		{0, 1, 3, "m2", 2},
	}
	for _, c := range cases {
		p, err := v.Page(c.offset, c.limit, c.tail)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, m := range p.Messages {
			got = append(got, m.Body)
		}
		if strings.Join(got, " ") != c.want || p.Offset != c.wantOffset {
			t.Fatalf("%+v: got %q at %d", c, got, p.Offset)
		}
	}
	if _, err := v.Page(1, 0, 1); err == nil {
		t.Fatal("tail with offset must be rejected")
	}
	past, _ := v.Page(9, 0, 0)
	if md := past.Markdown(); !strings.Contains(md, "no messages in this range (5 in total)") {
		t.Fatalf("past the end:\n%s", md)
	}
}

func TestParticipantsSayWhenReadOnlyIsNotEnforced(t *testing.T) {
	env := newTestEngine(t, map[string][]string{})
	env.e.cfg.Participants["custom"] = config.Participant{Spec: &harness.Spec{Bin: "mytool", Start: []string{"run"}}}
	for _, p := range env.e.Participants(context.Background()) {
		enforced := !strings.Contains(p["permission"], "not enforced")
		if want := p["name"] != "custom"; enforced != want {
			t.Fatalf("%s: permission %q", p["name"], p["permission"])
		}
	}
}

func TestReloadPicksUpAnEditedConfig(t *testing.T) {
	t.Chdir(t.TempDir())
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("PARLEY_CONFIG", path)
	write := func(body string, at time.Time) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	write(`{"store":"`+filepath.Join(t.TempDir(), "p.db")+`","participants":{"claude":{"harness":"claude"}}}`, now)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(cfg.StorePath())
	if err != nil {
		t.Fatal(err)
	}
	e := New(cfg, st)
	t.Cleanup(func() { e.Shutdown() })

	if err := e.Reload(); err != nil || len(e.Participants(context.Background())) != 1 {
		t.Fatalf("untouched config: %v %v", err, e.Participants(context.Background()))
	}

	write(`{"participants":{"claude":{"harness":"claude"},"cursor-opus":{"harness":"cursor","model":"claude-opus-5-5-high"}}}`, now.Add(time.Hour))
	if err := e.Reload(); err != nil {
		t.Fatal(err)
	}
	if got := e.Participants(context.Background()); len(got) != 2 || got[1]["name"] != "cursor-opus" || got[1]["model"] != "claude-opus-5-5-high" {
		t.Fatalf("the edit was not picked up: %v", got)
	}

	write(`{ not json`, now.Add(2*time.Hour))
	if err := e.Reload(); err == nil {
		t.Fatal("a broken edit must be reported")
	}
	if len(e.Participants(context.Background())) != 2 {
		t.Fatal("a broken edit must leave the last good config in place")
	}
}

func TestFailedTurnsAreCountedApartFromReplies(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"ERR:boom", "fine"}})
	ctx := context.Background()
	view, err := env.e.Open(ctx, "flaky", "", 3)
	if err != nil {
		t.Fatal(err)
	}
	id := view.Conversation.ID
	if _, err := env.e.Send(ctx, SendRequest{ConversationID: id, To: "claude", Message: "q1"}); err == nil {
		t.Fatal("expected the harness error")
	}
	view, err = env.e.Read(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if view.Failed != 1 {
		t.Fatalf("failed turns = %d", view.Failed)
	}
	if !strings.Contains(view.Markdown(), "turns: 1/3 (1 failed)") {
		t.Fatalf("the header must say a spent turn did not produce a reply:\n%s", view.Markdown())
	}
	if _, err := env.e.Send(ctx, SendRequest{ConversationID: id, To: "claude", Message: "q2"}); err != nil {
		t.Fatal(err)
	}
	view, _ = env.e.Read(ctx, id)
	if !strings.Contains(view.Markdown(), "turns: 2/3 (1 failed)") {
		t.Fatalf("%s", view.Markdown())
	}
}

func TestErrorKeepsTheHarnessRemedyInTheTranscript(t *testing.T) {
	remedy := "Pass --trust, --yolo, or -f if you trust this directory"
	long := "Workspace Trust Required " + strings.Repeat("Cursor Agent can execute code. ", 12) + remedy
	env := newTestEngine(t, map[string][]string{"claude": {"ERR:" + long}})
	ctx := context.Background()
	view, err := env.e.Open(ctx, "trust", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	id := view.Conversation.ID
	_, _ = env.e.Send(ctx, SendRequest{ConversationID: id, To: "claude", Message: "q"})
	view, _ = env.e.Read(ctx, id)
	if !strings.Contains(view.Markdown(), remedy) {
		t.Fatalf("the error was cut before the remedy:\n%s", view.Markdown())
	}
}

func TestParticipantsSayBothSwitchesAreNeededToWrite(t *testing.T) {
	env := newTestEngine(t, nil)
	env.e.cfg.Participants["editor"] = config.Participant{Harness: "claude", Permission: "write"}
	perm := map[string]string{}
	for _, p := range env.e.Participants(context.Background()) {
		perm[p["name"]] = p["permission"]
	}
	if !strings.Contains(perm["claude"], `permission: "write"`) {
		t.Errorf("a read_only participant must say how to allow edits: %q", perm["claude"])
	}
	if !strings.Contains(perm["editor"], "write=true") {
		t.Errorf("a write participant must say the call needs write=true too: %q", perm["editor"])
	}
}

func TestSendSaysWhenWriteWasIgnored(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"a", "b"}})
	env.e.cfg.Participants["editor"] = config.Participant{Harness: "claude", Permission: "write"}
	ctx := context.Background()

	res, err := env.e.Send(ctx, SendRequest{To: "claude", Message: "edit it", Write: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Notice, `"permission": "write"`) {
		t.Fatalf("write=true on a read_only participant must be reported: %q", res.Notice)
	}

	res, err = env.e.Send(ctx, SendRequest{To: "editor", Message: "edit it", Write: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Notice != "" {
		t.Fatalf("nothing was ignored: %q", res.Notice)
	}
	res, _ = env.e.Send(ctx, SendRequest{To: "claude", Message: "just read"})
	if res.Notice != "" {
		t.Fatalf("no write was asked for: %q", res.Notice)
	}
}

func TestTranscriptNamesTheModelTheHarnessReported(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"one", "two"}})
	env.fakes["claude"].reports = "claude-opus-5-5"
	env.e.cfg.Participants["pinned"] = config.Participant{Harness: "claude", Model: "opus"}
	ctx := context.Background()
	view, err := env.e.Open(ctx, "who spoke", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	id := view.Conversation.ID
	for _, to := range []string{"claude", "pinned"} {
		if _, err := env.e.Send(ctx, SendRequest{ConversationID: id, To: to, Message: "q"}); err != nil {
			t.Fatal(err)
		}
	}
	md := func() string { v, _ := env.e.Read(ctx, id); return v.Markdown() }()
	if !strings.Contains(md, "### claude · claude-opus-5-5") {
		t.Fatalf("no model configured: the reported one must be recorded:\n%s", md)
	}
	if !strings.Contains(md, "### pinned · opus") || strings.Contains(md, "pinned · claude-opus-5-5") {
		t.Fatalf("a configured model wins over the reported one:\n%s", md)
	}
}

func TestTheQuestionCarriesTheModelTheCallerDeclared(t *testing.T) {
	env := newTestEngineModel(t, map[string][]string{"opencode": {"answered"}}, "deepseek-v4.1-flash")
	env.fakes["opencode"].reports = "claude-sonnet-5-5"
	ctx := context.Background()
	view, err := env.e.Open(ctx, "who asked", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	id := view.Conversation.ID
	if _, err := env.e.Send(ctx, SendRequest{ConversationID: id, To: "opencode", Message: "q"}); err != nil {
		t.Fatal(err)
	}
	msgs, err := env.e.st.Messages(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Author != "opencode" || msgs[0].Model != "deepseek-v4.1-flash" || msgs[0].ModelSource != "declared" {
		t.Fatalf("the question must carry the declared model: %+v", msgs)
	}
	md := func() string { v, _ := env.e.Read(ctx, id); return v.Markdown() }()
	if !strings.Contains(md, "### opencode (asking) · deepseek-v4.1-flash (declared)") {
		t.Fatalf("a declared model must be marked as such:\n%s", md)
	}
	if !strings.Contains(md, "### opencode · claude-sonnet-5-5") || strings.Contains(md, "claude-sonnet-5-5 (declared)") {
		t.Fatalf("a reported model must not be marked as declared:\n%s", md)
	}
	if !strings.Contains(md, "opencode (deepseek-v4.1-flash (declared), claude-sonnet-5-5)") {
		t.Fatalf("the header must keep the two models apart:\n%s", md)
	}
	v, err := env.e.Read(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Authors) != 1 || !slices.Contains(v.Authors[0].Models, "deepseek-v4.1-flash") || slices.Contains(v.Authors[0].Models, "deepseek-v4.1-flash (declared)") {
		t.Fatalf("the model ids must stay raw for a machine to compare: %+v", v.Authors)
	}
	if !slices.Contains(v.Authors[0].Declared, "deepseek-v4.1-flash") {
		t.Fatalf("the declared model must be listed as declared: %+v", v.Authors)
	}
}

func TestAPinnedModelIsNotMarkedAsDeclared(t *testing.T) {
	env := newTestEngineModel(t, map[string][]string{"opencode": {"a"}}, "same-model")
	env.e.cfg.Participants["opencode"] = config.Participant{Harness: "opencode", Model: "same-model"}
	ctx := context.Background()
	view, err := env.e.Open(ctx, "same model", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.e.Send(ctx, SendRequest{ConversationID: view.Conversation.ID, To: "opencode", Message: "q"}); err != nil {
		t.Fatal(err)
	}
	md := func() string { v, _ := env.e.Read(ctx, view.Conversation.ID); return v.Markdown() }()
	if !strings.Contains(md, "Participants: opencode (same-model)\n") {
		t.Fatalf("a pinned model is not a claim:\n%s", md)
	}
}

func TestWithoutADeclaredModelTheQuestionRecordsNothing(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"ok"}})
	ctx := context.Background()
	view, err := env.e.Open(ctx, "silent caller", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.e.Send(ctx, SendRequest{ConversationID: view.Conversation.ID, To: "claude", Message: "q"}); err != nil {
		t.Fatal(err)
	}
	msgs, err := env.e.st.Messages(ctx, view.Conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Model != "" || msgs[0].ModelSource != "" {
		t.Fatalf("an unknown model must stay unknown, never guessed: %+v", msgs)
	}
	md := func() string { v, _ := env.e.Read(ctx, view.Conversation.ID); return v.Markdown() }()
	if strings.Contains(md, "(declared)") {
		t.Fatalf("nothing was declared:\n%s", md)
	}
}

func TestAChildGetsTheModelParleyPinnedAndNeverTheParentOne(t *testing.T) {
	env := newTestEngineModel(t, map[string][]string{"claude": {"a", "b"}, "opencode": {"c"}}, "parent-model")
	env.e.cfg.Participants["pinned"] = config.Participant{Harness: "claude", Model: "configured-model"}
	ctx := context.Background()
	view, err := env.e.Open(ctx, "chain", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	id := view.Conversation.ID
	cases := []struct {
		to, model, want string
	}{
		{"pinned", "", "configured-model"},
		{"pinned", "call-model", "call-model"},
		{"opencode", "", ""},
	}
	for _, c := range cases {
		if _, err := env.e.Send(ctx, SendRequest{ConversationID: id, To: c.to, Message: "q", Model: c.model}); err != nil {
			t.Fatal(err)
		}
		childEnv := env.fakes[env.e.cfg.Participants[c.to].Harness].lastOpts().Env
		got, found := lastEnv(childEnv, "PARLEY_MODEL")
		if !found {
			t.Fatalf("%s: PARLEY_MODEL missing from the child env: %v", c.to, childEnv)
		}
		if got != c.want {
			t.Fatalf("%s with model %q: child PARLEY_MODEL = %q, want %q", c.to, c.model, got, c.want)
		}
	}
}

// lastEnv returns the last value of key, which is the one a child process sees:
// os/exec drops earlier duplicates.
func lastEnv(env []string, key string) (string, bool) {
	val, found := "", false
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			val, found = v, true
		}
	}
	return val, found
}

func TestACumulativeCostIsRecordedPerTurn(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"a", "b"}})
	env.fakes["claude"].costs = []float64{0.25, 0.40}
	ctx := context.Background()
	view, err := env.e.Open(ctx, "cost", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := env.e.Send(ctx, SendRequest{ConversationID: view.Conversation.ID, To: "claude", Message: "q"}); err != nil {
			t.Fatal(err)
		}
	}
	msgs, err := env.e.st.Messages(ctx, view.Conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 4 || msgs[1].CostUSD != 0.25 || math.Abs(msgs[3].CostUSD-0.15) > 1e-9 {
		t.Fatalf("a session total must be recorded as the turn's share: %+v", msgs)
	}
}

func TestAPerTurnCostIsRecordedAsReported(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"opencode": {"a", "b"}})
	env.fakes["opencode"].costs = []float64{0.25, 0.40}
	ctx := context.Background()
	view, err := env.e.Open(ctx, "cost", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := env.e.Send(ctx, SendRequest{ConversationID: view.Conversation.ID, To: "opencode", Message: "q"}); err != nil {
			t.Fatal(err)
		}
	}
	msgs, err := env.e.st.Messages(ctx, view.Conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 4 || msgs[1].CostUSD != 0.25 || msgs[3].CostUSD != 0.40 {
		t.Fatalf("a per-turn cost must be recorded as reported: %+v", msgs)
	}
}

func TestAnExistingSessionWithoutABaselineRecordsNoCost(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"a", "b"}})
	env.fakes["claude"].costs = []float64{15.096, 15.24}
	ctx := context.Background()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	env.e.cfg.Participants["claude"] = config.Participant{Harness: "claude", Dir: dir, SessionScope: "directory"}
	if err := env.e.st.SetSession(ctx, "claude", dir, "sid_old"); err != nil {
		t.Fatal(err)
	}
	view, err := env.e.Open(ctx, "baseline", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := env.e.Send(ctx, SendRequest{ConversationID: view.Conversation.ID, To: "claude", Message: "q"}); err != nil {
			t.Fatal(err)
		}
	}
	msgs, err := env.e.st.Messages(ctx, view.Conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 4 || msgs[1].CostUSD != 0 || math.Abs(msgs[3].CostUSD-0.144) > 1e-9 {
		t.Fatalf("a session with no baseline must not record its whole total: %+v", msgs)
	}
}

func TestCacheTokensReachTheMessageAndTheTranscript(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"a"}})
	env.fakes["claude"].tokensIn, env.fakes["claude"].tokensOut = 2, 32
	env.fakes["claude"].cacheRead, env.fakes["claude"].cacheWrite = 9000, 17079
	ctx := context.Background()
	view, err := env.e.Open(ctx, "cache", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.e.Send(ctx, SendRequest{ConversationID: view.Conversation.ID, To: "claude", Message: "q"}); err != nil {
		t.Fatal(err)
	}
	msgs, err := env.e.st.Messages(ctx, view.Conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[1].CacheReadTokens != 9000 || msgs[1].CacheWriteTokens != 17079 {
		t.Fatalf("cache tokens must reach the message: %+v", msgs)
	}
	md := func() string { v, _ := env.e.Read(ctx, view.Conversation.ID); return v.Markdown() }()
	if !strings.Contains(md, "cache 9000 r / 17079 w") {
		t.Fatalf("the transcript must show the cache: %s", md)
	}
}

func TestSendModelOverridesTheParticipantModelForThatCall(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"a", "b", "c"}})
	env.e.cfg.Participants["claude"] = config.Participant{Harness: "claude", Model: "sonnet"}
	ctx := context.Background()
	view, err := env.e.Open(ctx, "models", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	id := view.Conversation.ID
	for _, model := range []string{"", "opus", ""} {
		if _, err := env.e.Send(ctx, SendRequest{ConversationID: id, To: "claude", Message: "q", Model: model}); err != nil {
			t.Fatal(err)
		}
	}
	opts := env.fakes["claude"].opts
	if got := []string{opts[0].Model, opts[1].Model, opts[2].Model}; got[0] != "sonnet" || got[1] != "opus" || got[2] != "sonnet" {
		t.Fatalf("models passed to the harness: %v", got)
	}
	view, _ = env.e.Read(ctx, id)
	if !strings.Contains(view.Markdown(), "### claude · opus") || !strings.Contains(view.Markdown(), "Participants: opencode, claude (sonnet, opus)") {
		t.Fatalf("the transcript must say which model answered each turn:\n%s", view.Markdown())
	}
}

func TestModelOverrideGetsItsOwnSession(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": nil})
	f := env.fakes["claude"]
	ctx := context.Background()
	view, err := env.e.Open(ctx, "sessions", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	id := view.Conversation.ID
	send := func(model string) {
		t.Helper()
		if _, err := env.e.Send(ctx, SendRequest{ConversationID: id, To: "claude", Message: "q", Model: model}); err != nil {
			t.Fatal(err)
		}
	}
	// Harnesses disagree on resuming a session with another model (claude keeps
	// the old one, codex warns), so a different model never resumes the other's.
	send("")
	send("")
	if f.started != 1 || f.cont != 1 {
		t.Fatalf("plain turns share a session: started=%d cont=%d", f.started, f.cont)
	}
	send("opus")
	if f.started != 2 {
		t.Fatalf("a new model must start its own session: started=%d cont=%d", f.started, f.cont)
	}
	send("opus")
	send("")
	if f.started != 2 || f.cont != 3 {
		t.Fatalf("each model resumes its own session: started=%d cont=%d", f.started, f.cont)
	}

	if err := env.e.ResetSession(ctx, "claude", ""); err != nil {
		t.Fatal(err)
	}
	send("")
	send("opus")
	if f.started != 4 {
		t.Fatalf("reset must clear the override sessions too: started=%d", f.started)
	}
}

func TestUsageIsKeptPerMessageAndNeverSummedAcrossHarnesses(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"one"}, "opencode": {"two"}})
	env.fakes["claude"].tokensIn, env.fakes["claude"].tokensOut = 9178, 134
	ctx := context.Background()
	view, err := env.e.Open(ctx, "usage", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	id := view.Conversation.ID
	for _, to := range []string{"claude", "opencode"} {
		if _, err := env.e.Send(ctx, SendRequest{ConversationID: id, To: to, Message: "q"}); err != nil {
			t.Fatal(err)
		}
	}
	view, _ = env.e.Read(ctx, id)
	md := view.Markdown()
	if !strings.Contains(md, "9178 in / 134 out") {
		t.Fatalf("the message that reported usage must show it:\n%s", md)
	}
	if strings.Count(md, " in / ") != 1 {
		t.Fatalf("a message that reported nothing must not show a made-up zero:\n%s", md)
	}
	if strings.Contains(strings.SplitN(md, "\n\n", 3)[1], "tokens") {
		t.Fatalf("token counts are not comparable across harnesses, so the header must not total them:\n%s", md)
	}
}

// waitRunning spins until the conversation has n turns registered. It never
// sleeps: a turn registers before it asks for the participant's lock.
func waitRunning(t *testing.T, e *Engine, id string, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if v, err := e.Read(context.Background(), id); err == nil && len(v.Running) >= n {
			return
		}
		runtime.Gosched()
	}
	t.Fatalf("conversation %s never had %d turns running", id, n)
}

func gated(t *testing.T, script ...string) *testEnv {
	t.Helper()
	env := newTestEngine(t, map[string][]string{"claude": script})
	env.e.pollEvery = 20 * time.Millisecond
	f := env.fakes["claude"]
	f.gate = make(chan struct{})
	f.entered = make(chan struct{}, 4)
	return env
}

func TestTurnsToOneParticipantRunOneAtATimeOnOneSession(t *testing.T) {
	env := gated(t, "GATE", "second reply")
	f := env.fakes["claude"]
	ctx := context.Background()
	view, err := env.e.Open(ctx, "race", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	id := view.Conversation.ID
	send := func(msg string) chan error {
		done := make(chan error, 1)
		go func() {
			_, err := env.e.Send(ctx, SendRequest{ConversationID: id, To: "claude", Message: msg})
			done <- err
		}()
		return done
	}

	first := send("FIRST-Q")
	<-f.entered // the first turn is inside the harness and holds the participant
	second := send("SECOND-Q")
	waitRunning(t, env.e, id, 2)
	// The second turn is registered and would be inside the harness by now if
	// nothing held it back.
	for range 500 {
		runtime.Gosched()
	}
	close(f.gate)
	for _, done := range []chan error{first, second} {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}

	if f.maxActive != 1 {
		t.Fatalf("%d harness calls ran at once for one participant", f.maxActive)
	}
	// Both turns on one session: the second resumed what the first started,
	// instead of starting a session that the last writer would orphan.
	if f.started != 1 || f.cont != 1 {
		t.Fatalf("started=%d continued=%d: the turns did not share a session", f.started, f.cont)
	}
	// It waited, so it must see the reply that arrived while it waited, and its
	// own question once, as the message and not as history.
	p := f.prompts[1]
	if !strings.Contains(p, "gated") {
		t.Fatalf("the second turn did not see the first one's reply:\n%s", p)
	}
	if n := strings.Count(p, "SECOND-Q"); n != 1 {
		t.Fatalf("its own question appears %d times:\n%s", n, p)
	}
}

func TestCancelPreemptsATurnWaitingForTheParticipant(t *testing.T) {
	env := gated(t, "GATE", "never asked")
	f := env.fakes["claude"]
	ctx := context.Background()
	a, _ := env.e.Open(ctx, "holder", "", 0)
	b, _ := env.e.Open(ctx, "waiter", "", 0)

	holder := make(chan error, 1)
	go func() {
		_, err := env.e.Send(ctx, SendRequest{ConversationID: a.Conversation.ID, To: "claude", Message: "q"})
		holder <- err
	}()
	<-f.entered
	waiter := make(chan error, 1)
	go func() {
		_, err := env.e.Send(ctx, SendRequest{ConversationID: b.Conversation.ID, To: "claude", Message: "q"})
		waiter <- err
	}()
	waitRunning(t, env.e, b.Conversation.ID, 1)

	if _, err := env.e.Cancel(ctx, b.Conversation.ID); err != nil {
		t.Fatal(err)
	}
	if err := <-waiter; !errors.Is(err, ErrCancelled) {
		t.Fatalf("a turn waiting for the participant must be cancellable, got %v", err)
	}
	if f.calls != 1 {
		t.Fatalf("the cancelled turn reached the harness: %d calls", f.calls)
	}
	close(f.gate)
	if err := <-holder; err != nil {
		t.Fatalf("cancelling the waiter must not touch the holder: %v", err)
	}
}

// Without the heartbeat a turn longer than the staleness threshold would lose
// the participant to a waiting one while it is still running.
func TestRunningTurnRenewsItsLease(t *testing.T) {
	env := gated(t, "GATE")
	f := env.fakes["claude"]
	ctx := context.Background()
	view, err := env.e.Open(ctx, "long", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+env.e.cfg.StorePath()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	seen := func() string {
		var s string
		_ = db.QueryRow(`SELECT seen_at FROM turn_locks`).Scan(&s)
		return s
	}

	done := make(chan error, 1)
	go func() {
		_, err := env.e.Send(ctx, SendRequest{ConversationID: view.Conversation.ID, To: "claude", Message: "q"})
		done <- err
	}()
	<-f.entered
	first := seen()
	if first == "" {
		t.Fatal("a running turn must hold the participant's lease")
	}
	deadline := time.Now().Add(5 * time.Second)
	for seen() == first {
		if time.Now().After(deadline) {
			t.Fatal("the lease was never renewed while the turn ran")
		}
		runtime.Gosched()
	}
	close(f.gate)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if seen() != "" {
		t.Fatal("the lease must be gone once the turn ends")
	}
}

func TestTheLockIsHeldUntilTheOutcomeIsRecorded(t *testing.T) {
	for _, tc := range []struct {
		name, script, kind string
	}{
		{"reply", "the answer", "message"},
		{"error", "ERR:boom", "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEngine(t, map[string][]string{"claude": {tc.script}})
			db, err := sql.Open("sqlite", "file:"+env.e.cfg.StorePath()+"?_pragma=busy_timeout(5000)")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			for _, q := range []string{
				`CREATE TABLE released(outcomes INTEGER)`,
				`CREATE TRIGGER on_release AFTER DELETE ON turn_locks BEGIN
				   INSERT INTO released SELECT count(*) FROM messages WHERE author='claude' AND kind='` + tc.kind + `';
				 END`,
			} {
				if _, err := db.Exec(q); err != nil {
					t.Fatal(err)
				}
			}

			_, _ = env.e.Send(context.Background(), SendRequest{To: "claude", Message: "q"})

			var releases, outcomes int
			if err := db.QueryRow(`SELECT count(*), coalesce(sum(outcomes),0) FROM released`).Scan(&releases, &outcomes); err != nil {
				t.Fatal(err)
			}
			if releases != 1 || outcomes != 1 {
				t.Fatalf("lock released %d times with %d %s recorded; want once, after the %s", releases, outcomes, tc.kind, tc.kind)
			}
		})
	}
}

func TestTheParticipantIsFreedWhenATurnPanics(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"PANIC", "fine"}})
	env.e.pollEvery = time.Hour
	env.e.staleAfter = time.Hour
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("the fake was meant to panic")
			}
		}()
		_, _ = env.e.Send(context.Background(), SendRequest{To: "claude", Message: "q"})
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := env.e.Send(ctx, SendRequest{To: "claude", Message: "q"}); err != nil {
		t.Fatalf("the participant is still held after a turn panicked: %v", err)
	}
}

func TestTheParticipantIsFreedWhenATurnFails(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"ERR:boom", "fine"}})
	// A lock that outlived its turn would be waited out only after the staleness
	// threshold, which is an hour here: the bounded context turns that into a failure.
	env.e.pollEvery = time.Hour
	env.e.staleAfter = time.Hour
	for i, wantErr := range []bool{true, false} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, err := env.e.Send(ctx, SendRequest{To: "claude", Message: "q"})
		cancel()
		if (err != nil) != wantErr {
			t.Fatalf("send %d: %v", i, err)
		}
		if err != nil && !strings.Contains(err.Error(), "boom") {
			t.Fatalf("send %d failed for the wrong reason (a leaked lock?): %v", i, err)
		}
	}
}

func TestSendNamesTheFieldThatIsMissing(t *testing.T) {
	env := newTestEngine(t, nil)
	if _, err := env.e.Send(context.Background(), SendRequest{Message: "hi"}); err == nil || err.Error() != "missing recipient" {
		t.Fatalf("a send with no recipient: %v", err)
	}
	if _, err := env.e.Send(context.Background(), SendRequest{To: "claude"}); err == nil || err.Error() != `empty message (to "claude")` {
		t.Fatalf("an empty message must name the recipient: %v", err)
	}
}

func TestEffortNeedsAHarnessThatDeclaresIt(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"ok"}})
	ctx := context.Background()
	if _, err := env.e.Send(ctx, SendRequest{To: "opencode", Message: "hi", Effort: "high"}); err == nil || !strings.Contains(err.Error(), "has no effort flag") {
		t.Fatalf("a harness without effort_args must refuse it: %v", err)
	}
	if _, err := env.e.Send(ctx, SendRequest{To: "claude", Message: "hi", Effort: "bogus"}); err == nil || !strings.Contains(err.Error(), "not one of") {
		t.Fatalf("an unknown tier must name the accepted ones: %v", err)
	}
	if n := env.fakes["claude"].calls; n != 0 {
		t.Fatalf("a refused effort must not reach the harness: %d calls", n)
	}
}

func TestEffortGetsItsOwnSession(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"a", "b", "c"}})
	ctx := context.Background()
	view, err := env.e.Open(ctx, "effort", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, effort := range []string{"high", "high", "low"} {
		if _, err := env.e.Send(ctx, SendRequest{ConversationID: view.Conversation.ID, To: "claude", Message: "q", Effort: effort}); err != nil {
			t.Fatal(err)
		}
	}
	f := env.fakes["claude"]
	if f.started != 2 || f.cont != 1 {
		t.Fatalf("same effort must resume, a new one must start: started=%d cont=%d", f.started, f.cont)
	}
	if got := f.lastOpts().Effort; got != "low" {
		t.Fatalf("effort did not reach the harness: %q", got)
	}
}

func TestEffortSessionKeysDoNotCollide(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"a", "b", "c", "d", "e", "f"}})
	ctx := context.Background()
	env.e.cfg.Participants["pinned"] = config.Participant{Harness: "claude", Model: "cfg/model"}
	view, err := env.e.Open(ctx, "keys", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	id := view.Conversation.ID
	send := func(model, effort string) {
		t.Helper()
		if _, err := env.e.Send(ctx, SendRequest{ConversationID: id, To: "pinned", Message: "q", Model: model, Effort: effort}); err != nil {
			t.Fatal(err)
		}
	}
	send("", "")          // 1: the plain session
	send("", "high")      // 2: configured model + effort
	send("other", "")     // 3: model override
	send("other", "high") // 4: override + effort
	send("other", "high") // 5: resumes 4, not 1 or 3
	f := env.fakes["claude"]
	if f.started != 4 || f.cont != 1 {
		t.Fatalf("each combination needs its own session: started=%d cont=%d", f.started, f.cont)
	}
	if err := env.e.ResetSession(ctx, "pinned", ""); err != nil {
		t.Fatal(err)
	}
	send("other", "high") // 6: the reset cleared the effort-keyed session too
	if f.started != 5 {
		t.Fatalf("session reset left the effort key behind: started=%d", f.started)
	}
}

func TestEffortRefusedBeforeSpendingATurn(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"ok"}})
	ctx := context.Background()
	view, err := env.e.Open(ctx, "t", "", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.e.Send(ctx, SendRequest{ConversationID: view.Conversation.ID, To: "opencode", Message: "hi", Effort: "high"}); err == nil {
		t.Fatal("opencode has no effort flag")
	}
	back, err := env.e.Read(ctx, view.Conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if back.Conversation.Turns != 0 || len(back.Messages) != 0 {
		t.Fatalf("a refused effort spent a turn or recorded a question: %+v", back.Conversation)
	}
	before, err := env.e.List(ctx, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.e.Send(ctx, SendRequest{To: "opencode", Message: "hi", Effort: "high"}); err == nil {
		t.Fatal("opencode has no effort flag")
	}
	after, err := env.e.List(ctx, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("a refused effort created an ephemeral conversation: %d -> %d", len(before), len(after))
	}
}

func TestModelsAnswersEvenWithoutAListingCommand(t *testing.T) {
	env := newTestEngine(t, nil)
	env.e.cfg.Participants["lister"] = config.Participant{Spec: &harness.Spec{Bin: "sh", ModelsArgs: []string{"-c", "printf 'm1\nm2'"}}}
	env.e.cfg.Participants["mute"] = config.Participant{Spec: &harness.Spec{Bin: "sh"}}
	env.e.cfg.Participants["broken"] = config.Participant{Spec: &harness.Spec{Bin: "sh", ModelsArgs: []string{"-c", "echo broken >&2; exit 1"}}}
	out, err := env.e.Models(context.Background(), "lister")
	if err != nil || !strings.Contains(out, "m1\nm2") {
		t.Fatalf("%q %v", out, err)
	}
	out, err = env.e.Models(context.Background(), "mute")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"configured model: none", "last reported by the harness: unknown", "no listing"} {
		if !strings.Contains(out, want) {
			t.Fatalf("a harness with no listing must still answer (%q missing):\n%s", want, out)
		}
	}
	if _, err := env.e.Models(context.Background(), "broken"); err == nil || !strings.Contains(err.Error(), "broken") {
		t.Fatalf("a listing command that fails is still an error: %v", err)
	}
	if _, err := env.e.Models(context.Background(), "ghost"); err == nil {
		t.Fatal("unknown participant")
	}
}

func TestModelReportKeepsTheListingUntouched(t *testing.T) {
	env := newTestEngine(t, nil)
	env.e.cfg.Participants["lister"] = config.Participant{Spec: &harness.Spec{Bin: "sh", ModelsArgs: []string{"-c", "printf 'm1\nm2'"}}}
	env.e.cfg.Participants["mute"] = config.Participant{Spec: &harness.Spec{Bin: "sh"}}
	env.e.cfg.Participants["pinned"] = config.Participant{Model: "p/m", Spec: &harness.Spec{Bin: "sh"}}

	report, err := env.e.ModelReport(context.Background(), "lister")
	if err != nil {
		t.Fatal(err)
	}
	if report.Participant != "lister" || report.Harness != "custom" || report.Listing != "m1\nm2" || report.Source == "" {
		t.Fatalf("the listing must be the harness output, untouched: %+v", report)
	}
	report, err = env.e.ModelReport(context.Background(), "mute")
	if err != nil {
		t.Fatal(err)
	}
	if report.Source != "" || report.Listing != "" {
		t.Fatalf("a harness with no listing must not invent one: %+v", report)
	}
	report, err = env.e.ModelReport(context.Background(), "pinned")
	if err != nil || report.Configured != "p/m" {
		t.Fatalf("%+v %v", report, err)
	}
}

func TestOnlyAReportedModelCountsAsHistory(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"first", "second", "third"}})
	env.fakes["claude"].reports = "claude-opus-5-5"
	ctx := context.Background()

	res, err := env.e.Send(ctx, SendRequest{To: "claude", Message: "no model pinned"})
	if err != nil {
		t.Fatal(err)
	}
	view, err := env.e.Read(ctx, res.Conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m := view.Messages[1]; m.Model != "claude-opus-5-5" || m.ModelSource != "reported" {
		t.Fatalf("a turn with no model pinned must record the harness's report: %+v", m)
	}

	if _, err := env.e.Send(ctx, SendRequest{To: "claude", Message: "one-off", Model: "claude-sonnet-5-5"}); err != nil {
		t.Fatal(err)
	}
	env.e.cfg.Participants["pinned"] = config.Participant{Harness: "claude", Model: "claude-opus-5-5-high"}
	if _, err := env.e.Send(ctx, SendRequest{To: "pinned", Message: "configured"}); err != nil {
		t.Fatal(err)
	}

	for _, p := range env.e.Participants(context.Background()) {
		if p["name"] != "claude" {
			continue
		}
		if p["last_reported"] != "claude-opus-5-5" {
			t.Fatalf("the override and the configured model must not become history: %+v", p)
		}
		if p["model"] != "" {
			t.Fatalf("claude pins no model: %+v", p)
		}
	}
}
