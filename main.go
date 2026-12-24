package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/lucasvidela94/parley/internal/config"
	"github.com/lucasvidela94/parley/internal/core"
	"github.com/lucasvidela94/parley/internal/harness"
	"github.com/lucasvidela94/parley/internal/mcp"
	"github.com/lucasvidela94/parley/internal/store"
	"github.com/lucasvidela94/parley/internal/update"
)

// version is set at build time with -ldflags "-X main.version=vX.Y.Z".
var version = "dev"

func cleanBuildVersion(v string) string {
	if v == "" || v == "(devel)" || strings.Contains(v, "+") || strings.Contains(v, "-0.") {
		return "dev"
	}
	parts := strings.Split(strings.TrimPrefix(v, "v"), ".")
	if len(parts) < 1 || len(parts) > 3 {
		return "dev"
	}
	for _, part := range parts {
		if part == "" {
			return "dev"
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return "dev"
			}
		}
	}
	return v
}

func resolvedVersion() string {
	if version != "dev" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		if v := cleanBuildVersion(info.Main.Version); v != "dev" {
			return v
		}
	}
	return "dev"
}

// exitCode is an error that asks main to exit with a child's status.
type exitCode int

func (e exitCode) Error() string { return fmt.Sprintf("exit %d", int(e)) }

func main() {
	// flag.ErrHelp travels up from a `-h` so it exits clean without the
	// "parley: flag: help requested" noise.
	err := run(os.Args[1:])
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return
	}
	var code exitCode
	if errors.As(err, &code) {
		os.Exit(int(code))
	}
	fmt.Fprintln(os.Stderr, "parley: "+err.Error())
	os.Exit(1)
}

func run(args []string) error {
	if len(args) == 0 {
		usage()
		return nil
	}
	switch args[0] {
	case "version", "-v", "--version":
		fmt.Println("parley " + resolvedVersion())
		return nil
	case "help", "-h", "--help":
		usage()
		return nil
	case "mcp":
		return cmdMCP()
	case "live":
		return cmdLive(args[1:])
	case "participants":
		return cmdParticipants(args[1:])
	case "participant":
		return cmdParticipant(args[1:])
	case "send":
		return cmdSend(args[1:])
	case "open":
		return cmdOpen(args[1:])
	case "read":
		return cmdRead(args[1:])
	case "close":
		return cmdClose(args[1:])
	case "cancel":
		return cmdCancel(args[1:])
	case "list":
		return cmdList(args[1:])
	case "session":
		return cmdSession(args[1:])
	case "models":
		return cmdModels(args[1:])
	case "usage":
		return cmdUsage(args[1:])
	default:
		return runMaintenance(args)
	}
}

// runMaintenance dispatches the commands that manage parley itself rather than
// conversations.
func runMaintenance(args []string) error {
	switch args[0] {
	case "update":
		return cmdUpdate(args[1:])
	case "setup":
		return cmdSetup(args[1:])
	case "harnesses", "profiles":
		return cmdHarnesses()
	case "probe":
		return cmdProbe(args[1:])
	default:
		return fmt.Errorf("unknown command: %s (try `parley help`)", args[0])
	}
}

func usage() {
	fmt.Print(`parley — a channel between agent harnesses

  parley send --to <name> [--in <id>] [--context <text>] [--context-file <path>] [--write] [--model <id>] [--effort <tier>] [message]
  parley open --topic <topic> [--context <text>] [--context-file <path>] [--max-turns N]
  parley read <id> [--tail N | --offset N] [--limit N] [--json]
  parley close <id> [--note <text>]
  parley cancel <id>         # stop the turns running in a conversation
  parley list [--limit 20] [--all] [dir]
  parley participants [--json]
  parley live <list|check|ask> ...  # ask a live hc/herdr session (needs parley-live; not send)
  parley participant add <name> --harness <h> [--model <id>] [--arg <flag>]... [--dir <path>] [--permission read_only|write] [--spec <file>]
  parley participant set <name> [same flags] [--no-args] [--no-spec]
  parley participant rm  <name>
  parley session reset <name>
  parley models <name> [--json]  # the models that participant's harness accepts (for "model")
  parley usage [--since <24h|7d|2026-11-01>] [--json]
                             # messages, failures, cost and tokens by participant and model
  parley update [--check] [--force]
  parley mcp                 # MCP server over stdio (launched by the harness)
  parley setup [--write]     # register the MCP server in every detected harness
  parley setup --skills      # only refresh the usage skill (update does this)
  parley harnesses           # known CLIs and which ones are verified
  parley probe -- <cmd...>   # inspect a CLI to build its spec

send without --in creates an ephemeral one-turn conversation. Without --write
the recipient runs in its harness's read-only mode (see parley participants).
parley live asks a session already running in hc or herdr; it needs the separate
parley-live binary, keeps that session's permissions and does not enforce read-only.
Use its answer file with --context-file to bring the context into parley.
Local identity: PARLEY_IDENTITY, declared model: PARLEY_MODEL. Config: parley setup.
`)
}

func openEngine() (*core.Engine, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	st, err := store.Open(cfg.StorePath())
	if err != nil {
		return nil, err
	}
	return core.New(cfg, st), nil
}

func normalizeMCPError(err error) error {
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func cmdMCP() error {
	e, err := openEngine()
	if err != nil {
		return err
	}
	defer func() { _ = e.Shutdown() }()
	// A signal ends the server and, through the context, any harness it runs.
	ctx, stop := signalContext()
	defer stop()
	return normalizeMCPError(mcp.New(e, resolvedVersion()).Serve(ctx, os.Stdin, os.Stdout, os.Stderr))
}

type localIdentity struct {
	Identity      string `json:"identity"`
	DeclaredModel string `json:"declared_model,omitempty"`
}

type participantsOutput struct {
	Local        localIdentity       `json:"local"`
	Participants []map[string]string `json:"participants"`
	Store        string              `json:"store"`
}

// cmdLive dispatches to the separately installed parley-live adapter. It is a
// pointer, not a backend: no environment code or store claim lives here.
func cmdLive(args []string) error {
	bin := os.Getenv("PARLEY_LIVE_BIN")
	if bin == "" {
		found, err := exec.LookPath("parley-live")
		if err != nil {
			return errors.New("parley-live is not installed; install github.com/lucasvidela94/parley-live or set PARLEY_LIVE_BIN. `parley send` remains the spawn path; `parley live` asks a live session and does not enforce read-only")
		}
		bin = found
	}
	ctx, stop := signalContext()
	defer stop()
	//nolint:gosec // parley live is a dispatcher: the caller chooses the adapter and its args.
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exitCode(exit.ExitCode())
		}
		return err
	}
	return nil
}

func cmdParticipants(args []string) error {
	fs := flag.NewFlagSet("participants", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "JSON output")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(fs.Output(), "usage: parley participants [--json]")
		fs.PrintDefaults()
	}
	if err := parseFlagsFirst(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("usage: parley participants [--json]")
	}
	e, err := openEngine()
	if err != nil {
		return err
	}
	defer func() { _ = e.Shutdown() }()
	ctx := context.Background()
	if *asJSON {
		return jsonOut(participantsOutput{
			Local:        localIdentity{Identity: e.Identity(), DeclaredModel: e.DeclaredModel()},
			Participants: e.Participants(ctx),
			Store:        e.Config().StorePath(),
		})
	}
	for _, p := range e.Participants(ctx) {
		fmt.Printf("%-10s %-12s %-34s %s\n", p["name"], p["harness"], modelLabel(p), p["permission"])
	}
	fmt.Printf("\nlocal identity: %s\n", e.Identity())
	if m := e.DeclaredModel(); m != "" {
		fmt.Printf("declared model: %s (unverified)\n", m)
	}
	fmt.Printf("store: %s\n", e.Config().StorePath())
	return nil
}

// participantOpts are the flags shared by `participant add` and `set`.
type participantOpts struct {
	harness, model, dir, permission, spec string
	args                                  []string
	noArgs, noSpec                        bool
}

func participantFlags(fs *flag.FlagSet, o *participantOpts) {
	fs.StringVar(&o.harness, "harness", "", "harness family: claude, opencode, codex, cursor, pi, hermes, omp")
	fs.StringVar(&o.model, "model", "", "model id native to the harness (empty clears it on `set`)")
	fs.StringVar(&o.dir, "dir", "", "working directory for this participant's turns (default: the caller's)")
	fs.StringVar(&o.permission, "permission", "", `read_only (default) or write`)
	fs.StringVar(&o.spec, "spec", "", "read an inline spec from this JSON file")
	fs.Func("arg", "extra argv for the participant (repeatable; on `set`, what is given replaces the list)", func(v string) error {
		o.args = append(o.args, v)
		return nil
	})
	fs.BoolVar(&o.noArgs, "no-args", false, "on `set`, clear the extra argv")
	fs.BoolVar(&o.noSpec, "no-spec", false, "on `set`, clear the inline spec")
}

func cmdParticipant(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: parley participant add|set|rm <name> [flags]")
	}
	switch args[0] {
	case "add":
		return cmdParticipantAdd(args[1:])
	case "set":
		return cmdParticipantSet(args[1:])
	case "rm", "remove":
		return cmdParticipantRm(args[1:])
	default:
		return fmt.Errorf("unknown participant command: %s (try add, set or rm)", args[0])
	}
}

func cmdParticipantAdd(args []string) error {
	fs := flag.NewFlagSet("participant add", flag.ContinueOnError)
	var o participantOpts
	participantFlags(fs, &o)
	if err := parseFlagsFirst(fs, args); err != nil {
		return err
	}
	name, err := participantArg(fs)
	if err != nil {
		return err
	}
	if o.noArgs || o.noSpec {
		return errors.New("--no-args and --no-spec only apply to `participant set`")
	}
	if o.harness == "" && o.spec == "" {
		return errors.New("add needs --harness or --spec")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if _, exists := cfg.Participants[name]; exists {
		return fmt.Errorf("participant %q already exists; use `parley participant set %s ...`", name, name)
	}
	p, err := buildParticipant(o)
	if err != nil {
		return err
	}
	cfg.Participants[name] = p
	if err := cfg.Save(); err != nil {
		return err
	}
	warnMissingBin(cfg, name)
	return cmdParticipants(nil)
}

func cmdParticipantSet(args []string) error {
	fs := flag.NewFlagSet("participant set", flag.ContinueOnError)
	var o participantOpts
	participantFlags(fs, &o)
	if err := parseFlagsFirst(fs, args); err != nil {
		return err
	}
	name, err := participantArg(fs)
	if err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	p, exists := cfg.Participants[name]
	if !exists {
		return fmt.Errorf("unknown participant %q", name)
	}
	seen := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { seen[f.Name] = true })
	if o.noArgs && seen["arg"] {
		return errors.New("use --arg or --no-args, not both")
	}
	if o.noSpec && seen["spec"] {
		return errors.New("use --spec or --no-spec, not both")
	}
	changed, err := applyParticipantFlags(&p, o, seen)
	if err != nil {
		return err
	}
	if !changed {
		return errors.New("nothing to change; pass at least one flag")
	}
	if seen["harness"] && p.Spec != nil {
		fmt.Fprintln(os.Stderr, "parley: warning: the inline spec stays and overrides the harness; pass --no-spec to drop it")
	}
	cfg.Participants[name] = p
	if err := cfg.Save(); err != nil {
		return err
	}
	warnMissingBin(cfg, name)
	return cmdParticipants(nil)
}

func cmdParticipantRm(args []string) error {
	fs := flag.NewFlagSet("participant rm", flag.ContinueOnError)
	if err := parseFlagsFirst(fs, args); err != nil {
		return err
	}
	name, err := participantArg(fs)
	if err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if _, ok := cfg.Participants[name]; !ok {
		return fmt.Errorf("unknown participant %q", name)
	}
	delete(cfg.Participants, name)
	if err := cfg.Save(); err != nil {
		return err
	}
	return cmdParticipants(nil)
}

// applyParticipantFlags changes only the fields whose flag was passed, so
// `set` cannot silently reset the rest. Empty model, dir or permission are
// values too: they clear the field.
func applyParticipantFlags(p *config.Participant, o participantOpts, seen map[string]bool) (bool, error) {
	changed := false
	if seen["harness"] {
		if o.harness == "" {
			return false, errors.New("--harness cannot be empty")
		}
		p.Harness, changed = o.harness, true
	}
	if seen["model"] {
		p.Model, changed = o.model, true
	}
	if seen["dir"] {
		p.Dir, changed = o.dir, true
	}
	if seen["permission"] {
		p.Permission, changed = o.permission, true
	}
	if seen["arg"] {
		p.Args, changed = o.args, true
	}
	if o.noArgs {
		p.Args, changed = nil, true
	}
	if seen["spec"] {
		if o.spec == "" {
			return false, errors.New("--spec needs a file; use --no-spec to clear it")
		}
		s, err := readSpec(o.spec)
		if err != nil {
			return false, err
		}
		p.Spec, changed = s, true
	}
	if o.noSpec {
		p.Spec, changed = nil, true
	}
	return changed, nil
}

func participantArg(fs *flag.FlagSet) (string, error) {
	if fs.NArg() != 1 {
		return "", errors.New("usage: parley participant add|set|rm <name> [flags]")
	}
	return fs.Arg(0), nil
}

func buildParticipant(o participantOpts) (config.Participant, error) {
	p := config.Participant{Harness: o.harness, Model: o.model, Dir: o.dir, Permission: o.permission, Args: o.args}
	if o.spec != "" {
		s, err := readSpec(o.spec)
		if err != nil {
			return p, err
		}
		p.Spec = s
	}
	return p, nil
}

func readSpec(path string) (*harness.Spec, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var s harness.Spec
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if s.Bin == "" {
		return nil, fmt.Errorf("%s: the spec has no \"bin\"", path)
	}
	return &s, nil
}

// warnMissingBin tells the user the turn will fail, without refusing to write a
// config that may be used on another machine where the binary exists.
func warnMissingBin(cfg config.Config, name string) {
	spec, _, err := cfg.Spec(name)
	if err != nil {
		return
	}
	if _, err := exec.LookPath(spec.Bin); err != nil {
		fmt.Fprintf(os.Stderr, "parley: warning: %s is not on PATH; turns will fail until it is\n", spec.Bin)
	}
}

const maxContextBytes = 256 << 10

// contextFrom joins an inline context with a file. Missing or oversized files
// fail before a turn is spent; "-" reads stdin.
func contextFrom(inline, path string) (string, error) {
	if path == "" {
		return inline, nil
	}
	var r io.Reader = os.Stdin
	if path != "-" {
		f, err := os.Open(path)
		if err != nil {
			return "", fmt.Errorf("read context file: %w", err)
		}
		defer func() { _ = f.Close() }()
		r = f
	}
	data, err := io.ReadAll(io.LimitReader(r, maxContextBytes+1))
	if err != nil {
		return "", fmt.Errorf("read context file: %w", err)
	}
	if len(data) > maxContextBytes {
		return "", fmt.Errorf("context file is too large (max %d KiB)", maxContextBytes>>10)
	}
	file := strings.TrimSpace(string(data))
	inline = strings.TrimSpace(inline)
	switch {
	case inline == "":
		return file, nil
	case file == "":
		return inline, nil
	default:
		return inline + "\n\n" + file, nil
	}
}

func cmdSend(args []string) error {
	fs := flag.NewFlagSet("send", flag.ContinueOnError)
	to := fs.String("to", "", "target participant")
	in := fs.String("in", "", "conversation id to continue")
	contextStr := fs.String("context", "", "extra context")
	contextFile := fs.String("context-file", "", "read extra context from this file (- for stdin, max 256 KiB)")
	write := fs.Bool("write", false, "allow file edits; without it the harness runs in its read-only mode")
	timeout := fs.Int("timeout", 0, "timeout in seconds")
	model := fs.String("model", "", "run this call with this model instead of the participant's own (see `parley models`)")
	effort := fs.String("effort", "", "effort tier for this call, for a harness that declares one (Claude Code: low, medium, high, xhigh, max)")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := parseFlagsFirst(fs, args); err != nil {
		return err
	}

	if *to == "" {
		return errors.New("missing --to")
	}
	if *contextFile == "-" && len(fs.Args()) == 0 {
		return errors.New("cannot read both the message and --context-file from stdin; pass the message as an argument")
	}
	msg := strings.Join(fs.Args(), " ")
	if msg == "" {
		raw, _ := io.ReadAll(os.Stdin)
		msg = string(raw)
	}
	if strings.TrimSpace(msg) == "" {
		return fmt.Errorf("empty message (--to %s)", *to)
	}
	ctxStr, err := contextFrom(*contextStr, *contextFile)
	if err != nil {
		return err
	}
	e, err := openEngine()
	if err != nil {
		return err
	}
	defer func() { _ = e.Shutdown() }()
	// Ctrl-C or a kill stops the harness too, instead of leaving it running.
	ctx, stop := signalContext()
	defer stop()
	res, err := e.Send(ctx, core.SendRequest{
		ConversationID: *in, To: *to, Message: msg, Context: ctxStr, Write: *write, TimeoutS: *timeout, Model: *model, Effort: *effort,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return jsonOut(res)
	}
	fmt.Println(strings.TrimSpace(res.Reply.Body))
	if res.Notice != "" {
		fmt.Fprintf(os.Stderr, "\n[notice: %s]\n", res.Notice)
	}
	if res.Conversation.Status == "closed" {
		fmt.Fprintf(os.Stderr, "\n[ephemeral conversation %s]\n", res.Conversation.ID)
	}
	return nil
}

func cmdOpen(args []string) error {
	fs := flag.NewFlagSet("open", flag.ContinueOnError)
	topic := fs.String("topic", "", "topic")
	contextStr := fs.String("context", "", "shared context")
	contextFile := fs.String("context-file", "", "read shared context from this file (- for stdin, max 256 KiB)")
	maxTurns := fs.Int("max-turns", 0, "refuse sends after this many turns (0 = no limit)")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := parseFlagsFirst(fs, args); err != nil {
		return err
	}
	if *topic == "" {
		*topic = strings.Join(fs.Args(), " ")
	}
	ctxStr, err := contextFrom(*contextStr, *contextFile)
	if err != nil {
		return err
	}
	e, err := openEngine()
	if err != nil {
		return err
	}
	defer func() { _ = e.Shutdown() }()
	view, err := e.Open(context.Background(), *topic, ctxStr, *maxTurns)
	if err != nil {
		return err
	}
	if *asJSON {
		return jsonOut(view)
	}
	fmt.Println(view.Markdown())
	return nil
}

func cmdRead(args []string) error {
	fs := flag.NewFlagSet("read", flag.ContinueOnError)
	offset := fs.Int("offset", 0, "skip this many messages")
	limit := fs.Int("limit", 0, "show at most this many messages")
	tail := fs.Int("tail", 0, "show only the last N messages")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := parseFlagsFirst(fs, args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("usage: parley read <id> [--tail N | --offset N] [--limit N] [--json]")
	}
	e, err := openEngine()
	if err != nil {
		return err
	}
	defer func() { _ = e.Shutdown() }()
	view, err := e.Read(context.Background(), fs.Arg(0))
	if err != nil {
		return err
	}
	if view, err = view.Page(*offset, *limit, *tail); err != nil {
		return err
	}
	if *asJSON {
		return jsonOut(view)
	}
	fmt.Println(view.Markdown())
	return nil
}

func cmdClose(args []string) error {
	fs := flag.NewFlagSet("close", flag.ContinueOnError)
	note := fs.String("note", "", "closing note")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := parseFlagsFirst(fs, args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("usage: parley close <id> [--note <text>]")
	}
	e, err := openEngine()
	if err != nil {
		return err
	}
	defer func() { _ = e.Shutdown() }()
	view, err := e.Close(context.Background(), fs.Arg(0), *note)
	if err != nil {
		return err
	}
	if *asJSON {
		return jsonOut(view)
	}
	fmt.Println(view.CloseSummary())
	return nil
}

func cmdCancel(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: parley cancel <id>")
	}
	e, err := openEngine()
	if err != nil {
		return err
	}
	defer func() { _ = e.Shutdown() }()
	turns, err := e.Cancel(context.Background(), args[0])
	if err != nil {
		return err
	}
	for _, t := range turns {
		fmt.Printf("cancel requested: %s, running since %s\n", t.Participant, t.StartedAt.Format(time.RFC3339))
	}
	fmt.Println("the sending process kills the harness within a second; a request the provider already received may still finish and be billed")
	return nil
}

func cmdList(args []string) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	limit := fs.Int("limit", 20, "how many")
	all := fs.Bool("all", false, "list conversations from every directory")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := parseFlagsFirst(fs, args); err != nil {
		return err
	}
	e, err := openEngine()
	if err != nil {
		return err
	}
	defer func() { _ = e.Shutdown() }()
	dir := ""
	if fs.NArg() > 1 {
		return errors.New("usage: parley list [--limit N] [--all] [dir]")
	}
	if fs.NArg() > 0 {
		dir = fs.Arg(0)
	}
	if *all && dir != "" {
		return errors.New("use either --all or a directory, not both")
	}
	var list []store.Conversation
	if *all {
		list, err = e.ListAll(context.Background(), *limit)
	} else {
		list, err = e.List(context.Background(), dir, *limit)
	}
	if err != nil {
		return err
	}
	if *asJSON {
		return jsonOut(list)
	}
	for i := range list {
		fmt.Printf("%s  %-7s %s\n", list[i].ID, list[i].Status, list[i].Topic)
	}
	return nil
}

func cmdModels(args []string) error {
	fs := flag.NewFlagSet("models", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "JSON output")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(fs.Output(), "usage: parley models <participant> [--json]")
		fs.PrintDefaults()
	}
	if err := parseFlagsFirst(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: parley models <participant> [--json]")
	}
	e, err := openEngine()
	if err != nil {
		return err
	}
	defer func() { _ = e.Shutdown() }()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if *asJSON {
		report, err := e.ModelReport(ctx, fs.Arg(0))
		if err != nil {
			return err
		}
		return jsonOut(report)
	}
	out, err := e.Models(ctx, fs.Arg(0))
	if err != nil {
		return err
	}
	fmt.Println(out)
	return nil
}

func cmdUsage(args []string) error {
	fs := flag.NewFlagSet("usage", flag.ContinueOnError)
	since := fs.String("since", "", "window: 24h, 7d or 2026-11-01 (default: all time)")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := parseFlagsFirst(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("usage: parley usage [--since 24h|7d|2026-11-01] [--json]")
	}
	e, err := openEngine()
	if err != nil {
		return err
	}
	defer func() { _ = e.Shutdown() }()
	from, err := core.ParseSince(*since, time.Now())
	if err != nil {
		return err
	}
	u, err := e.Usage(context.Background(), from)
	if err != nil {
		return err
	}
	if *asJSON {
		return jsonOut(u)
	}
	fmt.Println(u.Markdown())
	return nil
}

func cmdSession(args []string) error {
	if len(args) < 2 || args[0] != "reset" {
		return errors.New("usage: parley session reset <participant>")
	}
	e, err := openEngine()
	if err != nil {
		return err
	}
	defer func() { _ = e.Shutdown() }()
	if err := e.ResetSession(context.Background(), args[1], ""); err != nil {
		return err
	}
	fmt.Printf("session for %s cleared; the next turn starts with no prior context\n", args[1])
	return nil
}

func cmdHarnesses() error {
	for _, name := range harness.Names() {
		s, _ := harness.Known(name)
		status := "unverified"
		if s.Verified {
			status = "verified"
		}
		fmt.Printf("%-9s %-13s %-14s %s\n", name, s.Bin, status, s.Notes)
	}
	fmt.Println("\nto add one: a participant with an inline spec; the fields are in the README (Configuration)")
	return nil
}

type integration struct {
	name   string
	bin    string
	manual string
	apply  func(exe string) error
}

// integrations is the only place that knows a harness's MCP registration
// syntax. Everything else treats harnesses uniformly.
func integrations(exe string) []integration {
	return []integration{
		{
			name: "claude", bin: "claude",
			manual: fmt.Sprintf("claude mcp add --scope user parley -e PARLEY_IDENTITY=claude -- %s mcp", exe),
			apply: func(exe string) error {
				_ = exec.CommandContext(context.Background(), "claude", "mcp", "remove", "--scope", "user", "parley").Run()
				out, err := exec.CommandContext(context.Background(), "claude", "mcp", "add", "--scope", "user", "parley", "-e", "PARLEY_IDENTITY=claude", "--", exe, "mcp").CombinedOutput()
				if err != nil {
					return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
				}
				return nil
			},
		},
		{
			name: "opencode", bin: "opencode",
			manual: fmt.Sprintf("mcp.servers.parley = {type:local, command:[%q,\"mcp\"], environment:{PARLEY_IDENTITY:\"opencode\"}} in %s", exe, opencodeConfigPath()),
			apply:  func(exe string) error { return patchOpencode(opencodeConfigPath(), exe) },
		},
		{
			name: "codex", bin: "codex",
			manual: fmt.Sprintf("codex mcp add parley -- %s mcp", exe),
		},
		{
			name: "cursor", bin: "cursor-agent",
			manual: fmt.Sprintf("configure the MCP server by hand: command [%q,\"mcp\"]", exe),
		},
		{
			name: "pi", bin: "pi",
			manual: fmt.Sprintf("configure the MCP server by hand: command [%q,\"mcp\"]", exe),
		},
		{
			name: "hermes", bin: "hermes",
			manual: fmt.Sprintf("hermes mcp add, by hand: command [%q,\"mcp\"], env PARLEY_IDENTITY=hermes", exe),
		},
		{
			name: "omp", bin: "omp",
			manual: fmt.Sprintf("configure the MCP server by hand: command [%q,\"mcp\"], env PARLEY_IDENTITY=omp", exe),
		},
	}
}

func cmdUpdate(args []string) error {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	check := fs.Bool("check", false, "only report available versions")
	force := fs.Bool("force", false, "replace a development build too")
	if err := fs.Parse(args); err != nil {
		return err
	}

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	current := resolvedVersion()
	client := update.New("lucasvidela94", "parley")
	rel, err := client.Latest(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("current %s · latest %s\n", current, rel.Tag)

	if current == "dev" && !*force {
		fmt.Println("development build; run with --force to replace it")
		return nil
	}
	if !update.IsNewer(current, rel.Tag) {
		fmt.Println("already up to date")
		return nil
	}
	if *check {
		fmt.Printf("update available: %s (%s)\n", rel.Tag, rel.Asset)
		return nil
	}
	if err := client.Install(ctx, rel, exe); err != nil {
		return err
	}
	fmt.Printf("updated to %s (%s)\n", rel.Tag, exe)
	// This process still embeds the old skill; the new binary has the new one.
	out, err := exec.CommandContext(ctx, exe, "setup", "--skills").CombinedOutput()
	fmt.Print(string(out))
	if err != nil {
		return fmt.Errorf("binary updated, but the skill was not: %w (run `parley setup --skills`)", err)
	}
	return nil
}

func cmdSetup(args []string) error {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	write := fs.Bool("write", false, "apply the changes")
	skillsOnly := fs.Bool("skills", false, "only install the usage skill (what `update` runs)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *skillsOnly {
		installSkills(true)
		return nil
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	detected := config.Detect()

	fmt.Printf("config: %s\nstore:  %s\nbinary: %s\n", cfg.Path(), cfg.StorePath(), exe)
	if len(cfg.Participants) == 0 {
		fmt.Printf("no participants; harnesses found on PATH: %s\n", joinNames(detected))
	}
	if *write {
		if err := addDetected(cfg, detected); err != nil {
			return err
		}
	}
	fmt.Println()
	printParticipants(cfg)
	fmt.Println()
	printIntegrations(exe, *write)
	installSkills(*write)
	return nil
}

func addDetected(cfg config.Config, detected map[string]config.Participant) error {
	var added []string
	for name, p := range detected {
		if _, ok := cfg.Participants[name]; !ok {
			cfg.Participants[name] = p
			added = append(added, name)
		}
	}
	if len(added) == 0 {
		return nil
	}
	sort.Strings(added)
	if err := cfg.Save(); err != nil {
		return err
	}
	fmt.Printf("participants added: %s\n", strings.Join(added, ", "))
	return nil
}

func printParticipants(cfg config.Config) {
	for _, p := range sortedNames(cfg.Participants) {
		bin := ""
		if s, _, err := cfg.Spec(p); err == nil {
			bin = s.Bin
		}
		if _, err := exec.LookPath(bin); err == nil {
			fmt.Printf("  ok      %s (%s)\n", p, bin)
		} else {
			fmt.Printf("  missing %s (%s is not on PATH)\n", p, bin)
		}
	}
}

func printIntegrations(exe string, write bool) {
	for _, in := range integrations(exe) {
		if _, err := exec.LookPath(in.bin); err != nil {
			continue
		}
		fmt.Printf("%s: %s\n", in.name, in.manual)
		if !write || in.apply == nil {
			continue
		}
		if err := in.apply(exe); err != nil {
			fmt.Printf("  failed: %v\n", err)
		} else {
			fmt.Println("  configured")
		}
	}
}

func installSkills(write bool) {
	if write {
		res := installSkillFiles()
		for _, name := range slices.Sorted(maps.Keys(res)) {
			if err := res[name]; err != nil {
				fmt.Printf("skill %s: %v\n", name, err)
			} else {
				fmt.Printf("parley skill installed for %s\n", name)
			}
		}
		return
	}
	fmt.Println("parley skill: copied into the skill directory of every detected harness")
	fmt.Println("\n(nothing written; run `parley setup --write` to apply)")
}

func joinNames(m map[string]config.Participant) string {
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return "(none)"
	}
	return strings.Join(names, ", ")
}

func cmdProbe(args []string) error {
	fs := flag.NewFlagSet("probe", flag.ContinueOnError)
	prompt := fs.String("prompt", "reply with only: ok", "test prompt")
	viaStdin := fs.Bool("stdin", false, "send the prompt over stdin")
	timeout := fs.Int("timeout", 120, "timeout in seconds")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cmdArgs := fs.Args()
	if len(cmdArgs) == 0 {
		return errors.New("usage: parley probe [--stdin] -- <command...>")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(*timeout)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, cmdArgs[0], cmdArgs[1:]...)
	if *viaStdin {
		cmd.Stdin = strings.NewReader(*prompt)
	} else {
		cmd.Args = append(cmd.Args, *prompt)
	}
	out, err := cmd.Output()
	code := 0
	if err != nil {
		code = 1
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			fmt.Fprintf(os.Stderr, "exit %d\nstderr: %s\n", ee.ExitCode(), ee.Stderr)
		}
	}
	fmt.Printf("exit=%d bytes=%d\n", code, len(out))
	if err != nil && len(out) == 0 {
		return err
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	shapes := map[string]bool{}
	for _, line := range lines {
		var obj map[string]any
		if json.Unmarshal([]byte(line), &obj) == nil {
			keys := make([]string, 0, len(obj))
			for k := range obj {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			shapes["{"+strings.Join(keys, ",")+"}"] = true
		}
	}
	if len(shapes) > 0 {
		fmt.Println("shapes:")
		for s := range shapes {
			fmt.Println("  " + s)
		}
	}
	if len(lines) > 6 {
		lines = append(lines[:3], "…")
	}
	fmt.Println(strings.Join(lines, "\n"))
	return nil
}

// --- setup helpers ---------------------------------------------------------

func opencodeConfigPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = os.Getenv("HOME")
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "opencode", "opencode.json")
}

func patchOpencode(path, exe string) error {
	target := path
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		target = resolved
	}
	info, statErr := os.Stat(target)
	raw, err := os.ReadFile(target)
	existed := err == nil
	if os.IsNotExist(err) {
		raw = []byte("{}\n")
		err = nil
	}
	if err != nil {
		return err
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return fmt.Errorf("the config has a format I cannot touch without breaking it: %w", err)
	}
	if existed {
		if err := writeBackup(target, raw); err != nil {
			return err
		}
	}
	mcpSection, _ := cfg["mcp"].(map[string]any)
	if mcpSection == nil {
		mcpSection = map[string]any{}
		cfg["mcp"] = mcpSection
	}
	servers, _ := mcpSection["servers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
		mcpSection["servers"] = servers
	}
	entry, _ := servers["parley"].(map[string]any)
	if entry == nil {
		entry = map[string]any{"timeout": 600000}
	}
	entry["type"] = "local"
	entry["command"] = []any{exe, "mcp"}
	env, _ := entry["environment"].(map[string]any)
	if env == nil {
		env = map[string]any{}
	}
	if _, ok := env["PARLEY_IDENTITY"]; !ok {
		env["PARLEY_IDENTITY"] = "opencode"
	}
	entry["environment"] = env
	servers["parley"] = entry
	out, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	mode := os.FileMode(0o600)
	if statErr == nil {
		mode = info.Mode().Perm() // keep the mode of the file the user already owns
	}
	return writeFileAtomic(target, append(out, '\n'), mode)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".parley-tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func writeBackup(path string, raw []byte) error {
	target := path + ".bak"
	if _, err := os.Stat(target); err == nil {
		base := path + ".bak-" + time.Now().UTC().Format("20060102-150405")
		target = base
		for i := 1; ; i++ {
			if _, err := os.Stat(target); os.IsNotExist(err) {
				break
			}
			target = fmt.Sprintf("%s-%d", base, i)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return writeFileAtomic(target, raw, 0o600)
}

func sortedNames(m map[string]config.Participant) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// signalContext ends on SIGINT, SIGTERM or SIGHUP. The harness runs in its own
// process group, so a closed terminal reaches only parley; catching SIGHUP is
// what stops the harness then. A SIGKILL cannot be caught: a harness started by
// a killed parley keeps running.
func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
}

// parseFlagsFirst reorders flags before positionals, then parses them.
func parseFlagsFirst(fs *flag.FlagSet, args []string) error {
	ordered, err := flagsFirst(fs, args)
	if err != nil {
		return err
	}
	return fs.Parse(ordered)
}

// flagsFirst moves flags ahead of the positional arguments, so
// `parley close <id> --note x` parses the note instead of silently dropping it:
// the flag package stops at the first positional.
func flagsFirst(fs *flag.FlagSet, args []string) ([]string, error) {
	var flags, rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			rest = append(rest, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			rest = append(rest, a)
			continue
		}
		flags = append(flags, a)
		name := strings.TrimLeft(a, "-")
		if strings.Contains(name, "=") {
			continue
		}
		f := fs.Lookup(name)
		if f == nil {
			continue // unknown: Parse reports it
		}
		if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
			continue
		}
		rest := args[i+1:]
		if len(rest) == 0 {
			// Do not let the "--" sentinel become this flag's value.
			return nil, fmt.Errorf("flag needs an argument: %s", a)
		}
		flags = append(flags, rest[0])
		i++
	}
	// "--" keeps a positional that starts with "-" from being read as a flag.
	return append(append(flags, "--"), rest...), nil
}

func jsonOut(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// modelLabel says what the participant will run: the configured model, or an
// honest "not pinned" plus the last model the harness actually reported.
func modelLabel(p map[string]string) string {
	if p["model"] != "" {
		return p["model"]
	}
	label := "(harness default, not pinned)"
	if p["last_reported"] != "" {
		label += " · last reported " + p["last_reported"] + " (" + p["last_reported_at"] + ")"
	}
	return label
}
