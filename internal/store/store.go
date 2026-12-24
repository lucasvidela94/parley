package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Conversation struct {
	ID        string    `json:"id"`
	Topic     string    `json:"topic"`
	Context   string    `json:"context,omitempty"`
	Status    string    `json:"status"` // open | closed
	Dir       string    `json:"dir,omitempty"`
	MaxTurns  int       `json:"max_turns,omitempty"` // 0 = no limit
	Turns     int       `json:"turns"`               // turns spent, failed ones included
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Message struct {
	ID             string  `json:"id"`
	ConversationID string  `json:"conversation_id"`
	Author         string  `json:"author"`
	Role           string  `json:"role,omitempty"`
	Kind           string  `json:"kind"`                   // message | note | error
	Model          string  `json:"model,omitempty"`        // configured, per-call, or reported: see ModelSource
	ModelSource    string  `json:"model_source,omitempty"` // configured | override | reported | declared | "" (declared: the author named it, not the harness)
	Body           string  `json:"body"`
	CostUSD        float64 `json:"cost_usd,omitempty"`
	// Tokens exactly as the harness reported them; 0 means it said nothing.
	// Harnesses count cache tokens differently, so they do not add up across
	// participants.
	InputTokens  int `json:"input_tokens,omitempty"`
	OutputTokens int `json:"output_tokens,omitempty"`
	// CacheReadTokens and CacheWriteTokens are what the harness reported for
	// prompt caching, apart from input and output because they are priced
	// differently and only some harnesses report them.
	CacheReadTokens  int       `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int       `json:"cache_write_tokens,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
}

// RunningTurn is a harness call in progress, recorded so another process can
// ask for it to stop.
type RunningTurn struct {
	ID             string    `json:"id"`
	ConversationID string    `json:"conversation_id"`
	Participant    string    `json:"participant"`
	StartedAt      time.Time `json:"started_at"`
}

type Store struct{ db *sql.DB }

func isDefaultStoreDir(dir string) bool {
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Clean(dir) == filepath.Join(base, "parley")
}

func Open(path string) (*Store, error) {
	dir := filepath.Dir(path)
	_, statErr := os.Stat(dir)
	created := os.IsNotExist(statErr)
	if statErr != nil && !created {
		return nil, statErr
	}
	if created {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	if created || isDefaultStoreDir(dir) {
		if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // the private state directory must be traversable/owned only by the user
			return nil, err
		}
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil { //nolint:gosec // transcripts are private even when the parent directory is shared
		return nil, err
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	s := &Store{db: db}
	if err := s.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	for _, name := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Chmod(name, 0o600); err != nil && !os.IsNotExist(err) { //nolint:gosec // SQLite side files can hold recent transcript text
			return nil, err
		}
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS sessions (
  participant TEXT NOT NULL,
  dir         TEXT NOT NULL,
  session_id  TEXT NOT NULL,
  updated_at  TEXT NOT NULL,
  PRIMARY KEY (participant, dir)
);
CREATE TABLE IF NOT EXISTS conversations (
  id         TEXT PRIMARY KEY,
  topic      TEXT NOT NULL,
  context    TEXT NOT NULL DEFAULT '',
  status     TEXT NOT NULL,
  dir        TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS messages (
  id              TEXT PRIMARY KEY,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  author          TEXT NOT NULL,
  role            TEXT NOT NULL DEFAULT '',
  kind            TEXT NOT NULL,
  body            TEXT NOT NULL,
  cost_usd        REAL NOT NULL DEFAULT 0,
  created_at      TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS messages_conversation ON messages(conversation_id, created_at);
CREATE TABLE IF NOT EXISTS turn_locks (
  lock_key TEXT PRIMARY KEY,
  holder   TEXT NOT NULL,
  seen_at  TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS running_turns (
  id              TEXT PRIMARY KEY,
  conversation_id TEXT NOT NULL,
  participant     TEXT NOT NULL,
  cancel          INTEGER NOT NULL DEFAULT 0,
  started_at      TEXT NOT NULL,
  seen_at         TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS session_costs (
  session_id TEXT PRIMARY KEY,
  cost_usd   REAL NOT NULL DEFAULT 0
);`)
	if err != nil {
		return err
	}
	// Columns added after the first release; CREATE TABLE IF NOT EXISTS does
	// not touch a table that already exists.
	for _, c := range []struct{ table, column, decl string }{
		{"conversations", "max_turns", "INTEGER NOT NULL DEFAULT 0"},
		{"conversations", "turns", "INTEGER NOT NULL DEFAULT 0"},
		{"messages", "model", "TEXT NOT NULL DEFAULT ''"},
		{"messages", "model_source", "TEXT NOT NULL DEFAULT ''"},
		{"messages", "input_tokens", "INTEGER NOT NULL DEFAULT 0"},
		{"messages", "output_tokens", "INTEGER NOT NULL DEFAULT 0"},
		{"messages", "cache_read_tokens", "INTEGER NOT NULL DEFAULT 0"},
		{"messages", "cache_write_tokens", "INTEGER NOT NULL DEFAULT 0"},
	} {
		if _, err := s.addColumn(ctx, c.table, c.column, c.decl); err != nil {
			return err
		}
	}
	return s.migrateRoles(ctx)
}

func (s *Store) migrateRoles(ctx context.Context) error {
	var version int
	if err := s.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version >= 2 {
		return nil
	}
	if _, err := s.addColumn(ctx, "messages", "role", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, q := range []string{
		`UPDATE messages SET role='reply' WHERE role='' AND (
			kind='error' OR cost_usd>0 OR input_tokens>0 OR output_tokens>0
			OR cache_read_tokens>0 OR cache_write_tokens>0
			OR model_source IN ('configured','override','reported'))`,
		`UPDATE messages SET role='question' WHERE role='' AND model_source='declared'`,
		`UPDATE messages SET role='question' WHERE role='' AND kind='message'
			AND author = (SELECT m2.author FROM messages m2
				WHERE m2.conversation_id = messages.conversation_id
				ORDER BY julianday(m2.created_at), m2.rowid LIMIT 1)
			AND (SELECT COUNT(DISTINCT m3.author) FROM messages m3
				WHERE m3.conversation_id = messages.conversation_id) >= 2`,
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `PRAGMA user_version = 2`); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) addColumn(ctx context.Context, table, column, decl string) (bool, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info(?) WHERE name=?`, table, column).Scan(&n); err != nil {
		return false, err
	}
	if n > 0 {
		return false, nil
	}
	// table, column and decl are constants from migrate, never input.
	_, err := s.db.ExecContext(ctx, `ALTER TABLE `+table+` ADD COLUMN `+column+` `+decl)
	if err != nil && strings.Contains(err.Error(), "duplicate column name") {
		return false, nil // another process opening the same store migrated it first
	}
	return err == nil, err
}

func (s *Store) Session(ctx context.Context, participant, dir string) (string, bool, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT session_id FROM sessions WHERE participant=? AND dir=?`, participant, dir).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return id, err == nil, err
}

func (s *Store) SetSession(ctx context.Context, participant, dir, id string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions(participant, dir, session_id, updated_at) VALUES(?,?,?,?)
ON CONFLICT(participant, dir) DO UPDATE SET session_id=excluded.session_id, updated_at=excluded.updated_at`,
		participant, dir, id, now())
	return err
}

func (s *Store) ClearSession(ctx context.Context, participant, dir string) error {
	if dir == "" {
		// A participant's sessions under a model override are keyed
		// "<participant>\x1f<model>" and go with it.
		_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE participant=?1 OR substr(participant,1,length(?1)+1)=?1||char(31)`, participant)
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE (participant=?1 OR substr(participant,1,length(?1)+1)=?1||char(31)) AND dir=?2`, participant, dir)
	return err
}

// TurnCost takes the total a harness reports for a session and returns what
// this turn added, remembering the total for the next one. A session that
// predates the first total has no baseline, so the turn's share is unknown.
func (s *Store) TurnCost(ctx context.Context, sessionID string, total float64, resumed bool) (float64, error) {
	var prev float64
	err := s.db.QueryRowContext(ctx, `SELECT cost_usd FROM session_costs WHERE session_id=?`, sessionID).Scan(&prev)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	delta := total
	switch {
	case err == nil && total >= prev:
		delta = total - prev
	case err == nil:
		delta = total
	case resumed:
		delta = 0
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO session_costs(session_id,cost_usd) VALUES(?,?)
ON CONFLICT(session_id) DO UPDATE SET cost_usd=excluded.cost_usd`, sessionID, total)
	return delta, err
}

func (s *Store) CreateConversation(ctx context.Context, c Conversation) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO conversations(id,topic,context,status,dir,max_turns,created_at,updated_at)
VALUES(?,?,?,?,?,?,?,?)`, c.ID, c.Topic, c.Context, c.Status, c.Dir, c.MaxTurns, ts(c.CreatedAt), ts(c.UpdatedAt))
	return err
}

func (s *Store) Conversation(ctx context.Context, id string) (Conversation, error) {
	var c Conversation
	var created, updated string
	err := s.db.QueryRowContext(ctx, `SELECT id,topic,context,status,dir,max_turns,turns,created_at,updated_at FROM conversations WHERE id=?`, id).
		Scan(&c.ID, &c.Topic, &c.Context, &c.Status, &c.Dir, &c.MaxTurns, &c.Turns, &created, &updated)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return c, fmt.Errorf("conversation not found: %s", id)
		}
		return c, err
	}
	c.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	c.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
	return c, nil
}

func (s *Store) AddMessage(ctx context.Context, m Message) error {
	if m.ID == "" {
		m.ID = NewID("msg")
	}
	if m.CreatedAt.IsZero() {
		m.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO messages(id,conversation_id,author,role,kind,model,model_source,body,cost_usd,input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		m.ID, m.ConversationID, m.Author, m.Role, m.Kind, m.Model, m.ModelSource, m.Body, m.CostUSD, m.InputTokens, m.OutputTokens, m.CacheReadTokens, m.CacheWriteTokens, ts(m.CreatedAt))
	if err == nil {
		_, _ = s.db.ExecContext(ctx, `UPDATE conversations SET updated_at=? WHERE id=?`, ts(time.Now().UTC()), m.ConversationID)
	}
	return err
}

func (s *Store) Messages(ctx context.Context, conversationID string) ([]Message, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,conversation_id,author,role,kind,model,model_source,body,cost_usd,input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,created_at FROM messages WHERE conversation_id=? ORDER BY julianday(created_at), rowid`, conversationID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Message
	for rows.Next() {
		var m Message
		var created string
		if err := rows.Scan(&m.ID, &m.ConversationID, &m.Author, &m.Role, &m.Kind, &m.Model, &m.ModelSource, &m.Body, &m.CostUSD, &m.InputTokens, &m.OutputTokens, &m.CacheReadTokens, &m.CacheWriteTokens, &created); err != nil {
			return nil, err
		}
		m.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		out = append(out, m)
	}
	return out, rows.Err()
}

// LastReportedModel is the last model a harness named for a turn that pinned no
// model. Only model_source "reported" counts: the other sources echo what the
// caller asked for, not what ran, so they cannot answer "what would run now".
func (s *Store) LastReportedModel(ctx context.Context, author string) (model string, at time.Time, ok bool, err error) {
	var created string
	err = s.db.QueryRowContext(ctx, `SELECT model, created_at FROM messages
WHERE author=? AND model_source='reported' AND model<>''
ORDER BY julianday(created_at) DESC, rowid DESC LIMIT 1`, author).Scan(&model, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return "", time.Time{}, false, nil
	}
	if err != nil {
		return "", time.Time{}, false, err
	}
	at, _ = time.Parse(time.RFC3339Nano, created)
	return model, at, true, nil
}

func (s *Store) SetStatus(ctx context.Context, id, status string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE conversations SET status=?, updated_at=? WHERE id=?`, status, now(), id)
	return err
}

// SpendTurn counts one turn against the conversation's limit. It reports false,
// and counts nothing, when the limit is already reached. The check and the
// increment are one statement, so two concurrent sends cannot both slip past.
func (s *Store) SpendTurn(ctx context.Context, id string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE conversations SET turns=turns+1, updated_at=?
WHERE id=? AND (max_turns=0 OR turns<max_turns)`, now(), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// AcquireLock takes the lock for key if nobody holds it, or if its holder has
// not refreshed it since staleBefore (the process died). The check and the
// write are one statement, so two processes cannot both get it.
func (s *Store) AcquireLock(ctx context.Context, key, holder string, staleBefore time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO turn_locks(lock_key,holder,seen_at) VALUES(?1,?2,?3)
ON CONFLICT(lock_key) DO UPDATE SET holder=excluded.holder, seen_at=excluded.seen_at
WHERE julianday(turn_locks.seen_at) < julianday(?4)`, key, holder, now(), ts(staleBefore))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// RefreshLock is the holder's heartbeat. It does nothing for anyone else, so a
// holder that lost the lock to a takeover cannot keep the new one alive.
func (s *Store) RefreshLock(ctx context.Context, key, holder string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE turn_locks SET seen_at=? WHERE lock_key=? AND holder=?`, now(), key, holder)
	return err
}

// ReleaseLock frees the lock only if holder still owns it.
func (s *Store) ReleaseLock(ctx context.Context, key, holder string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM turn_locks WHERE lock_key=? AND holder=?`, key, holder)
	return err
}

func (s *Store) StartTurn(ctx context.Context, conversationID, participant string) (string, error) {
	id := NewID("trn")
	t := now()
	_, err := s.db.ExecContext(ctx, `INSERT INTO running_turns(id,conversation_id,participant,started_at,seen_at) VALUES(?,?,?,?,?)`,
		id, conversationID, participant, t, t)
	return id, err
}

func (s *Store) EndTurn(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM running_turns WHERE id=?`, id)
	return err
}

// TurnCancelled reports whether someone asked the turn to stop. Each call is
// also the turn's heartbeat: a row nobody polls belongs to a dead process.
func (s *Store) TurnCancelled(ctx context.Context, id string) (bool, error) {
	var c int
	err := s.db.QueryRowContext(ctx, `UPDATE running_turns SET seen_at=? WHERE id=? RETURNING cancel`, now(), id).Scan(&c)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return c == 1, err
}

// RequestCancel flags every live turn of a conversation and returns them.
// Turns not seen since staleBefore were left by a process that died; they are
// dropped instead of reported as running.
func (s *Store) RequestCancel(ctx context.Context, conversationID string, staleBefore time.Time) ([]RunningTurn, error) {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM running_turns WHERE conversation_id=? AND julianday(seen_at)<julianday(?)`, conversationID, ts(staleBefore)); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `UPDATE running_turns SET cancel=1 WHERE conversation_id=? RETURNING id,conversation_id,participant,started_at`, conversationID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []RunningTurn
	for rows.Next() {
		var r RunningTurn
		var started string
		if err := rows.Scan(&r.ID, &r.ConversationID, &r.Participant, &started); err != nil {
			return nil, err
		}
		r.StartedAt, _ = time.Parse(time.RFC3339Nano, started)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortStableFunc(out, func(a, b RunningTurn) int { return a.StartedAt.Compare(b.StartedAt) })
	return out, nil
}

// RunningTurns lists the live turns of a conversation without touching them.
// Turns not seen since staleBefore belong to a process that died and are left
// out.
func (s *Store) RunningTurns(ctx context.Context, conversationID string, staleBefore time.Time) ([]RunningTurn, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,conversation_id,participant,started_at FROM running_turns WHERE conversation_id=? AND julianday(seen_at)>=julianday(?) ORDER BY julianday(started_at)`, conversationID, ts(staleBefore))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []RunningTurn
	for rows.Next() {
		var r RunningTurn
		var started string
		if err := rows.Scan(&r.ID, &r.ConversationID, &r.Participant, &started); err != nil {
			return nil, err
		}
		r.StartedAt, _ = time.Parse(time.RFC3339Nano, started)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) ListConversations(ctx context.Context, dir string, limit int) ([]Conversation, error) {
	if limit <= 0 {
		limit = 20
	}
	q := `SELECT id,topic,status,created_at FROM conversations`
	args := []any{}
	if dir != "" {
		q += ` WHERE dir=?`
		args = append(args, dir)
	}
	q += ` ORDER BY julianday(created_at) DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Conversation
	for rows.Next() {
		var c Conversation
		var created string
		if err := rows.Scan(&c.ID, &c.Topic, &c.Status, &created); err != nil {
			return nil, err
		}
		c.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		out = append(out, c)
	}
	return out, rows.Err()
}

func NewID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}

func now() string { return ts(time.Now().UTC()) }

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
