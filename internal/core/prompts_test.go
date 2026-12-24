package core

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/lucasvidela94/parley/internal/store"
)

func TestHistoryTruncationStaysValidAndDropsWholeMessages(t *testing.T) {
	msgs := []store.Message{
		{Author: "claude", Role: "reply", Kind: "message", Body: "OLD-MESSAGE"},
		{Author: "opencode", Role: "question", Kind: "message", Body: strings.Repeat("é", 9000)},
	}
	got := historyText(msgs)
	if !utf8.ValidString(got) {
		t.Fatal("truncated history is not valid UTF-8")
	}
	if !strings.Contains(got, "… (truncated) …") {
		t.Fatal("truncation marker missing")
	}
	if strings.Contains(got, "OLD-MESSAGE") {
		t.Fatal("an older whole message should have been dropped, not cut")
	}
	if !strings.Contains(got, "[opencode (asking)]") {
		t.Fatalf("the newest block lost its role label:\n%s", got)
	}
	if len(got) > 16100 {
		t.Fatalf("history grew past its budget: %d bytes", len(got))
	}
}

func TestHistoryKeepsShortConversationsWhole(t *testing.T) {
	msgs := []store.Message{{Author: "claude", Role: "reply", Kind: "message", Body: "ok"}}
	got := historyText(msgs)
	if !strings.Contains(got, "[claude]") || !strings.Contains(got, "ok") || strings.Contains(got, "truncated") {
		t.Fatalf("%q", got)
	}
}
