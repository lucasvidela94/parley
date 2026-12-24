package store

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func openTemp(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestSessions(t *testing.T) {
	s := openTemp(t)
	if _, ok, err := s.Session(context.Background(), "claude", "/x"); err != nil || ok {
		t.Fatalf("expected empty: %v %v", ok, err)
	}
	if err := s.SetSession(context.Background(), "claude", "/x", "abc"); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.Session(context.Background(), "claude", "/x")
	if err != nil || !ok || got != "abc" {
		t.Fatalf("%q %v %v", got, ok, err)
	}
	if err := s.SetSession(context.Background(), "claude", "/x", "def"); err != nil {
		t.Fatal(err)
	}
	got, _, _ = s.Session(context.Background(), "claude", "/x")
	if got != "def" {
		t.Fatalf("did not update: %q", got)
	}
	if err := s.ClearSession(context.Background(), "claude", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Session(context.Background(), "claude", "/x"); ok {
		t.Fatal("did not clear")
	}
}

func TestLastReportedModelIgnoresWhatWasAskedFor(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	c := Conversation{ID: NewID("cnv"), Topic: "t", Status: "open", CreatedAt: time.Now().UTC()}
	if err := s.CreateConversation(ctx, c); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err := s.LastReportedModel(ctx, "claude"); err != nil || ok {
		t.Fatalf("an empty transcript has no history: %v %v", ok, err)
	}
	for _, m := range []Message{
		{Author: "claude", Kind: "message", Model: "claude-opus-5-5", ModelSource: "configured", Body: "a"},
		{Author: "claude", Kind: "message", Model: "claude-sonnet-5-5", ModelSource: "override", Body: "b"},
		{Author: "claude", Kind: "message", Model: "claude-opus-5-5", ModelSource: "reported", Body: "c"},
		{Author: "claude", Kind: "message", Model: "claude-haiku-5-5", ModelSource: "override", Body: "d"},
		{Author: "claude", Kind: "message", Model: "declared-x", ModelSource: "declared", Body: "e"},
		{Author: "self", Kind: "message", Model: "caller-model", ModelSource: "declared", Body: "q"},
	} {
		m.ConversationID = c.ID
		if err := s.AddMessage(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	got, at, ok, err := s.LastReportedModel(ctx, "claude")
	if err != nil || !ok || got != "claude-opus-5-5" || at.IsZero() {
		t.Fatalf("only the reported turn counts, and the later override must not win: %q %v %v %v", got, at, ok, err)
	}
	if got, _, ok, err := s.LastReportedModel(ctx, "self"); err != nil || ok {
		t.Fatalf("a declared model is not a report: %q %v %v", got, ok, err)
	}
}

func TestSameSecondTimestampsKeepTheirOrder(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	c := Conversation{ID: NewID("cnv"), Topic: "t", Status: "open", CreatedAt: time.Now().UTC()}
	if err := s.CreateConversation(ctx, c); err != nil {
		t.Fatal(err)
	}
	// RFC3339Nano trims trailing zeros, so ".5Z" compares as text after
	// ".51Z": ordering by the string puts the earlier turn last.
	base := time.Date(2026, 11, 13, 4, 0, 0, 500_000_000, time.UTC)
	for i, at := range []time.Time{base, base.Add(10 * time.Millisecond)} {
		m := Message{
			ConversationID: c.ID, Author: "claude", Kind: "message", Body: fmt.Sprintf("m%d", i),
			Model: fmt.Sprintf("model-%d", i), ModelSource: "reported", CreatedAt: at,
		}
		if err := s.AddMessage(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	msgs, err := s.Messages(ctx, c.ID)
	if err != nil || len(msgs) != 2 || msgs[0].Body != "m0" || msgs[1].Body != "m1" {
		t.Fatalf("messages in the same second came back out of order: %+v %v", msgs, err)
	}
	got, _, ok, err := s.LastReportedModel(ctx, "claude")
	if err != nil || !ok || got != "model-1" {
		t.Fatalf("the later report must win: %q %v %v", got, ok, err)
	}
}

func TestStalenessComparesTimesNotStrings(t *testing.T) {
	early := time.Date(2026, 11, 13, 4, 0, 0, 500_000_000, time.UTC)
	late := early.Add(10 * time.Millisecond)
	for _, tc := range []struct {
		name            string
		seen, threshold time.Time
		live            bool
	}{
		{"seen after the threshold is live", late, early, true},
		{"seen before the threshold is stale", early, late, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openTemp(t)
			ctx := context.Background()
			if _, err := s.db.Exec(`INSERT INTO turn_locks(lock_key,holder,seen_at) VALUES('k','a',?)`, ts(tc.seen)); err != nil {
				t.Fatal(err)
			}
			got, err := s.AcquireLock(ctx, "k", "b", tc.threshold)
			if err != nil || got == tc.live {
				t.Fatalf("lock seen %s, threshold %s: taken=%v %v", ts(tc.seen), ts(tc.threshold), got, err)
			}

			if _, err := s.db.Exec(`INSERT INTO running_turns(id,conversation_id,participant,started_at,seen_at) VALUES('trn','cnv','claude',?,?)`, ts(tc.seen), ts(tc.seen)); err != nil {
				t.Fatal(err)
			}
			running, err := s.RunningTurns(ctx, "cnv", tc.threshold)
			if err != nil || (len(running) == 1) != tc.live {
				t.Fatalf("running turns: %+v %v", running, err)
			}
			cancelled, err := s.RequestCancel(ctx, "cnv", tc.threshold)
			if err != nil || (len(cancelled) == 1) != tc.live {
				t.Fatalf("cancel requested for: %+v %v", cancelled, err)
			}
		})
	}
}

func TestConversationRoundtrip(t *testing.T) {
	s := openTemp(t)
	now := time.Now().UTC()
	c := Conversation{ID: NewID("cnv"), Topic: "t", Status: "open", Dir: "/repo", CreatedAt: now, UpdatedAt: now}
	if err := s.CreateConversation(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if err := s.AddMessage(context.Background(), Message{ConversationID: c.ID, Author: "claude", Kind: "message", Body: "one"}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddMessage(context.Background(), Message{ConversationID: c.ID, Author: "opencode", Kind: "message", Body: "two"}); err != nil {
		t.Fatal(err)
	}
	msgs, err := s.Messages(context.Background(), c.ID)
	if err != nil || len(msgs) != 2 {
		t.Fatalf("%d %v", len(msgs), err)
	}
	if msgs[0].Body != "one" || msgs[1].Body != "two" {
		t.Fatalf("orden: %+v", msgs)
	}
	if err := s.SetStatus(context.Background(), c.ID, "closed"); err != nil {
		t.Fatal(err)
	}
	back, err := s.Conversation(context.Background(), c.ID)
	if err != nil || back.Status != "closed" {
		t.Fatalf("%+v %v", back, err)
	}
	list, err := s.ListConversations(context.Background(), "/repo", 10)
	if err != nil || len(list) != 1 || list[0].ID != c.ID {
		t.Fatalf("%+v %v", list, err)
	}
}

func TestMessageKeepsItsUsage(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	now := time.Now().UTC()
	c := Conversation{ID: NewID("cnv"), Topic: "t", Status: "open", CreatedAt: now, UpdatedAt: now}
	if err := s.CreateConversation(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err := s.AddMessage(ctx, Message{ConversationID: c.ID, Author: "a", Kind: "message", Body: "x", InputTokens: 120, OutputTokens: 7, CostUSD: 0.01}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddMessage(ctx, Message{ConversationID: c.ID, Author: "b", Kind: "message", Body: "y"}); err != nil {
		t.Fatal(err)
	}
	msgs, err := s.Messages(ctx, c.ID)
	if err != nil || len(msgs) != 2 {
		t.Fatalf("%d %v", len(msgs), err)
	}
	if msgs[0].InputTokens != 120 || msgs[0].OutputTokens != 7 || msgs[0].CostUSD != 0.01 {
		t.Fatalf("usage lost on the way: %+v", msgs[0])
	}
	if msgs[1].InputTokens != 0 || msgs[1].OutputTokens != 0 {
		t.Fatalf("a message with no usage must stay at zero: %+v", msgs[1])
	}
}

func TestStoreFilesArePrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permissions")
	}
	dir := filepath.Join(t.TempDir(), "state")
	path := filepath.Join(dir, "p.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("db mode = %v %v", info.Mode().Perm(), err)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode = %v %v", info.Mode().Perm(), err)
	}
}

func TestOpenLeavesAnExistingParentDirectoryModeAlone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permissions")
	}
	dir := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := Open(filepath.Join(dir, "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("existing directory changed mode: %v %v", info.Mode().Perm(), err)
	}
	ctx := context.Background()
	c := Conversation{ID: NewID("cnv"), Topic: "t", Status: "open", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if err := s.CreateConversation(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err := s.AddMessage(ctx, Message{ConversationID: c.ID, Author: "a", Kind: "message", Body: "x"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"p.db", "p.db-wal", "p.db-shm"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode: %v %v", name, info, err)
		}
	}
	_ = s.Close()
}

func TestRolesRoundtrip(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	c := Conversation{ID: NewID("cnv"), Topic: "t", Status: "open", CreatedAt: time.Now().UTC()}
	if err := s.CreateConversation(ctx, c); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"question", "reply", ""} {
		if err := s.AddMessage(ctx, Message{ConversationID: c.ID, Author: "a", Role: role, Kind: "message", Body: role}); err != nil {
			t.Fatal(err)
		}
	}
	msgs, err := s.Messages(ctx, c.ID)
	if err != nil || len(msgs) != 3 {
		t.Fatalf("%+v %v", msgs, err)
	}
	for i, want := range []string{"question", "reply", ""} {
		if msgs[i].Role != want {
			t.Fatalf("message %d role = %q, want %q", i, msgs[i].Role, want)
		}
	}
}

func TestOpenBackfillsRolesInAnOlderStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
CREATE TABLE conversations (id TEXT PRIMARY KEY, topic TEXT NOT NULL, context TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL, dir TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE messages (id TEXT PRIMARY KEY, conversation_id TEXT NOT NULL, author TEXT NOT NULL, kind TEXT NOT NULL,
  body TEXT NOT NULL, cost_usd REAL NOT NULL DEFAULT 0, created_at TEXT NOT NULL, model TEXT NOT NULL DEFAULT '',
  model_source TEXT NOT NULL DEFAULT '', input_tokens INTEGER NOT NULL DEFAULT 0, output_tokens INTEGER NOT NULL DEFAULT 0,
  cache_read_tokens INTEGER NOT NULL DEFAULT 0, cache_write_tokens INTEGER NOT NULL DEFAULT 0);
INSERT INTO conversations VALUES ('cnv_1','t','','open','/r','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z');
INSERT INTO conversations VALUES ('cnv_2','t','','open','/r','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z');
INSERT INTO messages(id,conversation_id,author,kind,body,cost_usd,created_at,model,model_source) VALUES
 ('m1','cnv_1','opencode','message','declared question',0,'2026-01-01T00:00:01Z','m','declared'),
 ('m2','cnv_1','claude','message','costly reply',0.5,'2026-01-01T00:00:02Z','', ''),
 ('m3','cnv_1','opencode','message','plain question',0,'2026-01-01T00:00:03Z','', ''),
 ('m4','cnv_1','claude','error','failed reply',0,'2026-01-01T00:00:04Z','', ''),
 ('m5','cnv_1','opencode','note','a note',0,'2026-01-01T00:00:05Z','', ''),
 ('m6','cnv_2','claude','message','solo',0,'2026-01-01T00:00:06Z','', '');`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	want := map[string]string{
		"m1": "question", "m2": "reply", "m3": "question", "m4": "reply", "m5": "", "m6": "",
	}
	msgs, err := s.Messages(context.Background(), "cnv_1")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if m.Role != want[m.ID] {
			t.Fatalf("%s role = %q, want %q", m.ID, m.Role, want[m.ID])
		}
	}
	msgs, err = s.Messages(context.Background(), "cnv_2")
	if err != nil || len(msgs) != 1 || msgs[0].Role != "" {
		t.Fatalf("single-author conversation must stay unknown: %+v %v", msgs, err)
	}
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 2 {
		t.Fatalf("role migration must record completion: version=%d err=%v", version, err)
	}
}

func TestInterruptedRoleMigrationCompletesOnReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "interrupted.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
CREATE TABLE conversations (id TEXT PRIMARY KEY, topic TEXT NOT NULL, context TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL, dir TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE messages (id TEXT PRIMARY KEY, conversation_id TEXT NOT NULL, author TEXT NOT NULL, role TEXT NOT NULL DEFAULT '',
  kind TEXT NOT NULL, body TEXT NOT NULL, cost_usd REAL NOT NULL DEFAULT 0, created_at TEXT NOT NULL, model TEXT NOT NULL DEFAULT '',
  model_source TEXT NOT NULL DEFAULT '', input_tokens INTEGER NOT NULL DEFAULT 0, output_tokens INTEGER NOT NULL DEFAULT 0,
  cache_read_tokens INTEGER NOT NULL DEFAULT 0, cache_write_tokens INTEGER NOT NULL DEFAULT 0);
INSERT INTO conversations VALUES ('cnv_old','t','','open','/r','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z');
INSERT INTO messages(id,conversation_id,author,role,kind,body,cost_usd,created_at,model,model_source)
 VALUES ('m_reply','cnv_old','claude','','message','paid',0.5,'2026-01-01T00:00:00Z','', '');`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	msgs, err := s.Messages(context.Background(), "cnv_old")
	if err != nil || len(msgs) != 1 || msgs[0].Role != "reply" {
		t.Fatalf("existing role column skipped the backfill: %+v %v", msgs, err)
	}
}

func TestOpenMigratesAnOlderStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	// The schema as the first release wrote it.
	if _, err := db.Exec(`
CREATE TABLE conversations (id TEXT PRIMARY KEY, topic TEXT NOT NULL, context TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL, dir TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE messages (id TEXT PRIMARY KEY, conversation_id TEXT NOT NULL, author TEXT NOT NULL, kind TEXT NOT NULL,
  body TEXT NOT NULL, cost_usd REAL NOT NULL DEFAULT 0, created_at TEXT NOT NULL);
INSERT INTO conversations VALUES ('cnv_old','t','','open','/r','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z');
INSERT INTO messages VALUES ('msg_old','cnv_old','self','message','hi',0,'2026-01-01T00:00:00Z');`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	ctx := context.Background()
	if ok, err := s.SpendTurn(ctx, "cnv_old"); err != nil || !ok {
		t.Fatalf("spend: %v %v", ok, err)
	}
	c, err := s.Conversation(ctx, "cnv_old")
	if err != nil || c.Turns != 1 || c.MaxTurns != 0 {
		t.Fatalf("%+v %v", c, err)
	}
	msgs, err := s.Messages(ctx, "cnv_old")
	if err != nil || len(msgs) != 1 || msgs[0].Body != "hi" {
		t.Fatalf("%+v %v", msgs, err)
	}
	// The columns added later must be writable on a store the first release made.
	if err := s.AddMessage(ctx, Message{ConversationID: "cnv_old", Author: "x", Kind: "message", Body: "new", InputTokens: 3, OutputTokens: 4}); err != nil {
		t.Fatalf("an older store must accept usage after migrating: %v", err)
	}
}

func TestTurnCostTakesTheDifferenceFromTheSessionTotal(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	cases := []struct {
		session     string
		total, want float64
		resumed     bool
	}{
		{"ses_1", 0.25, 0.25, false},
		{"ses_1", 0.40, 0.15, true},
		{"ses_2", 0.10, 0.10, false},
		{"ses_1", 0.05, 0.05, true},
		{"ses_3", 15.096, 0, true},
		{"ses_3", 15.24, 0.144, true},
		{"ses_4", 3.0, 3.0, false},
	}
	for _, c := range cases {
		got, err := s.TurnCost(ctx, c.session, c.total, c.resumed)
		if err != nil || math.Abs(got-c.want) > 1e-9 {
			t.Fatalf("%s total %v resumed=%v: got %v, want %v (%v)", c.session, c.total, c.resumed, got, c.want, err)
		}
	}
}

func TestSpendTurnStopsAtTheLimit(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	now := time.Now().UTC()
	c := Conversation{ID: NewID("cnv"), Topic: "t", Status: "open", MaxTurns: 1, CreatedAt: now, UpdatedAt: now}
	if err := s.CreateConversation(ctx, c); err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, false, false} {
		if ok, err := s.SpendTurn(ctx, c.ID); err != nil || ok != want {
			t.Fatalf("spend %d: %v %v", i, ok, err)
		}
	}
	if back, _ := s.Conversation(ctx, c.ID); back.Turns != 1 {
		t.Fatalf("a refused turn was counted: %d", back.Turns)
	}
}

func TestRequestCancelReportsATurnThatEndsOnceFlagged(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	first, err := s.StartTurn(ctx, "cnv_1", "claude")
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.StartTurn(ctx, "cnv_1", "codex")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE TRIGGER ends_when_flagged AFTER UPDATE OF cancel ON running_turns WHEN NEW.cancel=1 BEGIN
	   DELETE FROM running_turns WHERE id=NEW.id;
	 END`); err != nil {
		t.Fatal(err)
	}
	// Inserted first, started later: RETURNING emits rows in arbitrary order, so
	// the reported order must come from started_at and not from insertion.
	if _, err := s.db.Exec(`UPDATE running_turns SET started_at=? WHERE id=?`, ts(time.Now().Add(time.Hour)), first); err != nil {
		t.Fatal(err)
	}
	got, err := s.RequestCancel(ctx, "cnv_1", time.Now().Add(-time.Hour))
	if err != nil || len(got) != 2 || got[0].ID != second || got[1].ID != first || got[0].Participant != "codex" || got[0].StartedAt.IsZero() {
		t.Fatalf("a turn that ends as soon as it is flagged was still cancelled, or came back out of start order: %+v %v", got, err)
	}
}

func TestRequestCancelDropsTurnsOfDeadProcesses(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	live, err := s.StartTurn(ctx, "cnv_1", "claude")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.RequestCancel(ctx, "cnv_1", time.Now().Add(-time.Hour)); err != nil || len(got) != 1 || got[0].ID != live {
		t.Fatalf("live turn: %+v %v", got, err)
	}
	if stop, err := s.TurnCancelled(ctx, live); err != nil || !stop {
		t.Fatalf("flag not seen: %v %v", stop, err)
	}
	// Nobody polls a turn whose process died, so its heartbeat is old.
	if got, err := s.RequestCancel(ctx, "cnv_1", time.Now().Add(time.Hour)); err != nil || len(got) != 0 {
		t.Fatalf("a dead turn was reported as running: %+v %v", got, err)
	}
}

func TestTurnLockIsExclusiveAndExpires(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	fresh, dead := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)

	if ok, err := s.AcquireLock(ctx, "claude\x00/x", "a", fresh); err != nil || !ok {
		t.Fatalf("a free lock must be granted: %v %v", ok, err)
	}
	if ok, _ := s.AcquireLock(ctx, "claude\x00/x", "b", fresh); ok {
		t.Fatal("a held lock must be refused while its holder is alive")
	}
	if ok, _ := s.AcquireLock(ctx, "claude\x00/y", "b", fresh); !ok {
		t.Fatal("another key is independent")
	}
	// Nobody refreshed it: the holder's process died.
	if ok, _ := s.AcquireLock(ctx, "claude\x00/x", "b", dead); !ok {
		t.Fatal("a lock whose heartbeat is older than the threshold must be taken over")
	}

	// The old holder must not release or refresh what is no longer its own.
	if err := s.ReleaseLock(ctx, "claude\x00/x", "a"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.AcquireLock(ctx, "claude\x00/x", "c", fresh); ok {
		t.Fatal("a stale holder's release dropped the new holder's lock")
	}
	if err := s.ReleaseLock(ctx, "claude\x00/x", "b"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.AcquireLock(ctx, "claude\x00/x", "c", fresh); !ok {
		t.Fatal("a released lock is free")
	}
}

func TestRefreshKeepsALockAlive(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	if ok, _ := s.AcquireLock(ctx, "k", "a", time.Now().Add(-time.Hour)); !ok {
		t.Fatal("acquire")
	}
	age := func() {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, `UPDATE turn_locks SET seen_at=?`, ts(time.Now().Add(-time.Hour))); err != nil {
			t.Fatal(err)
		}
	}
	live := time.Now().Add(-time.Minute) // a heartbeat older than this is a dead holder

	age()
	if err := s.RefreshLock(ctx, "k", "someone-else"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.AcquireLock(ctx, "k", "b", live); !ok {
		t.Fatal("only the holder's refresh counts: a stranger must not keep the lock alive")
	}

	if ok, _ := s.AcquireLock(ctx, "k", "a", time.Now().Add(time.Hour)); !ok {
		t.Fatal("reacquire")
	}
	age()
	if err := s.RefreshLock(ctx, "k", "a"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.AcquireLock(ctx, "k", "b", live); ok {
		t.Fatal("the holder's refresh must keep the lock alive")
	}
}

func TestUnknownConversation(t *testing.T) {
	s := openTemp(t)
	if _, err := s.Conversation(context.Background(), "cnv_nope"); err == nil {
		t.Fatal("expected error")
	}
}
