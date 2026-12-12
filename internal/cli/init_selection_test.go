package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInitIntegrationSelectionPrecedesWrites(t *testing.T) {
	for _, input := range []string{"none\n", "q\n", "", "cursor\n"} {
		t.Run(input, func(t *testing.T) {
			withTempWorkspace(t)
			home := os.Getenv("HOME")
			t.Setenv("CODEX_HOME", "")
			for _, client := range []string{".codex", ".cursor"} {
				if err := os.Mkdir(filepath.Join(home, client), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			cmd := newInitCommand()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(io.Discard)
			cmd.SetIn(strings.NewReader(input))
			cmd.SetContext(context.Background())
			if err := cmd.ParseFlags([]string{"--integrations", "--no-backup", "--no-open"}); err != nil {
				t.Fatal(err)
			}
			if err := initializeWorkspace(cmd, true); err != nil {
				t.Fatal(err)
			}
			selected := input == "cursor\n"
			for path, want := range map[string]bool{
				".tracker/workspace.json": true, "AGENTS.md": selected,
				filepath.Join(home, ".cursor", "mcp.json"):                     selected,
				filepath.Join(home, ".codex", "config.toml"):                   false,
				filepath.Join(home, "state", "integrations", "atlas-mcp.json"): false,
			} {
				if _, err := os.Stat(path); (want && err != nil) || (!want && !os.IsNotExist(err)) {
					t.Errorf("path %s, expected existence %v, stat error %v, output %s", path, want, err, out.String())
				}
			}
			if strings.Contains(out.String(), "agents configured") != selected {
				t.Fatalf("unexpected agent result: %s", out.String())
			}
		})
	}
}

func TestIntegrationInstallKeepsUnmanagedWorkspace(t *testing.T) {
	withTempWorkspace(t)
	if _, err := runCLI(t, "init", "--no-agents", "--no-backup", "--git-mode", "unmanaged"); err != nil {
		t.Fatal(err)
	}
	if _, err := runCLI(t, "integrations", "install", "--targets", "codex"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(".gitignore"); !os.IsNotExist(err) {
		t.Fatalf("unexpected .gitignore: %v", err)
	}
}

func TestInitInvalidArgumentsHaveNoSideEffects(t *testing.T) {
	for _, args := range [][]string{
		{"init", "--integrations"}, {"init", "--integrations", "--json"},
		{"init", "--integrations", "--no-agents"}, {"init", "--git-mode", "typo"}, {"init", "--git-mode="},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			withTempWorkspace(t)
			var out, stderr bytes.Buffer
			if code := Execute(args, &out, &stderr); code != 2 || out.Len() != 0 || stderr.Len() == 0 {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), stderr.String())
			}
			if entries, err := os.ReadDir("."); err != nil || len(entries) != 0 {
				t.Fatalf("workspace changed: %v, err %v", entries, err)
			}
		})
	}
}
