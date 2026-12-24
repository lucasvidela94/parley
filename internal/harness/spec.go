package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Reply is what a harness returns for one turn.
type Reply struct {
	Text      string
	SessionID string
	CostUSD   float64
	// InputTokens and OutputTokens are what the harness reported for the turn,
	// 0 when it said nothing. They are not normalised across harnesses.
	InputTokens      int
	OutputTokens     int
	CacheReadTokens  int
	CacheWriteTokens int
	// Model is what the harness says it ran, when its output says so. Empty
	// means unknown, never a guess.
	Model string
	Raw   string
}

// Options are per-call knobs. SessionID is only used when the spec takes the
// session as an argument. Args is extra argv from the participant's config.
type Options struct {
	Model     string
	Effort    string
	Dir       string
	ReadOnly  bool
	SessionID string
	Env       []string
	Args      []string
}

// Spec describes how to drive one CLI agent. Everything that varies between
// harnesses lives here; the adapter code is shared.
type Spec struct {
	Bin      string   `json:"bin"`
	Start    []string `json:"start"`
	Continue []string `json:"continue,omitempty"`

	// Prompt is "arg" (appended to argv) or "stdin".
	Prompt string `json:"prompt"`
	// Session is "arg" (we mint an id and substitute {session}), "output:<path>"
	// (read it from the reply) or "none" (no continuity).
	Session string `json:"session"`

	// Output is "text", "json" or "jsonl".
	Output string `json:"output"`
	// TextPath is a dotted path inside the object that holds the answer. A
	// segment ending in "[]" walks an array and joins what it finds
	// ("message.content[].text"); the other *_path fields accept it too.
	TextPath string `json:"text_path,omitempty"`
	// TextFilterPath/TextFilterEquals keep only lines whose field matches
	// (jsonl). E.g. type == "text".
	TextFilterPath   string `json:"text_filter_path,omitempty"`
	TextFilterEquals string `json:"text_filter_equals,omitempty"`
	// ErrorPath holds a non-empty error message; ErrorEventType marks a whole
	// line as a failure; ErrorBoolPath holds a true value on failure.
	ErrorPath      string `json:"error_path,omitempty"`
	ErrorEventType string `json:"error_event_type,omitempty"`
	ErrorBoolPath  string `json:"error_bool_path,omitempty"`
	// CostPath, InputUsagePath and OutputUsagePath locate the turn's cost and
	// token counts. In jsonl output every line that has the field counts and the
	// values add up (opencode reports one per step); in json there is one object.
	CostPath            string `json:"cost_path,omitempty"`
	InputUsagePath      string `json:"input_tokens_path,omitempty"`
	OutputUsagePath     string `json:"output_tokens_path,omitempty"`
	CacheReadUsagePath  string `json:"cache_read_tokens_path,omitempty"`
	CacheWriteUsagePath string `json:"cache_write_tokens_path,omitempty"`
	CostCumulative      bool   `json:"cost_cumulative,omitempty"`
	// ErrorHints maps a fragment of the CLI's failure text to advice appended to
	// the error when the command fails with it.
	ErrorHints map[string]string `json:"error_hints,omitempty"`
	// ErrorKinds maps a fragment of that same text to a stable kind the caller
	// can act on: quota, auth, trust or rate_limit. Only fragments seen in real
	// output belong here; an unclassified failure stays unclassified.
	ErrorKinds map[string]string `json:"error_kinds,omitempty"`
	// ModelKeysPath is a dotted path to an object whose keys are the model ids
	// the turn used (claude's modelUsage). json output only.
	ModelKeysPath            string   `json:"model_keys_path,omitempty"`
	SessionModelArgs         []string `json:"session_model_args,omitempty"`
	SessionModelPath         string   `json:"session_model_path,omitempty"`
	SessionModelProviderPath string   `json:"session_model_provider_path,omitempty"`

	ModelArgs []string `json:"model_args,omitempty"`
	// EffortArgs is argv appended when the call asks for an effort tier;
	// {effort} is substituted. Efforts lists the values the CLI accepts, so a
	// typo fails before a turn. A harness that encodes the tier in the model id
	// declares neither: parley does not compose ids.
	EffortArgs []string `json:"effort_args,omitempty"`
	Efforts    []string `json:"efforts,omitempty"`
	// ModelsArgs is the argv that makes the CLI print the models it accepts.
	// parley shows that output untouched; it never parses model ids.
	ModelsArgs   []string          `json:"models_args,omitempty"`
	ReadOnlyArgs []string          `json:"read_only_args,omitempty"`
	WriteArgs    []string          `json:"write_args,omitempty"`
	ReadOnlyEnv  map[string]string `json:"read_only_env,omitempty"`
	ReadOnlyNote string            `json:"read_only_note,omitempty"`

	Verified bool   `json:"verified,omitempty"`
	Notes    string `json:"notes,omitempty"`
}

func (s Spec) MarshalJSON() ([]byte, error) {
	type plain Spec
	raw, err := json.Marshal(plain(s))
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	keepEmptySlice := map[string][]string{
		"start": s.Start, "continue": s.Continue, "session_model_args": s.SessionModelArgs,
		"model_args": s.ModelArgs, "effort_args": s.EffortArgs, "efforts": s.Efforts,
		"models_args": s.ModelsArgs, "read_only_args": s.ReadOnlyArgs, "write_args": s.WriteArgs,
	}
	for name, list := range keepEmptySlice {
		if list != nil && len(list) == 0 {
			fields[name] = json.RawMessage("[]")
		}
	}
	keepEmptyMap := map[string]map[string]string{
		"error_hints": s.ErrorHints, "error_kinds": s.ErrorKinds, "read_only_env": s.ReadOnlyEnv,
	}
	for name, m := range keepEmptyMap {
		if m != nil && len(m) == 0 {
			fields[name] = json.RawMessage("{}")
		}
	}
	return json.Marshal(fields)
}

// EnforcesReadOnly reports whether the spec has a flag that stops the harness
// from editing. Without one, read-only is only a line in the prompt.
func (s Spec) EnforcesReadOnly() bool { return len(s.ReadOnlyArgs) > 0 }

// SupportsContinuity reports whether the spec can add a turn to an existing
// session.
func (s Spec) SupportsContinuity() bool {
	return s.Session != "" && s.Session != "none" && len(s.Continue) > 0
}

// Known returns a copy of a built-in harness spec.
func Known(name string) (Spec, bool) {
	s, ok := profiles[name]
	return s, ok
}

// Names lists the built-in harness names, in a stable order.
func Names() []string {
	return []string{"claude", "opencode", "codex", "cursor", "pi", "hermes", "omp"}
}

const opencodeReadOnlyConfig = `{"agents":{"parley-readonly":{"mode":"primary","permissions":[{"action":"*","resource":"*","effect":"deny"},{"action":"read","resource":"*","effect":"allow"},{"action":"grep","resource":"*","effect":"allow"},{"action":"glob","resource":"*","effect":"allow"},{"action":"read","resource":"*.env","effect":"deny"},{"action":"read","resource":"*.env.*","effect":"deny"}]}}}`

var profiles = map[string]Spec{
	"claude": {
		Bin: "claude",
		// Verified against claude 2.1.305: -p --output-format json returns
		// {result, session_id, is_error, total_cost_usd}.
		Start:               []string{"-p", "--session-id", "{session}", "--output-format", "json"},
		Continue:            []string{"-p", "--resume", "{session}", "--output-format", "json"},
		Prompt:              "stdin",
		Session:             "arg",
		Output:              "json",
		TextPath:            "result",
		ErrorPath:           "error",
		ErrorBoolPath:       "is_error",
		CostPath:            "total_cost_usd",
		CostCumulative:      true,
		InputUsagePath:      "usage.input_tokens",
		OutputUsagePath:     "usage.output_tokens",
		CacheReadUsagePath:  "usage.cache_read_input_tokens",
		CacheWriteUsagePath: "usage.cache_creation_input_tokens",
		ModelKeysPath:       "modelUsage",
		ModelArgs:           []string{"--model", "{model}"},
		ReadOnlyArgs:        []string{"--permission-mode", "plan", "--tools", "Read,Grep,Glob", "--strict-mcp-config"},
		ReadOnlyNote:        "no edit, shell or MCP tools; canary passed 2026-12-24, hooks unverified",
		ErrorKinds: map[string]string{
			"usage limit":                        "quota",
			"credit balance":                     "quota",
			"payment is past due":                "auth",
			"oauth_not_allowed_for_organization": "auth",
		},
		EffortArgs: []string{"--effort", "{effort}"},
		Efforts:    []string{"low", "medium", "high", "xhigh", "max"},
		Verified:   true,
		Notes:      "session id must be a UUID; parley mints one; --effort and its values are verified against 2.1.322's help and an accepted run, but the turn did not complete on the machine of record (the account's payment was past due), so the tier's effect is unproven",
	},
	"opencode": {
		Bin: "opencode",
		// Verified against opencode 2.1.4: --format json emits NDJSON events
		// carrying sessionID and parts.
		Start:            []string{"run", "--standalone", "--format", "json"},
		Continue:         []string{"run", "--standalone", "--session", "{session}", "--format", "json"},
		Prompt:           "arg",
		Session:          "output:sessionID",
		Output:           "jsonl",
		TextPath:         "part.text",
		TextFilterPath:   "type",
		TextFilterEquals: "text",
		ErrorEventType:   "error",
		// One step_finish per model call; a turn with tools has several.
		CostPath:                 "part.cost",
		InputUsagePath:           "part.tokens.input",
		OutputUsagePath:          "part.tokens.output",
		ModelArgs:                []string{"--model", "{model}"},
		ModelsArgs:               []string{"models"},
		SessionModelArgs:         []string{"session", "export", "{session}"},
		SessionModelPath:         "messages[].model.id",
		SessionModelProviderPath: "messages[].model.providerID",
		ReadOnlyArgs:             []string{"--agent", "parley-readonly"},
		ReadOnlyEnv:              map[string]string{"OPENCODE_CONFIG_CONTENT": opencodeReadOnlyConfig},
		ReadOnlyNote:             "no edit, shell or MCP tools; canary passed 2026-12-24",
		Verified:                 true,
		Notes:                    "standalone run keeps PARLEY_* in the parley mcp child and kills its tree on cancel; no MCP server mode",
	},
	"codex": {
		Bin:              "codex",
		Start:            []string{"exec", "--json", "--skip-git-repo-check"},
		Continue:         []string{"exec", "resume", "{session}", "--json", "--skip-git-repo-check"},
		Prompt:           "stdin",
		Session:          "output:thread_id",
		Output:           "jsonl",
		TextPath:         "item.text",
		TextFilterPath:   "item.type",
		TextFilterEquals: "agent_message",
		ErrorEventType:   "turn.failed",
		ErrorPath:        "error.message",
		InputUsagePath:   "usage.input_tokens",
		OutputUsagePath:  "usage.output_tokens",
		ModelArgs:        []string{"-m", "{model}"},
		// `exec resume` has no --sandbox flag; the config override works on
		// both `exec` and `exec resume`.
		ReadOnlyArgs: []string{"-c", `sandbox_mode="read-only"`},
		ReadOnlyNote: "filesystem writes blocked by the sandbox; MCP not covered",
		Verified:     true,
		Notes:        "verified against codex-cli 0.163.0: thread.started carries thread_id, item.completed/agent_message the text, and exec resume keeps the thread; the turn.failed event was not forced",
	},
	"cursor": {
		Bin:             "cursor-agent",
		Start:           []string{"-p", "--output-format", "json"},
		Continue:        []string{"-p", "--output-format", "json", "--resume", "{session}"},
		Prompt:          "arg",
		Session:         "output:session_id",
		Output:          "json",
		TextPath:        "result",
		ErrorBoolPath:   "is_error",
		InputUsagePath:  "usage.inputTokens",
		OutputUsagePath: "usage.outputTokens",
		ErrorHints: map[string]string{
			"Workspace Trust Required": `run cursor-agent once in that directory and accept the prompt, or add "args": ["--trust"] to the participant`,
		},
		ErrorKinds: map[string]string{
			"Workspace Trust Required": "trust",
			"usage limit":              "quota",
		},
		ModelArgs:    []string{"--model", "{model}"},
		ModelsArgs:   []string{"--list-models"},
		ReadOnlyArgs: []string{"--mode", "plan"},
		ReadOnlyNote: "no edit; shell unverified",
		Verified:     true,
		Notes:        "verified against 2026.10.19-6bbf2c4: result carries the text, session_id the session, --resume keeps it, --mode plan is accepted; the working directory must be trusted or the CLI refuses to start with \"Workspace Trust Required\": run `cursor-agent` there once and accept, or give the participant \"args\": [\"--trust\"] (parley never adds --trust itself)",
	},
	"pi": {
		Bin: "pi",
		// --mode json streams the whole turn as JSONL. The answer is the text
		// parts of the assistant message in turn_end, and a failure arrives as
		// stopReason "error" with errorMessage and exit 0.
		Start:            []string{"-p", "--mode", "json", "--session-id", "{session}"},
		Continue:         []string{"-p", "--mode", "json", "--session-id", "{session}"},
		Prompt:           "arg",
		Session:          "arg",
		Output:           "jsonl",
		TextPath:         "message.content[].text",
		TextFilterPath:   "type",
		TextFilterEquals: "turn_end",
		ErrorPath:        "message.errorMessage",
		InputUsagePath:   "message.usage.input",
		OutputUsagePath:  "message.usage.output",
		CostPath:         "message.usage.cost.total",
		ModelArgs:        []string{"--model", "{model}"},
		ModelsArgs:       []string{"--list-models"},
		ReadOnlyArgs:     []string{"--no-tools"},
		ReadOnlyNote:     "no tools (unverified)",
		Verified:         false,
		Notes:            "flags and the error shape verified against pi 1.3.0 (a 401 arrives as turn_end with stopReason error and exit 0); the success shape (assistant content[] of text parts) comes from pi's docs/message-types.md because every provider on the probing machine was failing, so it has not been seen live",
	},
	"hermes": {
		Bin: "hermes",
		// The prompt sits right after -q; flags parley appends land after it.
		Start:            []string{"chat", "-Q", "--format", "stream-json", "-q", "{prompt}"},
		Continue:         []string{"chat", "-Q", "--format", "stream-json", "--resume", "{session}", "-q", "{prompt}"},
		Prompt:           "arg",
		Session:          "output:session_id",
		Output:           "jsonl",
		TextPath:         "text",
		TextFilterPath:   "type",
		TextFilterEquals: "result",
		ErrorPath:        "error",
		ModelArgs:        []string{"-m", "{model}"},
		// The safe toolset (web, vision, image_gen) is the only one without
		// file writes or a terminal. It also has no file reads: the file
		// toolset bundles read_file with write_file and patch.
		ReadOnlyArgs: []string{"-t", "safe"},
		ReadOnlyNote: "no files (unverified)",
		Verified:     true,
		Notes:        "verified against hermes 0.21.4: stream-json result event carries text, session_id and error, --resume keeps the conversation; read-only (-t safe) cannot read files, so override read_only_args per participant if a reviewer must see the repo",
	},
	"omp": {
		Bin: "omp",
		// omp's json mode has pi's shape and is the only mode that reports a
		// session id (the "id" of the session header); --resume takes it back.
		Start:            []string{"-p", "--mode", "json"},
		Continue:         []string{"-p", "--mode", "json", "--resume", "{session}"},
		Prompt:           "arg",
		Session:          "output:id",
		Output:           "jsonl",
		TextPath:         "message.content[].text",
		TextFilterPath:   "type",
		TextFilterEquals: "turn_end",
		ErrorPath:        "message.errorMessage",
		InputUsagePath:   "message.usage.input",
		OutputUsagePath:  "message.usage.output",
		CostPath:         "message.usage.cost.total",
		ModelArgs:        []string{"--model", "{model}"},
		ReadOnlyArgs:     []string{"--no-tools"},
		ReadOnlyNote:     "no tools (unverified)",
		Verified:         false,
		Notes:            "verified against omp 18.13.0 only as far as the session header (its id) and the error shape (turn_end with stopReason error, exit 1) go; the success shape is assumed to match pi's because the provider was returning 429, and --resume with that id was not exercised on a successful turn",
	},
}

// Render builds argv: the start or continue command (cont), then the
// permission flags (ReadOnlyArgs or WriteArgs), the model flags when a model is
// set, the participant's extra args, and the prompt last when the spec puts it
// on argv.
func (s Spec) Render(cont bool, prompt string, o Options) []string {
	src := s.Start
	if cont {
		src = s.Continue
	}
	src = append([]string{}, src...)
	if o.ReadOnly {
		src = append(src, s.ReadOnlyArgs...)
	} else {
		src = append(src, s.WriteArgs...)
	}
	if o.Model != "" {
		src = append(src, s.ModelArgs...)
	}
	if o.Effort != "" {
		src = append(src, s.EffortArgs...)
	}
	src = append(src, o.Args...)

	out := make([]string, 0, len(src)+1)
	sawPrompt := false
	for _, a := range src {
		if strings.Contains(a, "{prompt}") {
			sawPrompt = true
		}
		a = strings.ReplaceAll(a, "{session}", o.SessionID)
		a = strings.ReplaceAll(a, "{model}", o.Model)
		a = strings.ReplaceAll(a, "{effort}", o.Effort)
		a = strings.ReplaceAll(a, "{dir}", o.Dir)
		a = strings.ReplaceAll(a, "{prompt}", prompt)
		out = append(out, a)
	}
	if s.Prompt == "arg" && !sawPrompt {
		out = append(out, prompt)
	}
	return out
}

// Parse turns raw stdout into a Reply.
func (s Spec) Parse(stdout string) (Reply, error) {
	rep := Reply{Raw: stdout}
	switch s.Output {
	case "text":
		rep.Text = strings.TrimSpace(stdout)
		if rep.Text == "" {
			return rep, errors.New("reply has no text (stdout empty)")
		}
		return rep, nil
	case "json":
		return s.parseJSON(stdout)
	case "jsonl":
		return s.parseJSONL(stdout)
	default:
		return rep, fmt.Errorf("unknown output: %q", s.Output)
	}
}

func (s Spec) parseJSON(stdout string) (Reply, error) {
	rep := Reply{Raw: stdout}
	var obj map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &obj); err != nil {
		return rep, fmt.Errorf("reply is not JSON: %w", err)
	}
	if err := s.checkError(obj); err != nil {
		return rep, err
	}
	rep.Text = strings.TrimSpace(strAt(obj, s.TextPath))
	rep.SessionID = s.sessionFrom(obj)
	if s.CostPath != "" {
		rep.CostUSD, _ = floatAt(obj, s.CostPath)
	}
	s.addTokens(&rep, obj)
	rep.Model = keysAt(obj, s.ModelKeysPath)
	if rep.Text == "" {
		return rep, fmt.Errorf("reply has no text (%s empty)", s.TextPath)
	}
	return rep, nil
}

func (s Spec) parseJSONL(stdout string) (Reply, error) {
	rep := Reply{Raw: stdout}
	var parts []string
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			continue
		}
		if s.ErrorEventType != "" && strAt(obj, "type") == s.ErrorEventType {
			return rep, fmt.Errorf("event %s: %s", s.ErrorEventType, line)
		}
		if err := s.checkError(obj); err != nil {
			return rep, err
		}
		if rep.SessionID == "" {
			rep.SessionID = s.sessionFrom(obj)
		}
		s.addUsage(&rep, obj)
		if s.TextFilterPath != "" && strAt(obj, s.TextFilterPath) != s.TextFilterEquals {
			continue
		}
		if txt := strAt(obj, s.TextPath); txt != "" {
			parts = append(parts, txt)
		}
	}
	rep.Text = strings.TrimSpace(strings.Join(parts, "\n"))
	if rep.Text == "" {
		return rep, fmt.Errorf("reply has no text (%s empty)", s.TextPath)
	}
	return rep, nil
}

// addTokens adds the token counts found in obj to rep.
func (s Spec) addTokens(rep *Reply, obj map[string]any) {
	if n, ok := floatAt(obj, s.InputUsagePath); ok {
		rep.InputTokens += int(n)
	}
	if n, ok := floatAt(obj, s.OutputUsagePath); ok {
		rep.OutputTokens += int(n)
	}
	if n, ok := floatAt(obj, s.CacheReadUsagePath); ok {
		rep.CacheReadTokens += int(n)
	}
	if n, ok := floatAt(obj, s.CacheWriteUsagePath); ok {
		rep.CacheWriteTokens += int(n)
	}
}

// addUsage adds the cost and tokens found in one jsonl line to rep.
func (s Spec) addUsage(rep *Reply, obj map[string]any) {
	if c, ok := floatAt(obj, s.CostPath); ok {
		rep.CostUSD += c
	}
	s.addTokens(rep, obj)
}

func (s Spec) checkError(obj map[string]any) error {
	if msg := strAt(obj, s.ErrorPath); msg != "" {
		return errors.New(msg)
	}
	if b, ok := boolAt(obj, s.ErrorBoolPath); ok && b {
		return errors.New("the harness reported an error")
	}
	return nil
}

func (s Spec) sessionFrom(obj map[string]any) string {
	if !strings.HasPrefix(s.Session, "output:") {
		return ""
	}
	return strAt(obj, strings.TrimPrefix(s.Session, "output:"))
}

// all returns every value a dotted path reaches. A segment ending in "[]"
// walks each element of the array under that key, so "message.content[].text"
// yields the text of every part; a missing key or a non-array drops that branch.
func all(obj map[string]any, path string) []any {
	if path == "" {
		return nil
	}
	cur := []any{obj}
	for _, key := range strings.Split(path, ".") {
		walk, isArray := strings.CutSuffix(key, "[]")
		var next []any
		for _, c := range cur {
			m, ok := c.(map[string]any)
			if !ok {
				continue
			}
			v, ok := m[walk]
			if !ok {
				continue
			}
			if !isArray {
				next = append(next, v)
				continue
			}
			if arr, ok := v.([]any); ok {
				next = append(next, arr...)
			}
		}
		cur = next
	}
	return cur
}

func at(obj map[string]any, path string) (any, bool) {
	vs := all(obj, path)
	if len(vs) == 0 {
		return nil, false
	}
	return vs[0], true
}

// strAt returns the string at path; when the path walks an array it joins the
// strings of every element, and non-strings are skipped.
func strAt(obj map[string]any, path string) string {
	var b strings.Builder
	for _, v := range all(obj, path) {
		if s, ok := v.(string); ok {
			b.WriteString(s)
		}
	}
	return b.String()
}

func lastStrAt(obj map[string]any, path string) string {
	var out string
	for _, v := range all(obj, path) {
		if s, ok := v.(string); ok && s != "" {
			out = s
		}
	}
	return out
}

// keysAt joins the sorted keys of the object at path; empty when there is none.
func keysAt(obj map[string]any, path string) string {
	v, ok := at(obj, path)
	if !ok {
		return ""
	}
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ", ")
}

// boolAt reports whether the path holds a true value; found says whether it
// held a bool at all. Through an array, any true element wins.
func boolAt(obj map[string]any, path string) (value, found bool) {
	for _, v := range all(obj, path) {
		if b, ok := v.(bool); ok {
			found = true
			value = value || b
		}
	}
	return value, found
}

func floatAt(obj map[string]any, path string) (float64, bool) {
	v, ok := at(obj, path)
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return n, true
	case string:
		f, err := strconv.ParseFloat(n, 64)
		return f, err == nil
	}
	return 0, false
}
