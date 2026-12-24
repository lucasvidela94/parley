package core

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/lucasvidela94/parley/internal/store"
)

type promptInput struct {
	identity     string
	name         string
	dir          string
	readOnly     bool
	message      string
	context      string
	history      []store.Message
	conversation store.Conversation
}

// mergeContext joins the conversation's shared context with the extra context
// of one send. An ephemeral conversation stores the send's context as both, so
// identical text is not repeated.
func mergeContext(shared, extra string) string {
	shared = strings.TrimSpace(shared)
	extra = strings.TrimSpace(extra)
	switch {
	case shared == "":
		return extra
	case extra == "" || extra == shared:
		return shared
	default:
		return shared + "\n\n" + extra
	}
}

func renderPrompt(in promptInput) string {
	mode := "read-only: do not edit files or run commands that mutate state"
	if !in.readOnly {
		mode = "you may edit files in " + in.dir
	}
	var b strings.Builder
	fmt.Fprintf(&b, `You are connected through parley, a channel between different coding agent harnesses.
You are %q. %q is writing to you (asking). Working directory: %s.
Mode: %s.

Rules:
- Answer the message. Do not invent: every technical claim must rest on something verifiable (file:line, command, tool output). What you cannot verify, state as an open question.
- If a file you can read bears on a claim, read it before making the claim. If you did not, end with the files you did not read.
- If it asks you to do something, do it or explain why not. If it is a question, answer it.
- You do not have to close with a conclusion: if the other side wants to keep going, it will write again.
`, in.name, in.identity, in.dir, mode)

	if tr := historyText(in.history); tr != "" {
		b.WriteString("\nCONVERSATION SO FAR\n")
		b.WriteString(tr)
	}
	if c := strings.TrimSpace(in.context); c != "" {
		b.WriteString("\n\nCONTEXT\n")
		b.WriteString(c)
	}
	fmt.Fprintf(&b, "\n\nMESSAGE FROM %s (asking)\n%s\n", in.identity, strings.TrimSpace(in.message))
	return b.String()
}

func historyText(msgs []store.Message) string {
	var blocks []string
	for i := range msgs {
		m := &msgs[i]
		if m.Kind == "error" {
			continue
		}
		label := m.Author
		if m.Kind == "note" {
			label += " (note)"
		} else if m.Role == "question" {
			label += " (asking)"
		}
		blocks = append(blocks, fmt.Sprintf("\n[%s]\n%s\n", label, strings.TrimSpace(m.Body)))
	}
	if len(blocks) == 0 {
		return ""
	}
	const limit = 16000
	const marker = "… (truncated) …"
	var kept []string
	total := 0
	dropped := false
	inlineMarker := false
	for i := len(blocks) - 1; i >= 0; i-- {
		block := blocks[i]
		if total+len(block) <= limit {
			kept = append(kept, block)
			total += len(block)
			continue
		}
		if len(kept) == 0 {
			room := limit - len(marker) - 2
			if room < 0 {
				room = 0
			}
			kept = append(kept, headUTF8(strings.TrimSpace(block), room)+"\n"+marker+"\n")
			inlineMarker = true
		} else {
			dropped = true
		}
		break
	}
	slices.Reverse(kept)
	out := strings.TrimSpace(strings.Join(kept, ""))
	if dropped && !inlineMarker {
		out = marker + "\n" + out
	}
	return out
}

func headUTF8(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
