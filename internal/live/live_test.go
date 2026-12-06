package live

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fakeAdapter = `#!/bin/sh
case "$1" in
list)
  printf '[{"environment":"hc","address":"t1","agent":"opencode","status":"idle"}]\n'
  exit 0 ;;
ask)
  printf '%s\n' "$*" >> "${FAKE_CALLS:-/dev/null}"
  answer=""; prev=""
  for a in "$@"; do
    [ "$prev" = "--answer" ] && answer="$a"
    prev="$a"
  done
  if [ -n "$answer" ]; then printf 'OK\n' > "$answer"; fi
  if [ -n "${FAKE_REFUSE:-}" ]; then
    printf '{"target":"t1","environment":"hc","decision":"held","delivered":"no","reply":false,"why":"status=working"}\n'
    exit 1
  fi
  printf '{"target":"t1","environment":"hc","delivered":"yes","decision":"eligible","reply":true,"body":"OK","elapsed_ms":42}\n'
  exit 0 ;;
*) exit 2 ;;
esac
`

func fakeBin(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "parley-live")
	if err := os.WriteFile(path, []byte(fakeAdapter), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PARLEY_LIVE_BIN", path)
	return path
}

func TestAsk(t *testing.T) {
	fakeBin(t)
	calls := filepath.Join(t.TempDir(), "calls")
	t.Setenv("FAKE_CALLS", calls)
	receipt, err := Ask(context.Background(), AskRequest{Target: "t1", Question: "what changed?"})
	if err != nil {
		t.Fatal(err)
	}
	if !receipt.Reply || receipt.Delivered != "yes" || receipt.Body != "OK" {
		t.Fatalf("%+v", receipt)
	}
	if receipt.Answer == "" {
		t.Fatal("answer path is empty")
	}
	if body, err := os.ReadFile(receipt.Answer); err != nil || strings.TrimSpace(string(body)) != "OK" {
		t.Fatalf("%q %v", body, err)
	}
	log, err := os.ReadFile(calls)
	if err != nil || !strings.Contains(string(log), "t1") {
		t.Fatalf("target not passed: %q %v", log, err)
	}
}

func TestAskRefusedIsAResult(t *testing.T) {
	fakeBin(t)
	t.Setenv("FAKE_REFUSE", "1")
	receipt, err := Ask(context.Background(), AskRequest{Target: "t1", Question: "q"})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Reply || receipt.Delivered != "no" || receipt.Decision != "held" {
		t.Fatalf("%+v", receipt)
	}
}

func TestList(t *testing.T) {
	fakeBin(t)
	out, err := List(context.Background(), "hc", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "t1") || !strings.Contains(out, "opencode") {
		t.Fatalf("%q", out)
	}
}

func TestMissingAdapter(t *testing.T) {
	t.Setenv("PARLEY_LIVE_BIN", "")
	t.Setenv("PATH", t.TempDir())
	_, err := List(context.Background(), "hc", "")
	if err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("%v", err)
	}
}

func TestQuestionRequired(t *testing.T) {
	_, err := Ask(context.Background(), AskRequest{Target: "t1"})
	if err == nil || !strings.Contains(err.Error(), "missing question") {
		t.Fatalf("%v", err)
	}
}
