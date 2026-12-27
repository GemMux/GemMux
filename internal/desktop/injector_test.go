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
