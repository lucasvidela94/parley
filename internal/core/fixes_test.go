package core

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lucasvidela94/parley/internal/config"
	"github.com/lucasvidela94/parley/internal/store"
)

func TestConversationScopeStartsFreshAndResumesWithinTheConversation(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"a", "b", "c", "d"}})
	f := env.fakes["claude"]
	ctx := context.Background()
	first, err := env.e.Open(ctx, "first", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	second, err := env.e.Open(ctx, "second", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	for i, msg := range []string{"FIRST-SECRET", "FIRST-SECRET", "SECOND-Q"} {
		id := first.Conversation.ID
		if i == 2 {
			id = second.Conversation.ID
		}
		if _, err := env.e.Send(ctx, SendRequest{ConversationID: id, To: "claude", Message: msg}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := env.e.Send(ctx, SendRequest{To: "claude", Message: "ephemeral"}); err != nil {
		t.Fatal(err)
	}
	if f.started != 3 || f.cont != 1 {
		t.Fatalf("each conversation must start its own session and resume only itself: started=%d cont=%d", f.started, f.cont)
	}
	if strings.Contains(f.prompts[2], "FIRST-SECRET") {
		t.Fatalf("a second conversation inherited the first one's history:\n%s", f.prompts[2])
	}
}

func TestDirectoryScopeKeepsSessionAcrossConversations(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"a", "b"}})
	env.e.cfg.Participants["claude"] = config.Participant{Harness: "claude", SessionScope: "directory"}
	f := env.fakes["claude"]
	ctx := context.Background()
	for _, topic := range []string{"one", "two"} {
		view, err := env.e.Open(ctx, topic, "", 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.e.Send(ctx, SendRequest{ConversationID: view.Conversation.ID, To: "claude", Message: "q"}); err != nil {
			t.Fatal(err)
		}
	}
	if f.started != 1 || f.cont != 1 {
		t.Fatalf("directory scope must keep the legacy shared session: started=%d cont=%d", f.started, f.cont)
	}
	if sid, _, _ := env.e.st.Session(ctx, "claude", mustAbs(t)); sid == "" {
		t.Fatal("directory scope must keep the legacy session key")
	}
}

func mustAbs(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestWriteTurnsInDifferentConversationsDoNotOverlap(t *testing.T) {
	env := gated(t, "GATE", "second reply")
	env.e.cfg.Participants["claude"] = config.Participant{Harness: "claude", Permission: "write"}
	f := env.fakes["claude"]
	ctx := context.Background()
	a, _ := env.e.Open(ctx, "a", "", 0)
	b, _ := env.e.Open(ctx, "b", "", 0)
	first := make(chan error, 1)
	go func() {
		_, err := env.e.Send(ctx, SendRequest{ConversationID: a.Conversation.ID, To: "claude", Message: "WRITE-1", Write: true})
		first <- err
	}()
	<-f.entered
	second := make(chan error, 1)
	go func() {
		_, err := env.e.Send(ctx, SendRequest{ConversationID: b.Conversation.ID, To: "claude", Message: "WRITE-2", Write: true})
		second <- err
	}()
	waitRunning(t, env.e, b.Conversation.ID, 1)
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
		t.Fatalf("%d write turns ran at once in the same participant directory", f.maxActive)
	}
}

func TestNestedParticipantNameBeatsTheRegistrationIdentity(t *testing.T) {
	t.Setenv("PARLEY_DEPTH", "1")
	t.Setenv("PARLEY_IDENTITY", "opencode")
	t.Setenv("PARLEY_PARTICIPANT", "opus-parley")
	cfg := config.Default()
	st, err := store.Open(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	e := NewWith(cfg, st, nil)
	t.Cleanup(func() { _ = e.Shutdown() })
	if got := e.Identity(); got != "opus-parley" {
		t.Fatalf("nested parley must use the participant name it was given, got %q", got)
	}
}

func TestChildEnvCarriesTheParticipantName(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"ok"}})
	if _, err := env.e.Send(context.Background(), SendRequest{To: "claude", Message: "q"}); err != nil {
		t.Fatal(err)
	}
	got, ok := lastEnv(env.fakes["claude"].lastOpts().Env, "PARLEY_PARTICIPANT")
	if !ok || got != "claude" {
		t.Fatalf("PARLEY_PARTICIPANT = %q (%v), want claude", got, ok)
	}
}

func TestPromptTooLargeForArgvIsRejectedBeforeSpendingATurn(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"opencode": {"ok"}})
	ctx := context.Background()
	view, err := env.e.Open(ctx, "big", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = env.e.Send(ctx, SendRequest{ConversationID: view.Conversation.ID, To: "opencode", Message: strings.Repeat("x", 130<<10)})
	if err == nil || !strings.Contains(err.Error(), "argument") {
		t.Fatalf("expected a prompt-size error, got %v", err)
	}
	back, err := env.e.Read(ctx, view.Conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if back.Conversation.Turns != 0 || len(back.Messages) != 0 || env.fakes["opencode"].calls != 0 {
		t.Fatalf("a refused prompt spent a turn: turns=%d msgs=%d calls=%d", back.Conversation.Turns, len(back.Messages), env.fakes["opencode"].calls)
	}
}

func TestQuestionsAndRepliesCarryTheirRole(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"answer"}})
	ctx := context.Background()
	res, err := env.e.Send(ctx, SendRequest{To: "claude", Message: "q"})
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := env.e.st.Messages(ctx, res.Conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Role != "question" || msgs[1].Role != "reply" {
		t.Fatalf("roles: %+v", msgs)
	}
	if md := res.Reply.Body; !strings.Contains(md, "answer") {
		t.Fatal(md)
	}
	view, _ := env.e.Read(ctx, res.Conversation.ID)
	if !strings.Contains(view.Markdown(), "(asking)") {
		t.Fatalf("the transcript must mark who asked:\n%s", view.Markdown())
	}
}

func TestPromptSizeIsCheckedAgainAfterWaitingForTheLock(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"opencode": {"GATE", "SHOULD-NOT-RUN"}})
	env.e.pollEvery = 20 * time.Millisecond
	f := env.fakes["opencode"]
	f.gate = make(chan struct{})
	f.entered = make(chan struct{}, 4)
	f.gateReply = strings.Repeat("y", 30000)
	ctx := context.Background()
	view, err := env.e.Open(ctx, "grow", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	first := make(chan error, 1)
	go func() {
		_, err := env.e.Send(ctx, SendRequest{ConversationID: view.Conversation.ID, To: "opencode", Message: "q1"})
		first <- err
	}()
	<-f.entered
	second := make(chan error, 1)
	go func() {
		_, err := env.e.Send(ctx, SendRequest{ConversationID: view.Conversation.ID, To: "opencode", Message: strings.Repeat("x", 120<<10)})
		second <- err
	}()
	waitRunning(t, env.e, view.Conversation.ID, 2)
	for range 500 {
		runtime.Gosched()
	}
	close(f.gate)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := <-second; err == nil || !strings.Contains(err.Error(), "argument") {
		t.Fatalf("the post-wait prompt check did not reject the grown prompt: %v", err)
	}
	if f.calls != 1 {
		t.Fatalf("the second turn reached the harness: calls=%d", f.calls)
	}
}

func TestFailedTurnIsRecordedAsAReply(t *testing.T) {
	env := newTestEngine(t, map[string][]string{"claude": {"ERR:boom"}})
	ctx := context.Background()
	res, err := env.e.Send(ctx, SendRequest{To: "claude", Message: "q"})
	if err == nil {
		t.Fatal("expected the turn to fail")
	}
	msgs, err := env.e.st.Messages(ctx, res.Conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Role != "question" || msgs[1].Role != "reply" || msgs[1].Kind != "error" {
		t.Fatalf("failed turn roles: %+v", msgs)
	}
}

func TestGuardDoesNotWriteIntoTheSharedChainBackingArray(t *testing.T) {
	env := newTestEngine(t, nil)
	env.e.chain = make([]string, 3, 10)
	copy(env.e.chain, []string{"a", "b", "c"})
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := env.e.guard(env.e.cfg, "a"); err == nil || !strings.Contains(err.Error(), "a -> b -> c -> a") {
				t.Errorf("guard error: %v", err)
			}
		}()
	}
	wg.Wait()
	if len(env.e.chain) != 3 || strings.Join(env.e.chain, ",") != "a,b,c" {
		t.Fatalf("chain mutated: %v", env.e.chain)
	}
}

func TestListDefaultsToTheCurrentDirectory(t *testing.T) {
	env := newTestEngine(t, nil)
	ctx := context.Background()
	if _, err := env.e.Open(ctx, "here", "", 0); err != nil {
		t.Fatal(err)
	}
	if err := env.e.st.CreateConversation(ctx, store.Conversation{ID: store.NewID("cnv"), Topic: "elsewhere", Status: "open", Dir: "/elsewhere", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	list, err := env.e.List(ctx, "", 10)
	if err != nil || len(list) != 1 || list[0].Topic != "here" {
		t.Fatalf("cwd list: %+v %v", list, err)
	}
	all, err := env.e.ListAll(ctx, 10)
	if err != nil || len(all) != 2 {
		t.Fatalf("all list: %+v %v", all, err)
	}
	t.Chdir(t.TempDir())
	list, err = env.e.List(ctx, "", 10)
	if err != nil || len(list) != 0 {
		t.Fatalf("another directory leaked conversations: %+v %v", list, err)
	}
}

func TestParticipantsShowTheReadOnlyScope(t *testing.T) {
	env := newTestEngine(t, nil)
	for _, p := range env.e.Participants(context.Background()) {
		if p["name"] == "claude" && !strings.Contains(p["permission"], "no edit, shell or MCP tools") {
			t.Fatalf("read-only permission must state what the flag covers: %q", p["permission"])
		}
	}
}
