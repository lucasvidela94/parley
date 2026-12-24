package core

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/lucasvidela94/parley/internal/config"
	"github.com/lucasvidela94/parley/internal/harness"
	"github.com/lucasvidela94/parley/internal/store"
)

var (
	ErrLoop      = errors.New("agent cycle")
	ErrDepth     = errors.New("maximum depth reached")
	ErrTurnLimit = errors.New("turn limit reached")
	// ErrCancelled is the cause a turn carries when `parley cancel` stopped it.
	ErrCancelled = fmt.Errorf("%w by parley cancel", context.Canceled)
)

// cancelPoll is how often a running turn checks the store for a cancel request.
const (
	cancelPoll = time.Second
	staleAfter = 5 * cancelPoll

	modelDeclared = "declared"
)

// Engine is the whole bridge: participants, their sessions, and conversations.
// It knows nothing about debates, votes or decisions. Those are conventions the
// agents agree on over plain messages.
type Engine struct {
	cfgMu      sync.RWMutex
	cfg        config.Config
	st         *store.Store
	identity   string
	model      string
	depth      int
	chain      []string
	newHarness func(config.Participant) harness.Harness
	pollEvery  time.Duration
	staleAfter time.Duration
}

type SendRequest struct {
	ConversationID string // empty = ephemeral one-turn conversation
	To             string
	Message        string
	Context        string
	Write          bool
	TimeoutS       int
	// Model overrides the participant's configured model for this call only.
	// It is native to the participant's harness and parley never interprets it.
	Model string
	// Effort asks for a tier through the harness's own flag. Only a harness
	// whose spec declares effort_args accepts it; the values come from there.
	Effort string
}

type SendResult struct {
	Conversation store.Conversation `json:"conversation"`
	Reply        store.Message      `json:"reply"`
	CostUSD      float64            `json:"cost_usd"`
	// Notice is something the caller should know about how the turn ran, e.g.
	// that write=true was ignored. Empty when there is nothing to say.
	Notice string `json:"notice,omitempty"`
}

// View is a conversation and a window of its messages: Messages starts at
// index Offset of Total.
type View struct {
	Conversation store.Conversation  `json:"conversation"`
	Messages     []store.Message     `json:"messages"`
	Offset       int                 `json:"offset"`
	Total        int                 `json:"total"`
	Failed       int                 `json:"failed_turns,omitempty"` // whole conversation: turns spent that ended in an error
	Running      []store.RunningTurn `json:"running,omitempty"`      // turns being answered right now
	CostUSD      float64             `json:"cost_usd,omitempty"`     // whole conversation, when the harness reports it
	Authors      []Author            `json:"participants"`           // whole conversation, in order of first turn
}

// Author is one voice in a transcript and the models it spoke with.
type Author struct {
	Name     string   `json:"name"`
	Models   []string `json:"models,omitempty"`
	Declared []string `json:"declared,omitempty"`
}

func New(cfg config.Config, st *store.Store) *Engine { return NewWith(cfg, st, nil) }

// NewWith lets a test supply the harness. nil means the generic CLI adapter.
func NewWith(cfg config.Config, st *store.Store, factory func(config.Participant) harness.Harness) *Engine {
	depth, _ := strconv.Atoi(os.Getenv("PARLEY_DEPTH"))
	id := os.Getenv("PARLEY_IDENTITY")
	if depth > 0 {
		if p := os.Getenv("PARLEY_PARTICIPANT"); p != "" {
			id = p
		}
	}
	if id == "" {
		id = cfg.Identity
	}
	if id == "" {
		id = "self"
	}
	var chain []string
	for _, c := range strings.Split(os.Getenv("PARLEY_CHAIN"), ",") {
		if c = strings.TrimSpace(c); c != "" {
			chain = append(chain, c)
		}
	}
	return &Engine{cfg: cfg, st: st, identity: id, model: os.Getenv("PARLEY_MODEL"), depth: depth, chain: chain, newHarness: factory, pollEvery: cancelPoll, staleAfter: staleAfter}
}

func (e *Engine) snapshot() config.Config {
	e.cfgMu.RLock()
	defer e.cfgMu.RUnlock()
	return e.cfg
}

func (e *Engine) Identity() string      { return e.identity }
func (e *Engine) DeclaredModel() string { return e.model }
func (e *Engine) Config() config.Config { return e.snapshot() }
func (e *Engine) Shutdown() error       { return e.st.Close() }

// Reload re-reads the config when its file was edited since it was loaded, so
// a long-lived MCP server does not keep serving a stale participant list. A
// broken edit is returned and the last good config stays in place. Identity and
// the store are fixed when the process starts and are not reloaded.
func (e *Engine) Reload() error {
	e.cfgMu.Lock()
	defer e.cfgMu.Unlock()
	if !e.cfg.Changed() {
		return nil
	}
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config changed but cannot be read, keeping the previous one: %w", err)
	}
	e.cfg = cfg
	return nil
}

// ModelReport is what `models` knows about one participant. Listing is the
// harness output untouched: parley never parses model ids (D11).
type ModelReport struct {
	Participant    string `json:"participant"`
	Harness        string `json:"harness"`
	Configured     string `json:"configured,omitempty"`
	LastReported   string `json:"last_reported,omitempty"`
	LastReportedAt string `json:"last_reported_at,omitempty"`
	Source         string `json:"source,omitempty"`
	Listing        string `json:"listing,omitempty"`
}

// Text renders the report for people, in the shape `models` had before --json.
func (r ModelReport) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "participant %s (harness %s)\n", r.Participant, r.Harness)
	if r.Configured == "" {
		b.WriteString("configured model: none; the harness default, which parley does not pin or guess\n")
	} else {
		fmt.Fprintf(&b, "configured model: %s\n", r.Configured)
	}
	if r.LastReported != "" {
		fmt.Fprintf(&b, "last reported by the harness: %s on %s (from a turn with no model pinned)\n", r.LastReported, r.LastReportedAt)
	} else {
		b.WriteString("last reported by the harness: unknown (none recorded, or this harness does not report it)\n")
	}
	b.WriteString("model is opaque: parley passes it through without validation\n")
	if r.Source == "" {
		b.WriteString("no listing: this harness has no models command; its own documentation lists the ids\n")
		return b.String()
	}
	fmt.Fprintf(&b, "models from `%s`:\n%s\n", r.Source, r.Listing)
	return b.String()
}

// ModelReport answers how to pick a model for a participant. A listing failure
// is an error: the caller asked for the listing.
func (e *Engine) ModelReport(ctx context.Context, participant string) (ModelReport, error) {
	cfg := e.snapshot()
	spec, p, err := cfg.Spec(participant)
	if err != nil {
		return ModelReport{}, err
	}
	h := p.Harness
	if h == "" {
		h = "custom"
	}
	report := ModelReport{Participant: participant, Harness: h, Configured: p.Model}
	last, at, reported, _ := e.st.LastReportedModel(ctx, participant) // best effort: history, not state
	if reported {
		report.LastReported = last
		report.LastReportedAt = at.UTC().Format("2006-01-02")
	}
	if len(spec.ModelsArgs) == 0 {
		return report, nil
	}
	out, err := harness.ListModels(ctx, spec, e.participantDirIn(cfg, participant))
	if err != nil {
		return ModelReport{}, err
	}
	report.Source = spec.Bin + " " + strings.Join(spec.ModelsArgs, " ")
	report.Listing = out
	return report, nil
}

// Models answers how to pick a model for a participant: the configured one, the
// last one the harness reported (history, never a guess at the default), and
// the harness's own listing when the spec has one. A spec without a listing is
// not an error.
func (e *Engine) Models(ctx context.Context, participant string) (string, error) {
	report, err := e.ModelReport(ctx, participant)
	if err != nil {
		return "", err
	}
	return report.Text(), nil
}

func (e *Engine) Participants(ctx context.Context) []map[string]string {
	cfg := e.snapshot()
	names := make([]string, 0, len(cfg.Participants))
	for n := range cfg.Participants {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]map[string]string, 0, len(names))
	for _, n := range names {
		p := cfg.Participants[n]
		perm := `read_only (edits also need permission: "write" in the config)`
		if !p.ReadOnly() {
			perm = "write (a call must also pass write=true)"
		} else if s, _, err := cfg.Spec(n); err != nil || !s.EnforcesReadOnly() {
			// Say so instead of pretending: without read-only flags the only
			// restriction is a line in the prompt.
			perm = "read_only (not enforced: the spec has no read_only_args)"
		} else if s.ReadOnlyNote != "" {
			perm = fmt.Sprintf(`read_only (%s; edits also need permission: "write" in the config)`, s.ReadOnlyNote)
		}
		h := p.Harness
		if h == "" {
			h = "custom"
		}
		last, at, ok, _ := e.st.LastReportedModel(ctx, n) // display only; never fails the listing
		lastAt := ""
		if ok {
			lastAt = at.UTC().Format("2006-01-02")
		} else {
			last = ""
		}
		out = append(out, map[string]string{
			"name": n, "harness": h, "model": p.Model, "permission": perm, "dir": p.Dir,
			"last_reported": last, "last_reported_at": lastAt,
		})
	}
	return out
}

// Open starts a conversation. It does not contact anyone yet. maxTurns > 0
// caps how many sends the conversation accepts.
func (e *Engine) Open(ctx context.Context, topic, contextStr string, maxTurns int) (View, error) {
	if strings.TrimSpace(topic) == "" {
		return View{}, errors.New("empty topic")
	}
	if maxTurns < 0 {
		return View{}, errors.New("max turns cannot be negative")
	}
	dir, _ := os.Getwd()
	now := time.Now().UTC()
	c := store.Conversation{ID: store.NewID("cnv"), Topic: topic, Context: contextStr, Status: "open", Dir: dir, MaxTurns: maxTurns, CreatedAt: now, UpdatedAt: now}
	if err := e.st.CreateConversation(ctx, c); err != nil {
		return View{}, err
	}
	return e.Read(ctx, c.ID)
}

// Send delivers one message to one participant and waits for the reply. With no
// conversation id it creates an ephemeral one and closes it right after.
//
//nolint:cyclop // orchestration: preflight, persist the question, call, record the outcome.
func (e *Engine) Send(ctx context.Context, req SendRequest) (SendResult, error) {
	if req.To == "" {
		return SendResult{}, errors.New("missing recipient")
	}
	msg := strings.TrimSpace(req.Message)
	if msg == "" {
		return SendResult{}, fmt.Errorf("empty message (to %q)", req.To)
	}
	cfg := e.snapshot()
	if _, ok := cfg.Participants[req.To]; !ok {
		return SendResult{}, fmt.Errorf("unknown participant %q (available: %s)", req.To, strings.Join(e.names(cfg), ", "))
	}
	if err := e.preflight(cfg, req); err != nil {
		return SendResult{}, err
	}

	ephemeral := req.ConversationID == ""
	var conv store.Conversation
	var err error
	if ephemeral {
		if err := e.checkPromptFits(cfg, req, msg, nil, req.Context); err != nil {
			return SendResult{}, err
		}
		conv, err = e.openEphemeral(ctx, msg, req.Context)
		if err != nil {
			return SendResult{}, err
		}
	} else {
		conv, err = e.st.Conversation(ctx, req.ConversationID)
		if err != nil {
			return SendResult{}, err
		}
		if conv.Status == "closed" {
			return SendResult{}, fmt.Errorf("conversation %s is closed", conv.ID)
		}
	}

	history, err := e.st.Messages(ctx, conv.ID)
	if err != nil {
		return SendResult{}, err
	}
	if !ephemeral {
		if err := e.checkPromptFits(cfg, req, msg, history, conv.Context); err != nil {
			return SendResult{}, err
		}
	}
	// The limit is checked before anything is recorded, so a refused turn
	// leaves no question without an answer behind it.
	ok, err := e.st.SpendTurn(ctx, conv.ID)
	if err != nil {
		return SendResult{}, err
	}
	if !ok {
		return SendResult{Conversation: conv}, fmt.Errorf("%w: conversation %s allows %d turns", ErrTurnLimit, conv.ID, conv.MaxTurns)
	}
	// Record the question before calling the harness: a message that cannot be
	// stored leaves no transcript, so the exchange must not happen at all. The
	// turn already counted stays counted; failing closed is the safe side of a
	// budget.
	questionID := store.NewID("msg")
	if err := e.recordQuestion(ctx, conv.ID, questionID, msg); err != nil {
		return SendResult{}, fmt.Errorf("record message: %w", err)
	}
	model := e.callModel(cfg, req)
	source := e.modelSource(cfg, req)

	in := promptInput{
		identity:     e.identity,
		name:         req.To,
		dir:          e.participantDirIn(cfg, req.To),
		readOnly:     e.readOnlyIn(cfg, req.To, req.Write),
		message:      msg,
		context:      mergeContext(conv.Context, req.Context),
		history:      history,
		conversation: conv,
	}
	var release func()
	defer func() {
		if release != nil {
			release()
		}
	}()
	rep, err := e.cancellable(ctx, conv.ID, req.To, func(ctx context.Context) (harness.Reply, error) {
		return e.turn(ctx, &release, turnRequest{cfg: cfg, convID: conv.ID, ephemeral: ephemeral, name: req.To, model: req.Model, effort: req.Effort, timeout: requestTimeout(req.TimeoutS, cfg.DefaultTimeoutS), write: req.Write}, func(dir string, readOnly bool) (string, error) {
			in.dir = dir
			in.readOnly = readOnly
			// A turn that waited for the participant starts after other replies
			// landed; the snapshot taken at the top of Send would hide them.
			in.history = e.freshHistory(ctx, conv.ID, questionID, in.history)
			prompt := renderPrompt(in)
			if err := checkArgPromptBytes(cfg, req.To, prompt); err != nil {
				return "", err
			}
			return prompt, nil
		})
	})
	if err != nil {
		// Recorded with a fresh context: a cancelled turn still owes the
		// transcript its error.
		recordErr := e.st.AddMessage(context.WithoutCancel(ctx), store.Message{ConversationID: conv.ID, Author: req.To, Role: "reply", Kind: "error", Model: model, ModelSource: source, Body: err.Error()})
		if ephemeral {
			recordErr = errors.Join(recordErr, e.st.SetStatus(context.WithoutCancel(ctx), conv.ID, "closed"))
		}
		failed, _ := e.st.Conversation(context.WithoutCancel(ctx), conv.ID)
		// Both the turn failure and a failure to record it matter; one must not
		// mask the other.
		return SendResult{Conversation: failed}, errors.Join(err, recordErr)
	}
	// A configured model is what the user asked for and wins; otherwise record
	// the one the harness says it ran, so the transcript says who spoke.
	model, source = recordedModel(model, source, rep)
	reply := store.Message{ConversationID: conv.ID, Author: req.To, Role: "reply", Kind: "message", Model: model, ModelSource: source, Body: rep.Text, CostUSD: rep.CostUSD, InputTokens: rep.InputTokens, OutputTokens: rep.OutputTokens, CacheReadTokens: rep.CacheReadTokens, CacheWriteTokens: rep.CacheWriteTokens}
	// The answer is paid for: a signal that lands after it arrives must not
	// keep it out of the transcript.
	ctx = context.WithoutCancel(ctx)
	if err := e.st.AddMessage(ctx, reply); err != nil {
		return SendResult{}, err
	}
	if ephemeral {
		// The reply is already persisted and returned; failing to flip the
		// status would hide a real answer, so this stays best-effort.
		_ = e.st.SetStatus(ctx, conv.ID, "closed")
	}
	conv, _ = e.st.Conversation(ctx, conv.ID)
	return SendResult{Conversation: conv, Reply: reply, CostUSD: rep.CostUSD, Notice: e.writeNotice(cfg, req)}, nil
}

func (e *Engine) checkPromptFits(cfg config.Config, req SendRequest, msg string, history []store.Message, shared string) error {
	spec, _, err := cfg.Spec(req.To)
	if err != nil {
		return err
	}
	if spec.Prompt != "arg" {
		return nil
	}
	in := promptInput{
		identity: e.identity,
		name:     req.To,
		dir:      e.participantDirIn(cfg, req.To),
		readOnly: e.readOnlyIn(cfg, req.To, req.Write),
		message:  msg,
		context:  mergeContext(shared, req.Context),
		history:  history,
	}
	return checkArgPromptBytes(cfg, req.To, renderPrompt(in))
}

func checkArgPromptBytes(cfg config.Config, participant, prompt string) error {
	spec, _, err := cfg.Spec(participant)
	if err != nil {
		return err
	}
	if spec.Prompt != "arg" {
		return nil
	}
	limit := 128 << 10
	if runtime.GOOS == "windows" {
		limit = 30 << 10
	}
	if len(prompt) >= limit {
		return fmt.Errorf("prompt is %d bytes and %s takes the prompt as a command-line argument (limit %d bytes); shorten the context", len(prompt), participant, limit)
	}
	return nil
}

func (e *Engine) recordQuestion(ctx context.Context, convID, questionID, body string) error {
	m := store.Message{ID: questionID, ConversationID: convID, Author: e.identity, Role: "question", Kind: "message", Body: body}
	if e.model != "" {
		m.Model, m.ModelSource = e.model, modelDeclared
	}
	return e.st.AddMessage(ctx, m)
}

// callModel is the model a call asks for: its own override, else the
// participant's configured one, else empty.
func (e *Engine) callModel(cfg config.Config, req SendRequest) string {
	if req.Model != "" {
		return req.Model
	}
	return cfg.Participants[req.To].Model
}

// recordedModel is what the transcript stores for a finished turn. A requested
// model wins over the report; "reported" is only for a turn that pinned nothing
// and where the harness named what it ran.
func recordedModel(requested, source string, rep harness.Reply) (string, string) {
	if requested != "" {
		return requested, source
	}
	if rep.Model != "" {
		return rep.Model, "reported"
	}
	return "", ""
}

// modelSource says where the model column came from: a per-call override, the
// participant's configuration, or empty when the call pinned nothing. The
// store only trusts "reported" (set after a turn where nothing was pinned and
// the harness named the model) to describe a harness default.
func (e *Engine) modelSource(cfg config.Config, req SendRequest) string {
	if req.Model != "" {
		return "override"
	}
	if cfg.Participants[req.To].Model != "" {
		return "configured"
	}
	return ""
}

// preflight runs the checks that must happen before a conversation is opened, a
// turn is spent or a question is recorded.
func (e *Engine) preflight(cfg config.Config, req SendRequest) error {
	if err := e.guard(cfg, req.To); err != nil {
		return err
	}
	return e.checkEffort(cfg, req)
}

// checkEffort rejects an effort the harness cannot express before a turn is
// spent. It runs before the conversation is opened or the question recorded.
func (e *Engine) checkEffort(cfg config.Config, req SendRequest) error {
	if req.Effort == "" {
		return nil
	}
	spec, _, err := cfg.Spec(req.To)
	if err != nil {
		return err
	}
	if len(spec.EffortArgs) == 0 {
		return fmt.Errorf("%s has no effort flag; pass a full model id instead (see `parley models %s`)", req.To, req.To)
	}
	if len(spec.Efforts) > 0 && !slices.Contains(spec.Efforts, req.Effort) {
		return fmt.Errorf("effort %q is not one of %s", req.Effort, strings.Join(spec.Efforts, ", "))
	}
	return nil
}

// writeNotice explains a write=true that the participant's config overrides.
func (e *Engine) writeNotice(cfg config.Config, req SendRequest) string {
	if !req.Write || !cfg.Participants[req.To].ReadOnly() {
		return ""
	}
	return fmt.Sprintf(`write=true was ignored: %s is read_only; set "permission": "write" for it in the config to allow edits`, req.To)
}

// Read returns a conversation and its messages.
func (e *Engine) Read(ctx context.Context, id string) (View, error) {
	conv, err := e.st.Conversation(ctx, id)
	if err != nil {
		return View{}, err
	}
	msgs, err := e.st.Messages(ctx, id)
	if err != nil {
		return View{}, err
	}
	// Same staleness rule as Cancel: a turn nobody heartbeats is a dead process.
	running, err := e.st.RunningTurns(ctx, id, time.Now().Add(-e.staleAfter))
	if err != nil {
		return View{}, err
	}
	v := View{Conversation: conv, Messages: msgs, Total: len(msgs), Running: running}
	seen := map[string]int{}
	vouched := map[string]bool{}
	for j := range msgs {
		m := &msgs[j]
		v.CostUSD += m.CostUSD
		if m.Kind == "error" {
			v.Failed++
		}
		i, ok := seen[m.Author]
		if !ok {
			i = len(v.Authors)
			seen[m.Author] = i
			v.Authors = append(v.Authors, Author{Name: m.Author})
		}
		if m.Model == "" {
			continue
		}
		a := &v.Authors[i]
		if !slices.Contains(a.Models, m.Model) {
			a.Models = append(a.Models, m.Model)
		}
		key := m.Author + "\x00" + m.Model
		if m.ModelSource == modelDeclared && !vouched[key] {
			if !slices.Contains(a.Declared, m.Model) {
				a.Declared = append(a.Declared, m.Model)
			}
			continue
		}
		vouched[key] = true
		a.Declared = slices.DeleteFunc(a.Declared, func(s string) bool { return s == m.Model })
	}
	return v, nil
}

// Close ends a conversation, optionally with a note (the conclusion, the next
// step, whatever the agent decided to record).
func (e *Engine) Close(ctx context.Context, id, note string) (View, error) {
	conv, err := e.st.Conversation(ctx, id)
	if err != nil {
		return View{}, err
	}
	if conv.Status == "closed" {
		return View{}, fmt.Errorf("conversation %s was already closed", id)
	}
	if n := strings.TrimSpace(note); n != "" {
		if err := e.st.AddMessage(ctx, store.Message{ConversationID: id, Author: e.identity, Kind: "note", Body: n}); err != nil {
			return View{}, err
		}
	}
	if err := e.st.SetStatus(ctx, id, "closed"); err != nil {
		return View{}, err
	}
	return e.Read(ctx, id)
}

// Cancel asks every turn running in the conversation to stop. The process that
// owns each turn notices within a poll interval and kills the harness. It
// cannot recall a request the provider already received.
func (e *Engine) Cancel(ctx context.Context, id string) ([]store.RunningTurn, error) {
	if _, err := e.st.Conversation(ctx, id); err != nil {
		return nil, err
	}
	// A live turn heartbeats every poll; five missed polls means its process died.
	turns, err := e.st.RequestCancel(ctx, id, time.Now().Add(-e.staleAfter))
	if err != nil {
		return nil, err
	}
	if len(turns) == 0 {
		return nil, fmt.Errorf("conversation %s has no turn in progress", id)
	}
	return turns, nil
}

func (e *Engine) List(ctx context.Context, dir string, limit int) ([]store.Conversation, error) {
	if dir == "" {
		dir, _ = os.Getwd()
	}
	return e.st.ListConversations(ctx, dir, limit)
}

func (e *Engine) ListAll(ctx context.Context, limit int) ([]store.Conversation, error) {
	return e.st.ListConversations(ctx, "", limit)
}

func (e *Engine) ResetSession(ctx context.Context, participant, dir string) error {
	cfg := e.snapshot()
	if _, ok := cfg.Participants[participant]; !ok {
		return fmt.Errorf("unknown participant: %q", participant)
	}
	return e.st.ClearSession(ctx, participant, dir)
}

// --- internals -------------------------------------------------------------

func (e *Engine) openEphemeral(ctx context.Context, message, contextStr string) (store.Conversation, error) {
	dir, _ := os.Getwd()
	now := time.Now().UTC()
	conv := store.Conversation{
		ID: store.NewID("cnv"), Topic: firstLine(message), Context: contextStr,
		Status: "open", Dir: dir, CreatedAt: now, UpdatedAt: now,
	}
	return conv, e.st.CreateConversation(ctx, conv)
}

// cancellable registers the turn so `parley cancel` can find it, and runs fn
// with a context that a cancel request ends.
func (e *Engine) cancellable(ctx context.Context, convID, name string, fn func(context.Context) (harness.Reply, error)) (harness.Reply, error) {
	turnID, err := e.st.StartTurn(ctx, convID, name)
	if err != nil {
		return harness.Reply{}, err
	}
	defer func() { _ = e.st.EndTurn(context.WithoutCancel(ctx), turnID) }()

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	done := make(chan struct{})
	defer close(done)
	go func() {
		tick := time.NewTicker(e.pollEvery)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-tick.C:
				if stop, _ := e.st.TurnCancelled(ctx, turnID); stop {
					cancel(ErrCancelled)
					return
				}
			}
		}
	}()
	return fn(ctx)
}

// turnRequest is what one harness call needs besides the prompt. model is the
// per-call override, empty to use the participant's own.
type turnRequest struct {
	cfg       config.Config
	convID    string
	ephemeral bool
	name      string
	model     string
	effort    string
	timeout   time.Duration
	write     bool
}

// modelSep joins the parts of a session key.
const modelSep = "\x1f"

func turnSessionKey(name, convID, scope, model, effort string) string {
	key := name
	if scope == "conversation" {
		key += modelSep + "conv" + modelSep + convID
	}
	if model != "" || effort != "" {
		key += modelSep + model
		if effort != "" {
			key += modelSep + effort
		}
	}
	return key
}

//nolint:cyclop // session key selection, continuation fallback and cost bookkeeping.
func (e *Engine) turn(ctx context.Context, release *func(), tr turnRequest, build func(dir string, readOnly bool) (string, error)) (harness.Reply, error) {
	name, timeout := tr.name, tr.timeout
	spec, p, err := tr.cfg.Spec(name)
	if err != nil {
		return harness.Reply{}, err
	}
	dir := e.participantDirIn(tr.cfg, name)
	var h harness.Harness
	if e.newHarness != nil {
		h = e.newHarness(p)
	} else {
		h = harness.NewCLI(spec)
	}
	readOnly := e.readOnlyIn(tr.cfg, name, tr.write)
	model := p.Model
	keyModel := ""
	if tr.model != "" && tr.model != p.Model {
		model = tr.model
		keyModel = tr.model
	}
	opts := harness.Options{Model: model, Effort: tr.effort, Dir: dir, ReadOnly: readOnly, Env: e.childEnv(name, model), Args: p.Args}
	if tr.effort != "" && keyModel == "" {
		keyModel = p.Model
	}
	scope := p.SessionScope
	if scope == "" {
		scope = "conversation"
	}
	sessionKey := turnSessionKey(name, tr.convID, scope, keyModel, tr.effort)

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	unlock, err := e.lockSession(ctx, name, dir)
	if err != nil {
		return harness.Reply{}, err
	}
	*release = unlock

	sid, ok, err := e.st.Session(ctx, sessionKey, dir)
	if err != nil {
		return harness.Reply{}, err
	}
	if ok && spec.SupportsContinuity() {
		opts.SessionID = sid
		prompt, err := build(dir, readOnly)
		if err != nil {
			return harness.Reply{}, err
		}
		rep, err := h.Continue(ctx, prompt, opts)
		if err == nil {
			e.turnCost(ctx, spec, sid, true, &rep)
			return rep, nil
		}
		if !missingSession(err) {
			return rep, err
		}
	}
	opts.SessionID = newUUID()
	prompt, err := build(dir, readOnly)
	if err != nil {
		return harness.Reply{}, err
	}
	rep, err := h.Start(ctx, prompt, opts)
	if err != nil {
		return rep, err
	}
	sid = rep.SessionID
	if sid == "" && spec.Session == "arg" {
		sid = opts.SessionID
	}
	if sid != "" && (!tr.ephemeral || scope != "conversation") {
		_ = e.st.SetSession(ctx, sessionKey, dir, sid)
	}
	e.turnCost(ctx, spec, sid, false, &rep)
	return rep, nil
}

// turnCost turns a session total into the cost of this turn, best effort. The
// bookkeeping does not inherit the turn's cancellation: the answer is already
// recorded, and a cancelled context must not leave the baseline behind.
func (e *Engine) turnCost(ctx context.Context, spec harness.Spec, sessionID string, resumed bool, rep *harness.Reply) {
	if !spec.CostCumulative || sessionID == "" || rep.CostUSD == 0 {
		return
	}
	if cost, err := e.st.TurnCost(context.WithoutCancel(ctx), sessionID, rep.CostUSD, resumed); err == nil {
		rep.CostUSD = cost
	}
}

// lockSession serializes turns for one participant and directory across processes.
func (e *Engine) lockSession(ctx context.Context, key, dir string) (func(), error) {
	lockKey, holder := key+"\x00"+dir, store.NewID("lck")
	for {
		got, err := e.st.AcquireLock(ctx, lockKey, holder, time.Now().Add(-e.staleAfter))
		if got && ctx.Err() == nil {
			break
		}
		if got {
			_ = e.st.ReleaseLock(context.WithoutCancel(ctx), lockKey, holder)
		}
		if ctx.Err() != nil {
			// The query may have failed because the turn was cancelled or timed
			// out; say that, not the driver's wording.
			return nil, waitingError(ctx)
		}
		if err != nil {
			return nil, fmt.Errorf("lock session: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil, waitingError(ctx)
		case <-time.After(e.pollEvery):
		}
	}

	done, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		tick := time.NewTicker(e.pollEvery)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				_ = e.st.RefreshLock(context.WithoutCancel(ctx), lockKey, holder)
			}
		}
	}()
	return func() {
		close(done)
		<-stopped
		_ = e.st.ReleaseLock(context.WithoutCancel(ctx), lockKey, holder)
	}, nil
}

// waitingError explains why a turn stopped waiting for its participant. A
// cancel keeps its cause so callers can match ErrCancelled.
func waitingError(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("timeout while another turn to this participant was running: %w", ctx.Err())
	}
	return fmt.Errorf("cancelled while another turn to this participant was running: %w", context.Cause(ctx))
}

// freshHistory re-reads the conversation without the question being sent, which
// travels as the message. If the store cannot be read it keeps the snapshot it
// was given.
func (e *Engine) freshHistory(ctx context.Context, convID, questionID string, snapshot []store.Message) []store.Message {
	all, err := e.st.Messages(ctx, convID)
	if err != nil {
		return snapshot
	}
	out := make([]store.Message, 0, len(all))
	for i := range all {
		if all[i].ID != questionID {
			out = append(out, all[i])
		}
	}
	return out
}

func (e *Engine) participantDirIn(cfg config.Config, name string) string {
	dir := cfg.Participants[name].Dir
	if dir == "" {
		dir = "."
	}
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return dir
}

func (e *Engine) readOnlyIn(cfg config.Config, name string, callerWantsWrite bool) bool {
	return cfg.Participants[name].ReadOnly() || !callerWantsWrite
}

func (e *Engine) childEnv(name, model string) []string {
	chain := append(append([]string{}, e.chain...), name)
	return []string{
		"PARLEY_DEPTH=" + strconv.Itoa(e.depth+1),
		"PARLEY_CHAIN=" + strings.Join(chain, ","),
		"PARLEY_IDENTITY=" + name,
		"PARLEY_PARTICIPANT=" + name,
		"PARLEY_MODEL=" + model,
	}
}

func (e *Engine) guard(cfg config.Config, name string) error {
	for _, c := range e.chain {
		if c == name {
			chain := append(append([]string{}, e.chain...), name)
			return fmt.Errorf("%w: %s already took part in this chain (%s)", ErrLoop, name, strings.Join(chain, " -> "))
		}
	}
	if e.depth >= cfg.MaxDepth {
		return fmt.Errorf("%w: depth %d", ErrDepth, e.depth)
	}
	return nil
}

func (e *Engine) names(cfg config.Config) []string {
	out := make([]string, 0, len(cfg.Participants))
	for n := range cfg.Participants {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func requestTimeout(s, def int) time.Duration {
	if s <= 0 {
		s = def
	}
	return time.Duration(s) * time.Second
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i > 0 {
		s = s[:i]
	}
	if utf8.RuneCountInString(s) > 90 {
		s = string([]rune(s)[:90]) + "…"
	}
	return strings.TrimSpace(s)
}

func missingSession(err error) bool {
	s := strings.ToLower(err.Error())
	for _, needle := range []string{"no conversation found", "session not found", "unknown session", "could not find session"} {
		if strings.Contains(s, needle) {
			return true
		}
	}
	return false
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
