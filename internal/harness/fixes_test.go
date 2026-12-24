package harness

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestReadOnlyEnvIsAppliedOnlyToReadOnlyTurns(t *testing.T) {
	spec := Spec{
		Bin:          os.Args[0],
		Start:        []string{"x"},
		Prompt:       "arg",
		Output:       "text",
		ReadOnlyArgs: []string{"--ro"},
		ReadOnlyEnv:  map[string]string{"PARLEY_TEST_OUT": "ro-env"},
	}
	base := []string{"PARLEY_TEST_CHILD=1", "PARLEY_TEST_OUT=base-env"}
	rep, err := NewCLI(spec).Start(context.Background(), "q", Options{ReadOnly: true, Env: base})
	if err != nil || rep.Text != "ro-env" {
		t.Fatalf("read-only env not applied: %q %v", rep.Text, err)
	}
	rep, err = NewCLI(spec).Start(context.Background(), "q", Options{ReadOnly: false, Env: base})
	if err != nil || rep.Text != "base-env" {
		t.Fatalf("read-only env leaked into a write turn: %q %v", rep.Text, err)
	}
}

func TestFailureKeepsTheOpenCodeErrorEventBody(t *testing.T) {
	s, _ := Known("opencode")
	stdout := `{"type":"error","error":{"name":"APIError","data":{"message":"rate limited for this provider"}}}`
	err := s.failure(errors.New("exit status 1"), stdout, "")
	if !strings.Contains(err.Error(), "rate limited for this provider") {
		t.Fatalf("the error event body was discarded: %v", err)
	}
}

func TestOpenCodeRunsStandaloneWithADenyByDefaultReadOnlyAgent(t *testing.T) {
	s, _ := Known("opencode")
	for _, argv := range [][]string{s.Start, s.Continue} {
		if !slices.Contains(argv, "--standalone") {
			t.Fatalf("opencode argv must run standalone so PARLEY_* reaches its MCP child: %v", argv)
		}
	}
	if !slices.Contains(s.ReadOnlyArgs, "parley-readonly") {
		t.Fatalf("read-only must use the parley-readonly agent: %v", s.ReadOnlyArgs)
	}
	cfg := s.ReadOnlyEnv["OPENCODE_CONFIG_CONTENT"]
	if !strings.Contains(cfg, "parley-readonly") || !strings.Contains(cfg, `"effect":"deny"`) {
		t.Fatalf("missing deny-by-default agent config: %q", cfg)
	}
	if s.ReadOnlyNote == "" {
		t.Fatal("an honest read-only note is required")
	}
}

func TestClaudeReadOnlyOnlyExposesReadGrepGlob(t *testing.T) {
	s, _ := Known("claude")
	joined := strings.Join(s.ReadOnlyArgs, " ")
	for _, want := range []string{"--permission-mode plan", "--tools Read,Grep,Glob", "--strict-mcp-config"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("%q missing from %v", want, s.ReadOnlyArgs)
		}
	}
	if s.ReadOnlyNote == "" {
		t.Fatal("an honest read-only note is required")
	}
}
