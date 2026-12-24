package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

//nolint:cyclop // asserts each preserved field of the merged OpenCode entry.
func TestPatchOpencodePreservesUserSettingsAndBackups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "opencode.json")
	raw := `{"mcp":{"servers":{"parley":{"type":"local","command":["old","mcp"],"pool":true,"timeout":123,"environment":{"PARLEY_IDENTITY":"custom","OTHER":"1"}},"other":{"x":1}}}}`
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := patchOpencode(path, "/bin/new-parley"); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(body, &cfg); err != nil {
		t.Fatal(err)
	}
	servers := cfg["mcp"].(map[string]any)["servers"].(map[string]any)
	entry := servers["parley"].(map[string]any)
	if entry["pool"] != true || entry["timeout"] != float64(123) {
		t.Fatalf("user settings were overwritten: %+v", entry)
	}
	cmd := entry["command"].([]any)
	if len(cmd) != 2 || cmd[0] != "/bin/new-parley" || cmd[1] != "mcp" {
		t.Fatalf("command: %+v", cmd)
	}
	env := entry["environment"].(map[string]any)
	if env["PARLEY_IDENTITY"] != "custom" || env["OTHER"] != "1" {
		t.Fatalf("environment was overwritten: %+v", env)
	}
	if _, ok := servers["other"]; !ok {
		t.Fatal("other servers must stay intact")
	}
	bak, err := os.ReadFile(path + ".bak")
	if err != nil || string(bak) != raw {
		t.Fatalf("first backup is not the original file: %q %v", bak, err)
	}
	afterFirst, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := patchOpencode(path, "/bin/changed"); err != nil {
		t.Fatal(err)
	}
	bak2, err := os.ReadFile(path + ".bak")
	if err != nil || string(bak2) != raw {
		t.Fatalf("a second setup overwrote the original backup: %q %v", bak2, err)
	}
	rotated, err := filepath.Glob(path + ".bak-*")
	if err != nil || len(rotated) != 1 {
		t.Fatalf("second setup did not keep a rotated backup: %v %v", rotated, err)
	}
	rolled, err := os.ReadFile(rotated[0])
	if err != nil || !bytes.Equal(rolled, afterFirst) {
		t.Fatalf("rotated backup is not the previous config: %q %v", rolled, err)
	}
}

func TestInstallSkillFilesFollowsXDGConfigHome(t *testing.T) {
	home := t.TempDir()
	xdg := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", xdg)
	if err := os.MkdirAll(filepath.Join(xdg, "opencode"), 0o700); err != nil {
		t.Fatal(err)
	}
	res := installSkillFiles()
	if err := res["opencode"]; err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(xdg, "opencode", "skills", "parley", "SKILL.md")
	if data, err := os.ReadFile(path); err != nil || len(data) == 0 {
		t.Fatalf("skill not installed under XDG_CONFIG_HOME: %v", err)
	}
}

func TestOpencodeConfigPathUsesXDGConfigHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	if got, want := opencodeConfigPath(), filepath.Join(home, "opencode", "opencode.json"); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestPatchOpencodeWritesThroughASymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "dotfiles-opencode.json")
	original := `{"mcp":{"servers":{"parley":{"type":"local","command":["old","mcp"],"pool":true}}}}`
	if err := os.WriteFile(target, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "opencode.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := patchOpencode(link, "/bin/new"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(link)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink was replaced: %v %v", info.Mode(), err)
	}
	body, err := os.ReadFile(target)
	if err != nil || !bytes.Contains(body, []byte("/bin/new")) {
		t.Fatalf("target not updated through the symlink: %s %v", body, err)
	}
	var written map[string]any
	if err := json.Unmarshal(body, &written); err != nil {
		t.Fatal(err)
	}
	entry := written["mcp"].(map[string]any)["servers"].(map[string]any)["parley"].(map[string]any)
	if entry["pool"] != true {
		t.Fatalf("existing setting lost: %+v", entry)
	}
}

func TestNormalizeMCPErrorIgnoresRequestedShutdown(t *testing.T) {
	if err := normalizeMCPError(context.Canceled); err != nil {
		t.Fatalf("signal shutdown must be clean: %v", err)
	}
	if err := normalizeMCPError(errors.New("boom")); err == nil {
		t.Fatal("a real error must survive")
	}
}

func TestResolvedVersionTreatsDirtyAndPseudoBuildsAsDev(t *testing.T) {
	old := version
	t.Cleanup(func() { version = old })
	version = "v1.2.3"
	if got := resolvedVersion(); got != "v1.2.3" {
		t.Fatalf("got %q", got)
	}
	for _, tc := range []struct{ in, want string }{
		{"v0.13.0", "v0.13.0"},
		{"0.13.0", "0.13.0"},
		{"v0.13.0+dirty", "dev"},
		{"v0.13.1-0.20261224120000-abcdef123456", "dev"},
		{"(devel)", "dev"},
		{"", "dev"},
		{"v0.13", "v0.13"},
	} {
		if got := cleanBuildVersion(tc.in); got != tc.want {
			t.Fatalf("cleanBuildVersion(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
