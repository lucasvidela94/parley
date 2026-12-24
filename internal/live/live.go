// Package live is the thin dispatcher from parley's MCP server to the external
// parley-live adapter. It knows the adapter's CLI, not a terminal environment.
package live

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Receipt mirrors the adapter's JSON receipt.
type Receipt struct {
	Target       string   `json:"target"`
	Environment  string   `json:"environment"`
	Address      string   `json:"address,omitempty"`
	Name         string   `json:"name,omitempty"`
	Pane         string   `json:"pane,omitempty"`
	Agent        string   `json:"agent,omitempty"`
	Cwd          string   `json:"cwd,omitempty"`
	Sessions     []string `json:"sessions,omitempty"`
	Foreground   string   `json:"foreground,omitempty"`
	StatusAtSend string   `json:"status_at_send,omitempty"`
	Turn         uint64   `json:"turn,omitempty"`
	Decision     string   `json:"decision"`
	Delivered    string   `json:"delivered"`
	Why          string   `json:"why,omitempty"`
	Reply        bool     `json:"reply"`
	Answer       string   `json:"answer,omitempty"`
	Body         string   `json:"body,omitempty"`
	Warning      string   `json:"warning,omitempty"`
	ElapsedMS    int64    `json:"elapsed_ms"`
}

type AskRequest struct {
	Target   string
	Question string
	Env      string
	Session  string
	TimeoutS int
}

func Bin() (string, error) {
	if p := os.Getenv("PARLEY_LIVE_BIN"); p != "" {
		return p, nil
	}
	p, err := exec.LookPath("parley-live")
	if err != nil {
		return "", errors.New("parley-live is not installed; install github.com/lucasvidela94/parley-live or set PARLEY_LIVE_BIN")
	}
	return p, nil
}

func Available() bool {
	bin, err := Bin()
	if err != nil {
		return false
	}
	_, err = exec.LookPath(bin)
	return err == nil
}

func run(ctx context.Context, bin string, args []string) ([]byte, []byte, int, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	if err == nil {
		return out.Bytes(), errb.Bytes(), 0, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return out.Bytes(), errb.Bytes(), exit.ExitCode(), nil
	}
	return out.Bytes(), errb.Bytes(), -1, err
}

// List returns the adapter's JSON list, pretty-printed.
func List(ctx context.Context, env, session string) (string, error) {
	bin, err := Bin()
	if err != nil {
		return "", err
	}
	args := []string{"list", "--json"}
	if env != "" {
		args = append(args, "--env", env)
	}
	if session != "" {
		args = append(args, "--session", session)
	}
	out, errb, code, err := run(ctx, bin, args)
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", fmt.Errorf("parley-live list: %s", tail(errb))
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, out, "", "  ") == nil {
		return strings.TrimSpace(pretty.String()), nil
	}
	return strings.TrimSpace(string(out)), nil
}

// Ask writes the inline question to a temp file, calls the adapter, and returns
// its receipt. A refusal (exit 1 with a receipt) is a result, not an error.
func Ask(ctx context.Context, req AskRequest) (Receipt, error) {
	if strings.TrimSpace(req.Question) == "" {
		return Receipt{}, errors.New("missing question")
	}
	bin, err := Bin()
	if err != nil {
		return Receipt{}, err
	}
	qname, aname, cleanup, err := writeAskFiles(req.Question)
	if err != nil {
		return Receipt{}, err
	}
	defer cleanup()

	out, errb, code, err := run(ctx, bin, askArgs(req, qname, aname))
	if err != nil {
		_ = os.Remove(aname)
		return Receipt{}, err
	}
	r, err := parseAsk(out, errb, code)
	if err != nil {
		_ = os.Remove(aname)
		return Receipt{}, err
	}
	if !r.Reply {
		_ = os.Remove(aname)
		return r, nil
	}
	if r.Body == "" {
		r.Body = answerBody(aname)
	}
	if r.Answer == "" {
		r.Answer = aname
	}
	return r, nil
}

func writeAskFiles(question string) (qname, aname string, cleanup func(), err error) {
	q, err := os.CreateTemp("", "parley-live-question-*.md")
	if err != nil {
		return "", "", nil, err
	}
	qname = q.Name()
	cleanup = func() { _ = os.Remove(qname) }
	if _, err := q.WriteString(question); err != nil {
		_ = q.Close()
		cleanup()
		return "", "", nil, err
	}
	if err := q.Close(); err != nil {
		cleanup()
		return "", "", nil, err
	}
	a, err := os.CreateTemp("", "parley-live-answer-*.md")
	if err != nil {
		cleanup()
		return "", "", nil, err
	}
	aname = a.Name()
	if err := a.Close(); err != nil {
		_ = os.Remove(aname)
		cleanup()
		return "", "", nil, err
	}
	return qname, aname, cleanup, nil
}

func askArgs(req AskRequest, qname, aname string) []string {
	timeout := req.TimeoutS
	if timeout <= 0 {
		timeout = 120
	}
	args := []string{"ask", "--json", "--question", qname, "--answer", aname, "--timeout", fmt.Sprint(timeout)}
	if req.Env != "" {
		args = append(args, "--env", req.Env)
	}
	if req.Session != "" {
		args = append(args, "--session", req.Session)
	}
	return append(args, req.Target)
}

func parseAsk(out, errb []byte, code int) (Receipt, error) {
	var r Receipt
	if json.Unmarshal(out, &r) != nil || (code != 0 && code != 1) {
		msg := strings.TrimSpace(string(errb))
		if msg == "" {
			msg = strings.TrimSpace(string(out))
		}
		return Receipt{}, fmt.Errorf("parley-live ask: %s", msg)
	}
	return r, nil
}

func answerBody(path string) string {
	body, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(body))
}

func tail(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) <= 1200 {
		return s
	}
	return "…" + s[len(s)-1200:]
}
