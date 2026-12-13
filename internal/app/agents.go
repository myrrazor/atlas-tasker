package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/myrrazor/atlas-tasker/internal/integrations"
	"github.com/myrrazor/atlas-tasker/internal/integrations/adapter"
	"github.com/myrrazor/atlas-tasker/internal/integrations/adapter/host"
)

func (a *App) setupAgents(ctx context.Context, ws *Workspace, targets []integrations.Target) AgentSetupReport {
	report := AgentSetupReport{Attempted: true}
	detections := integrations.Detect(integrations.DetectOptions{
		Workspace: ws.Root,
		Home:      a.home,
		LookPath:  a.lookPath(),
		Getenv:    a.getenv(),
	})
	command := a.opts.Executable
	if command == "" {
		command = "tracker"
	}
	auto := len(targets) == 0
	for _, d := range detections {
		if d.Target == integrations.TargetGeneric || (!auto && !slices.Contains(targets, d.Target)) {
			continue
		}
		if !d.Found {
			if !auto {
				report.Clients = append(report.Clients, AgentClientReport{Target: d.Target, Status: AgentNotDetected, Detail: "guidance only"})
			}
			continue
		}
		client := a.registerDetectedClient(ctx, d.Target, command, GlobalMCPArgsFor(d.Target))
		report.Clients = append(report.Clients, client)
		if client.Status == AgentUnverified && (d.Target == integrations.TargetCodex || d.Target == integrations.TargetCursor) {
			report.Notes = append(report.Notes, client.Detail)
		}
	}
	if auto || slices.Contains(targets, integrations.TargetGeneric) {
		generic := AgentClientReport{
			Target: integrations.TargetGeneric, Command: command, Args: GlobalMCPArgs(),
			ConfigPath: filepath.Join(a.stateDir, "integrations", "atlas-mcp.json"),
			Detail:     "portable descriptor only; not a live client config",
		}
		report.Clients = append(report.Clients, writeClientRegistration(generic))
	}
	if auto {
		targets = detectedSkillTargets(detections)
	}
	installer := integrations.Installer{Root: ws.Root}
	for _, target := range targets {
		result, err := installer.Install(target, false)
		if err != nil {
			report.Notes = append(report.Notes, "workspace skills: "+err.Error())
			continue
		}
		for _, path := range result.Collisions {
			report.Notes = append(report.Notes, "kept custom file at "+path+" (skill collision)")
		}
	}
	for i := range report.Clients {
		attachSkillReport(&report.Clients[i], ws.Root, report.Clients[i].Target)
	}
	_ = a.recordUninstallClientActions(command, GlobalMCPArgs(), report.Clients)
	return report
}

func (a *App) registerDetectedClient(ctx context.Context, target integrations.Target, command string, args []string) AgentClientReport {
	a.noticef("registering %s…", target)
	client := AgentClientReport{Target: target, Command: command, Args: args}
	exe := integrations.LookClientExecutable(a.lookPath(), target)
	switch target {
	case integrations.TargetCursor:
		client.ConfigPath = filepath.Join(a.home, ".cursor", "mcp.json")
		return writeClientRegistration(client)
	case integrations.TargetCodex:
		client.ConfigPath = filepath.Join(integrations.CodexConfigDir(a.home, a.getenv()), "config.toml")
		return writeClientRegistration(client)
	case integrations.TargetClaude:
		client.ConfigPath = filepath.Join(a.home, ".claude.json")
		if exe == "" {
			client.Status = AgentNotDetected
			client.Detail = "claude CLI is not installed"
			return client
		}
		return a.runClientRegistration(ctx, client, exe, []string{"mcp", "add", GlobalMCPServerName, "--scope", "user", "--", command}, args)
	case integrations.TargetGrok:
		client.ConfigPath = filepath.Join(a.home, ".grok", "config.toml")
		if exe == "" {
			client.Status = AgentNotDetected
			client.Detail = "grok CLI is not installed"
			return client
		}
		return a.runClientRegistration(ctx, client, exe, []string{"mcp", "add", "--scope", "user", GlobalMCPServerName, "--", command}, args)
	case integrations.TargetOpenClaw:
		if exe == "" {
			client.Status = AgentNotDetected
			client.Detail = "openclaw CLI is not installed"
			return client
		}
		cliArgs := []string{"mcp", "add", GlobalMCPServerName, "--command", command}
		for _, arg := range args {
			cliArgs = append(cliArgs, "--arg", arg)
		}
		return a.runClientRegistration(ctx, client, exe, cliArgs, nil)
	default:
		client.Status = AgentNotDetected
		return client
	}
}

func GlobalMCPArgsFor(target integrations.Target) []string {
	args := GlobalMCPArgs()
	if target == integrations.TargetGrok {
		return append(args, GlobalMCPToolNameStyleFlag, GlobalMCPToolNameStylePortable)
	}
	return args
}

func attachSkillReport(client *AgentClientReport, root string, target integrations.Target) {
	if client == nil {
		return
	}
	dir := integrations.NativeSkillDir(target)
	if dir == "" {
		return
	}
	client.SkillDir = dir
	path := filepath.Join(root, filepath.FromSlash(dir), "SKILL.md")
	body, err := os.ReadFile(path)
	client.SkillInstalled = err == nil && integrations.AtlasManagedSkillFile(path, body)
}

func writeClientRegistration(client AgentClientReport) AgentClientReport {
	if err := ensureClientRegistration(client); err != nil {
		client.Status = AgentUnverified
		client.Detail = err.Error()
	} else if client.Target == integrations.TargetCursor {
		client.Status = AgentPendingClientRestart
		client.Detail = "Cursor loads new MCP servers after a restart"
	} else {
		client.Status = AgentWritten
	}
	return client
}

func clientConfigIsTOML(target integrations.Target) bool {
	return target == integrations.TargetCodex || target == integrations.TargetGrok
}

// A matching user entry needs no rewrite, including quoted TOML keys and
// comments. Any other entry at the same name belongs to the user.
func ensureClientRegistration(client AgentClientReport) error {
	path := client.ConfigPath
	if !filepath.IsAbs(path) || configEntrySymlinked(path) {
		return fmt.Errorf("refusing relative or symlinked MCP config")
	}
	existing, err := host.ReadExisting(path)
	if err != nil {
		return err
	}
	// Codex and Grok both keep the user entry in TOML. Grok's file is written
	// by the grok CLI (including enabled = true); this path only recognizes it.
	tomlConfig := clientConfigIsTOML(client.Target)
	inspect := host.InspectJSONServer
	if tomlConfig {
		inspect = host.InspectTOMLServer
	}
	check := func(body []byte) (bool, error) {
		entry, parsed, present, usable := inspect(body, GlobalMCPServerName)
		if !parsed {
			return false, fmt.Errorf("malformed MCP config at %s", path)
		}
		if !present {
			return false, nil
		}
		if !usable || entry.Command != client.Command || !slices.Equal(entry.Args, client.Args) || !host.ManagedServerFields(entry, tomlConfig) {
			return false, fmt.Errorf("existing unmanaged atlas-tasker entry at %s, left unchanged", path)
		}
		return true, nil
	}
	// Portable descriptors are Atlas-owned and may need a new executable path.
	if client.Target != integrations.TargetGeneric {
		if present, err := check(existing); present || err != nil {
			return err
		}
	}
	var merged []byte
	if client.Target == integrations.TargetCodex {
		required := false
		merged, err = host.MergeTOMLServer(existing, GlobalMCPServerName, []host.TOMLField{
			{Key: "command", Value: client.Command},
			{Key: "args", Array: client.Args},
			{Key: "required", Bool: &required},
		})
	} else {
		entry := adapter.StandardServerEntry{Type: adapter.RegistrationTransportStdio, Command: client.Command, Args: client.Args}
		merged, err = host.MergeJSONServer(existing, GlobalMCPServerName, entry)
		merged = append(merged, '\n')
	}
	if err != nil {
		return err
	}
	if valid, err := check(merged); err != nil || !valid {
		return fmt.Errorf("invalid proposed MCP registration for %s", path)
	}
	if string(existing) != string(merged) {
		if err := atomicPrivateFile(path, merged); err != nil {
			return err
		}
	}
	written, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if valid, err := check(written); err != nil || !valid {
		return fmt.Errorf("could not verify MCP registration at %s", path)
	}
	return nil
}

func (a *App) runClientRegistration(ctx context.Context, client AgentClientReport, exe string, prefix, extra []string) AgentClientReport {
	cmd := adapter.Command{
		Purpose:    adapter.CommandPurposeRegister,
		Executable: exe,
		Args:       append(append([]string{}, prefix...), extra...),
		Timeout:    8 * time.Second,
	}
	if err := cmd.Validate(); err != nil {
		client.Status = AgentUnverified
		client.Detail = err.Error()
		return client
	}
	runner := a.opts.CommandRunner
	if runner == nil {
		runner = host.DefaultRunner{}
	}
	result, err := runner.Run(ctx, cmd)
	if err != nil && result.ExitCode != 0 {
		client.Status = AgentUnverified
		client.Detail = err.Error()
		return client
	}
	client.Status = AgentPendingClientRestart
	client.Detail = "Atlas-managed CLI registration; client restart may be required"
	return client
}

func configEntrySymlinked(path string) bool {
	info, err := os.Lstat(path)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		return true
	}
	info, err = os.Lstat(filepath.Dir(path))
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func detectedSkillTargets(detections []integrations.Detection) []integrations.Target {
	var targets []integrations.Target
	hasAgentsGuide := false
	for _, d := range detections {
		if !d.Found || d.Target == integrations.TargetGeneric {
			continue
		}
		targets = append(targets, d.Target)
		if d.Target != integrations.TargetClaude {
			hasAgentsGuide = true
		}
	}
	// A Claude-only machine still needs a portable AGENTS.md for other hosts.
	if !hasAgentsGuide {
		targets = append(targets, integrations.TargetGeneric)
	}
	return targets
}

func (a *App) ListAgentClients(ctx context.Context) AgentSetupReport {
	command := a.opts.Executable
	if command == "" {
		command = "tracker"
	}
	report := AgentSetupReport{Attempted: true}
	specs := []struct {
		target integrations.Target
		path   string
		toml   bool
	}{
		{integrations.TargetCursor, filepath.Join(a.home, ".cursor", "mcp.json"), false},
		{integrations.TargetCodex, filepath.Join(integrations.CodexConfigDir(a.home, a.getenv()), "config.toml"), true},
		{integrations.TargetGrok, filepath.Join(a.home, ".grok", "config.toml"), true},
		{integrations.TargetClaude, filepath.Join(a.home, ".claude.json"), false},
		{integrations.TargetGeneric, filepath.Join(a.stateDir, "integrations", "atlas-mcp.json"), false},
	}
	for _, spec := range specs {
		if client, ok := a.inspectUserClient(spec.target, spec.path, spec.toml, command, GlobalMCPArgsFor(spec.target)); ok {
			report.Clients = append(report.Clients, client)
		}
	}
	for _, ref := range a.knownWorkspaceRoots(ctx) {
		if client := a.inspectProjectGrok(ref.root, ref.workspaceID, command); client != nil {
			report.Clients = append(report.Clients, *client)
		}
	}
	return report
}

type workspaceRef struct {
	root        string
	workspaceID string
}

func (a *App) knownWorkspaceRoots(ctx context.Context) []workspaceRef {
	seen := map[string]struct{}{}
	var out []workspaceRef
	add := func(root, id string) {
		root = filepath.Clean(strings.TrimSpace(root))
		if root == "" || !filepath.IsAbs(root) {
			return
		}
		info, err := os.Lstat(root)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return
		}
		if _, ok := seen[root]; ok {
			return
		}
		if id == "" {
			id = readWorkspaceID(root)
		}
		if id == "" {
			return
		}
		seen[root] = struct{}{}
		out = append(out, workspaceRef{root: root, workspaceID: id})
	}
	listed, err := a.ListWorkspaces(ctx, ListOptions{IncludeHidden: true})
	if err == nil {
		for _, rec := range listed {
			add(rec.Path, rec.WorkspaceID)
		}
	}
	for _, grant := range a.ListPendingGrants() {
		add(grant.Path, "")
	}
	return out
}

func (a *App) inspectUserClient(target integrations.Target, path string, toml bool, command string, args []string) (AgentClientReport, bool) {
	client := AgentClientReport{
		Target:     target,
		Command:    command,
		Args:       append([]string(nil), args...),
		ConfigPath: path,
		Scope:      AgentScopeUser,
		Binding:    AgentBindingGlobal,
		Provenance: AgentProvenanceNative,
		ServerName: GlobalMCPServerName,
	}
	if target == integrations.TargetGeneric {
		client.Provenance = AgentProvenancePortable
		client.Binding = ""
	}
	_, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return client, false
	}
	if err != nil {
		client.Status = AgentUnverified
		client.Detail = err.Error()
		return client, true
	}
	raw, readErr := os.ReadFile(path)
	if readErr != nil {
		client.Status = AgentUnverified
		client.Detail = readErr.Error()
		return client, true
	}
	inspect := host.InspectJSONServer
	if toml {
		inspect = host.InspectTOMLServer
	}
	entry, parsed, present, usable := inspect(raw, GlobalMCPServerName)
	gotCmd, gotArgs := entry.Command, entry.Args
	if toml || target == integrations.TargetCursor {
		usable = usable && host.ManagedServerFields(entry, toml)
	}
	if !parsed {
		client.Status = AgentUnverified
		client.Detail = "user-scoped config is malformed"
		return client, true
	}
	if !present {
		return client, false
	}
	client.Command = gotCmd
	client.Args = append([]string(nil), gotArgs...)
	if !usable {
		client.Status = AgentUnverified
		client.Detail = "user-scoped Atlas entry is invalid"
		return client, true
	}
	if commandMatchesAtlas(gotCmd, command, a.lookPath()) && slicesEqual(gotArgs, args) {
		if target == integrations.TargetGeneric {
			client.Status = AgentWritten
			client.Detail = "portable descriptor only; not a live client config"
			return client, true
		}
		client.Status = AgentPendingClientRestart
		client.Detail = "user-scoped file matches; client restart may be required"
		return client, true
	}
	client.Status = AgentUnverified
	client.Detail = "user-scoped config does not match Atlas-managed argv"
	return client, true
}

func (a *App) inspectProjectGrok(root, workspaceID, executable string) *AgentClientReport {
	path := filepath.Join(root, ".grok", "config.toml")
	if _, err := os.Lstat(path); err != nil {
		return nil
	}
	name, err := adapter.ServerNameFor(workspaceID)
	if err != nil {
		return nil
	}
	expectedArgs, err := expectedGrokProjectArgs(workspaceID)
	if err != nil {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return &AgentClientReport{
			Target:        integrations.TargetGrok,
			Status:        AgentUnverified,
			ConfigPath:    path,
			Scope:         AgentScopeProject,
			WorkspaceID:   workspaceID,
			WorkspaceRoot: root,
			Binding:       string(adapter.WorkspaceBindingVerifiedCwd),
			Provenance:    AgentProvenanceNative,
			ServerName:    name,
			Detail:        err.Error(),
		}
	}
	entry, ok := host.TOMLServerEntry(raw, name)
	if !ok {
		return nil
	}
	client := AgentClientReport{
		Target:        integrations.TargetGrok,
		Command:       entry.Command,
		Args:          append([]string(nil), entry.Args...),
		ConfigPath:    path,
		Scope:         AgentScopeProject,
		WorkspaceID:   workspaceID,
		WorkspaceRoot: root,
		Binding:       string(adapter.WorkspaceBindingVerifiedCwd),
		Provenance:    AgentProvenanceNative,
		ServerName:    name,
	}
	if !host.ManagedServerFields(entry, true) {
		client.Status = AgentUnverified
		client.Detail = "project-scoped Grok entry has user customizations"
		return &client
	}
	if commandMatchesAtlas(entry.Command, executable, a.lookPath()) && slicesEqual(entry.Args, expectedArgs) {
		client.Status = AgentPendingClientRestart
		client.Detail = "project-scoped Grok entry matches this workspace; client restart may be required"
		return &client
	}
	client.Status = AgentUnverified
	client.Detail = "project-scoped Grok entry does not match this workspace binding, profile, bounds, or command"
	return &client
}

func expectedGrokProjectArgs(workspaceID string) ([]string, error) {
	reg, err := adapter.NewRegistration(adapter.PortableExecutableName, workspaceID, adapter.WorkspaceBinding{Kind: adapter.WorkspaceBindingVerifiedCwd}, "", true)
	if err != nil {
		return nil, err
	}
	styled, err := reg.WithToolNameStyle(adapter.ToolNameStylePortable)
	if err != nil {
		return nil, err
	}
	return append([]string(nil), styled.Args...), nil
}

func commandMatchesAtlas(got, intended string, look func(string) (string, error)) bool {
	got = strings.TrimSpace(got)
	intended = strings.TrimSpace(intended)
	if got == "" || intended == "" {
		return false
	}
	if got != adapter.PortableExecutableName {
		return sameCommandPath(got, intended)
	}
	if look == nil {
		return false
	}
	found, err := look(adapter.PortableExecutableName)
	if err != nil || strings.TrimSpace(found) == "" {
		return false
	}
	return sameCommandPath(found, intended)
}

func sameCommandPath(got, intended string) bool {
	if got == intended || filepath.Clean(got) == filepath.Clean(intended) {
		return true
	}
	return host.SameExecutable(got, intended)
}

func readWorkspaceID(root string) string {
	raw, err := os.ReadFile(filepath.Join(root, ".tracker", "workspace.json"))
	if err != nil {
		return ""
	}
	var meta struct {
		WorkspaceID string `json:"workspace_id"`
	}
	if json.Unmarshal(raw, &meta) != nil {
		return ""
	}
	return strings.TrimSpace(meta.WorkspaceID)
}
