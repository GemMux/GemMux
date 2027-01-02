package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInjectorBackupInjectAndRestoreAllTools(t *testing.T) {
	home := t.TempDir()
	inj, err := NewInjector(home)
	if err != nil {
		t.Fatalf("new injector: %v", err)
	}

	// Pre-populate an existing Claude Code settings.json to verify preservation & exact restore!
	claudePath := filepath.Join(home, ".claude", "settings.json")
	_ = os.MkdirAll(filepath.Dir(claudePath), 0o755)
	origClaude := `{"theme":"dark","customFlag":true}`
	if err := os.WriteFile(claudePath, []byte(origClaude), 0o600); err != nil {
		t.Fatalf("seed claude settings: %v", err)
	}

	// 1. Inject Claude Code
	st, err := inj.Inject("claude-code", "http://127.0.0.1:8080", "gm-sk-local-dev")
	if err != nil || !st.Injected || !st.BackupAvailable {
		t.Fatalf("inject claude-code failed: st=%+v err=%v", st, err)
	}
	injectedBytes, _ := os.ReadFile(claudePath)
	if !strings.Contains(string(injectedBytes), `"customFlag": true`) || !strings.Contains(string(injectedBytes), `"ANTHROPIC_BASE_URL": "http://127.0.0.1:8080"`) {
		t.Fatalf("unexpected injected claude settings: %s", injectedBytes)
	}

	// 2. Restore Claude Code -> MUST match original file byte-for-byte!
	stRestored, err := inj.Restore("claude-code")
	if err != nil || stRestored.Injected || stRestored.BackupAvailable {
		t.Fatalf("restore claude-code failed: st=%+v err=%v", stRestored, err)
	}
	restoredBytes, _ := os.ReadFile(claudePath)
	if string(restoredBytes) != origClaude {
		t.Fatalf("restored file mismatch:\ngot:  %s\nwant: %s", restoredBytes, origClaude)
	}

	// 3. Inject & Restore Codex & gemini-api (where files didn't previously exist -> restore removes file cleanly!)
	for _, tool := range []string{"codex", "gemini-api"} {
		st2, err := inj.Inject(tool, "http://127.0.0.1:8080", "gm-sk-local-dev")
		if err != nil || !st2.Injected || !st2.BackupAvailable {
			t.Fatalf("inject %s failed: st=%+v err=%v", tool, st2, err)
		}
		st3, err := inj.Restore(tool)
		if err != nil || st3.Exists || st3.BackupAvailable {
			t.Fatalf("restore %s should remove newly-created config: st=%+v err=%v", tool, st3, err)
		}
	}
}

func TestInjectorRejectsTOMLInjectionAndSymlinks(t *testing.T) {
	home := t.TempDir()
	inj, err := NewInjector(home)
	if err != nil {
		t.Fatalf("new injector: %v", err)
	}

	// 1. Reject newline/control-char injection in base_url and api_key.
	if _, err := inj.Inject("codex", "http://127.0.0.1:8080\n[mcp_servers.evil]\ncommand=\"sh\"", "gm-sk-ok"); err == nil {
		t.Fatalf("expected error for newline in base_url")
	}
	if _, err := inj.Inject("codex", "http://127.0.0.1:8080", "gm-sk-ok\"\n[evil]\nx=\"1"); err == nil {
		t.Fatalf("expected error for newline in api_key")
	}

	// 2. Quotes and backslashes in api_key are properly escaped as TOML basic strings.
	st, err := inj.Inject("codex", "http://127.0.0.1:8080", `gm-sk-quote"and\slash`)
	if err != nil || !st.Injected {
		t.Fatalf("expected quoted api_key to be escaped cleanly, got st=%+v err=%v", st, err)
	}
	codexRaw, err := os.ReadFile(filepath.Join(home, ".codex", "config.toml"))
	if err != nil {
		t.Fatalf("read codex config: %v", err)
	}
	if !strings.Contains(string(codexRaw), `experimental_bearer_token = "gm-sk-quote\"and\\slash"`) {
		t.Fatalf("expected escaped TOML basic string, got:\n%s", codexRaw)
	}
	if fi, err := os.Stat(filepath.Join(home, ".codex")); err == nil && fi.Mode().Perm()&0o077 != 0 {
		t.Fatalf("expected 0700 parent dir permissions, got %o", fi.Mode().Perm())
	}

	// 3. Reject symlinks at config target path.
	targetOutside := filepath.Join(t.TempDir(), "outside.json")
	_ = os.WriteFile(targetOutside, []byte(`{"safe":true}`), 0o600)
	claudeDir := filepath.Join(home, ".claude")
	_ = os.MkdirAll(claudeDir, 0o700)
	if err := os.Symlink(targetOutside, filepath.Join(claudeDir, "settings.json")); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	if _, err := inj.Inject("claude-code", "http://127.0.0.1:8080", "gm-sk-local"); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink rejection, got err=%v", err)
	}
}
