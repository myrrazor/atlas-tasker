package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/myrrazor/atlas-tasker/internal/integrations"
)

func TestInitGitModePrecedence(t *testing.T) {
	a, ctx, root := testApp(t), context.Background(), t.TempDir()
	for _, tc := range []struct{ machine, flag, want GitMode }{
		{GitModeUnmanaged, "", GitModeUnmanaged},
		{GitModeShared, "", GitModeUnmanaged},
		{GitModeUnmanaged, GitModeShared, GitModeShared},
	} {
		if _, err := a.UpdateSettings(ctx, MachineSettingsPatch{GitMode: &tc.machine}); err != nil {
			t.Fatal(err)
		}
		result, err := a.Init(ctx, InitOptions{Root: root, GitMode: tc.flag})
		if err != nil || result.GitMode != string(tc.want) {
			t.Fatalf("machine %q flag %q, got %q, err %v", tc.machine, tc.flag, result.GitMode, err)
		}
		_, err = os.Stat(filepath.Join(root, ".gitignore"))
		if (tc.want == GitModeShared && err != nil) || (tc.want == GitModeUnmanaged && !os.IsNotExist(err)) {
			t.Fatalf("mode %q, unexpected .gitignore: %v", tc.want, err)
		}
	}
}

func initClient(t *testing.T, report AgentSetupReport, target integrations.Target) AgentClientReport {
	t.Helper()
	for _, client := range report.Clients {
		if client.Target == target {
			return client
		}
	}
	t.Fatalf("missing %s: %+v", target, report)
	return AgentClientReport{}
}

func TestInitCodexProfileAndCustomWorker(t *testing.T) {
	a, ctx, root := testApp(t), context.Background(), t.TempDir()
	profile := t.TempDir()
	t.Setenv("CODEX_HOME", profile)
	skill := filepath.Join(root, integrations.AgentsRootSkillDir, "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skill), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skill, []byte("custom"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := a.Init(ctx, InitOptions{Root: root, Agents: true, WriteClientCfg: true})
	if err != nil {
		t.Fatal(err)
	}
	client := initClient(t, result.Agents, integrations.TargetCodex)
	listed := initClient(t, a.ListAgentClients(ctx), integrations.TargetCodex)
	if client.ConfigPath != filepath.Join(profile, "config.toml") || client.Status != AgentWritten ||
		listed.ConfigPath != client.ConfigPath || listed.Status != AgentPendingClientRestart {
		t.Fatalf("mismatched registration %+v, listed %+v", client, listed)
	}
	if _, err := os.Stat(filepath.Join(a.Home(), ".codex", "config.toml")); !os.IsNotExist(err) {
		t.Fatalf("unexpected default config: %v", err)
	}
	raw, err := os.ReadFile(skill)
	if err != nil || string(raw) != "custom" || client.SkillInstalled || !strings.Contains(result.Summary, "skill collision") {
		t.Fatalf("custom skill %q, err %v, result %+v", raw, err, result)
	}
}

func TestInitPreservesExistingClientSettings(t *testing.T) {
	t.Setenv("CODEX_HOME", "")
	a, ctx := testApp(t), context.Background()
	table := tomlMCPServer(GlobalMCPServerName, a.opts.Executable, GlobalMCPArgs())
	args, _ := json.Marshal(GlobalMCPArgs())
	for _, tc := range []struct {
		name   string
		target integrations.Target
		body   string
		match  bool
	}{
		{"quoted and commented", integrations.TargetCodex, strings.Replace(table, "atlas-tasker]", "\"atlas-tasker\"] # comment", 1), true},
		{"disabled", integrations.TargetCodex, table + "enabled = false\n", false},
		{"environment", integrations.TargetCodex, table + "[mcp_servers.atlas-tasker.env]\nMODE = 'personal'\n", false},
		{"different command", integrations.TargetCodex, tomlMCPServer(GlobalMCPServerName, "custom", GlobalMCPArgs()), false},
		{"url", integrations.TargetCursor, `{"mcpServers":{"atlas-tasker":{"url":"https://example.invalid"}}}`, false},
		{"custom keys", integrations.TargetCursor, fmt.Sprintf(`{"mcpServers":{"atlas-tasker":{"command":%q,"args":%s,"env":{"A":"B"}}}}`, a.opts.Executable, args), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(a.Home(), ".codex", "config.toml")
			if tc.target == integrations.TargetCursor {
				path = filepath.Join(a.Home(), ".cursor", "mcp.json")
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			opts := InitOptions{Root: t.TempDir(), Agents: true, WriteClientCfg: true, AgentTargets: []integrations.Target{tc.target}}
			for range 2 {
				result, err := a.Init(ctx, opts)
				if err != nil {
					t.Fatal(err)
				}
				raw, err := os.ReadFile(path)
				if err != nil || string(raw) != tc.body {
					t.Fatalf("client settings changed: %q, err %v", raw, err)
				}
				client := initClient(t, result.Agents, tc.target)
				listed := initClient(t, a.ListAgentClients(ctx), tc.target)
				if tc.match && (client.Status != AgentWritten || listed.Status != AgentPendingClientRestart) {
					t.Fatalf("matching registration was missed: %+v, %+v", client, listed)
				}
				if !tc.match && (client.Status != AgentUnverified || listed.Status != AgentUnverified || !strings.Contains(result.Summary, "left unchanged")) {
					t.Fatalf("conflict was missed: %+v, %+v", result, listed)
				}
			}
		})
	}
}
