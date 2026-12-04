package agcmd

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDiagnosePreservesReadOnlyStartup(t *testing.T) {
	home, xdg := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", xdg)
	dir := filepath.Join(xdg, "ag-cli")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(dir, "token.json")
	broken := []byte(`{"access_token":"private-token",broken`)
	if err := os.WriteFile(token, broken, 0o644); err != nil {
		t.Fatal(err)
	}
	// An alias to doctor must preserve the target's credential-loading exception.
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"aliases":{"health":"doctor"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"version", "--json"}, {"schema", "repo", "view"}, {"doctor", "--json"}, {"health", "--json"}, {"auth", "status", "--json"}} {
		t.Run(strings.Join(args, "-"), func(t *testing.T) {
			plain, _, plainErr := runAgCommandProcess(t, args)
			traced, stderr, tracedErr := runAgCommandProcess(t, append([]string{"diagnose", "--"}, args...))
			if (plainErr == nil) != (tracedErr == nil) || plain != traced {
				t.Fatalf("changed outcome: %q/%v -> %q/%v; %s", plain, plainErr, traced, tracedErr, stderr)
			}
			if !strings.Contains(stderr, `"event":"finish"`) || strings.Contains(stderr, "private-token") {
				t.Fatalf("diagnostic=%s", stderr)
			}
			data, err := os.ReadFile(token)
			if err != nil || string(data) != string(broken) {
				t.Fatalf("credential content changed: %v", err)
			}
			info, err := os.Stat(token)
			if err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS != "windows" && info.Mode().Perm() != 0o644 {
				t.Fatalf("credential permissions changed: got %04o, want 0644", info.Mode().Perm())
			}
		})
	}
}
