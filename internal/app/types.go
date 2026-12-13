package app

import (
	"path/filepath"
	"strings"
	"time"

	"github.com/myrrazor/atlas-tasker/internal/contracts"
	"github.com/myrrazor/atlas-tasker/internal/integrations"
	"github.com/myrrazor/atlas-tasker/internal/service"
)

// Capability names used by CLI/web now and MCP later.
const (
	CapInit      = "init"
	CapRegister  = "register"
	CapList      = "list"
	CapRepair    = "repair"
	CapProject   = "project"
	CapTicket    = "ticket"
	CapBoard     = "board"
	CapAttention = "attention"
	CapSearch    = "search"
	CapSettings  = "settings"
	CapBackup    = "backup"
	CapRestore   = "restore"
)

type Scope string

const (
	ScopeMachine   Scope = "machine"
	ScopeWorkspace Scope = "workspace"
)

type Capability struct {
	Name     string `json:"name"`
	Scope    Scope  `json:"scope"`
	Mutating bool   `json:"mutating"`
}

type GitMode string

const (
	GitModeShared    GitMode = "shared"
	GitModePrivate   GitMode = "private"
	GitModeUnmanaged GitMode = "unmanaged"
)

func (m GitMode) IsValid() bool {
	switch m {
	case GitModeShared, GitModePrivate, GitModeUnmanaged, "":
		return true
	default:
		return false
	}
}

func (m GitMode) Normalized() GitMode {
	if m == "" {
		return GitModeShared
	}
	return m
}

type Health string

const (
	HealthAvailable              Health = "available"
	HealthUnavailable            Health = "unavailable"
	HealthMoved                  Health = "moved"
	HealthCopiedIdentityConflict Health = "copied_identity_conflict"
	HealthReplacedPath           Health = "replaced_path"
	HealthPermissionDenied       Health = "permission_denied"
	HealthSchemaUpgradeRequired  Health = "schema_upgrade_required"
	HealthCorruptIdentity        Health = "corrupt_identity"
	HealthDisabled               Health = "disabled"
)

type Visibility string

const (
	VisibilityVisible Visibility = "visible"
	VisibilityHidden  Visibility = "hidden"
)

type WorkspaceRecord struct {
	WorkspaceID  string     `json:"workspace_id"`
	Path         string     `json:"path"`
	DisplayName  string     `json:"display_name,omitempty"`
	Dev          uint64     `json:"dev,omitempty"`
	Ino          uint64     `json:"ino,omitempty"`
	RegisteredAt time.Time  `json:"registered_at"`
	VerifiedAt   time.Time  `json:"verified_at"`
	LastSeenAt   time.Time  `json:"last_seen_at,omitempty"`
	Visibility   Visibility `json:"visibility"`
	Health       Health     `json:"health"`
	HealthDetail string     `json:"health_detail,omitempty"`
}

type RepairAction string

const (
	RepairUpdatePath    RepairAction = "update_path"
	RepairForkCopy      RepairAction = "fork_copy"
	RepairHide          RepairAction = "hide"
	RepairUnhide        RepairAction = "unhide"
	RepairRemovePointer RepairAction = "remove_pointer"
)

type RepairOptions struct {
	WorkspaceID string
	Action      RepairAction
	NewPath     string // update_path
}

type RepairResult struct {
	Kind     string          `json:"kind"`
	Record   WorkspaceRecord `json:"record,omitempty"`
	ForkedID string          `json:"forked_workspace_id,omitempty"`
}

type ListOptions struct {
	IncludeHidden bool
	Health        Health
}

type RegisterOptions struct {
	Root        string
	DisplayName string
}

type InitOptions struct {
	Root                 string
	GitMode              GitMode
	Register             bool
	ExplicitRegistration bool // The Home create form explicitly adds the new board.
	Agents               bool
	AgentTargets         []integrations.Target // Optional, explicitly selected instead of auto-detection.
	Backup               bool
	DefaultProject       bool
	ProjectKey           string
	ProjectName          string
	OpenHome             bool
	WriteClientCfg       bool
	Actor                contracts.Actor
	// SkipHomeService is for MCP stdio bootstrap, which must not spawn Home.
	SkipHomeService bool
}

type InitResult struct {
	Kind           string           `json:"kind"`
	Workspace      string           `json:"workspace"`
	WorkspaceID    string           `json:"workspace_id,omitempty"`
	Created        []string         `json:"created"`
	DefaultProject string           `json:"default_project,omitempty"`
	Registered     bool             `json:"registered"`
	GitMode        string           `json:"git_mode"`
	Agents         AgentSetupReport `json:"agents"`
	Backup         BackupInitReport `json:"backup"`
	Service        *ServiceStatus   `json:"service,omitempty"`
	Steps          []InitStep       `json:"steps,omitempty"`
	Already        bool             `json:"already_bootstrapped"`
	Summary        string           `json:"summary"`
}

type InitStepStatus string

const (
	InitStepDone       InitStepStatus = "done"
	InitStepSkipped    InitStepStatus = "skipped"
	InitStepFailed     InitStepStatus = "failed"
	InitStepConfigured InitStepStatus = "configured"
	InitStepUnverified InitStepStatus = "unverified"
	// InitStepConflict means the step could not run because something this
	// instance does not own (another Atlas Home or another app) holds the port.
	InitStepConflict InitStepStatus = "conflict"
)

type InitStep struct {
	Name   string         `json:"name"`
	Status InitStepStatus `json:"status"`
	Detail string         `json:"detail,omitempty"`
}

type AgentClientStatus string

const (
	AgentSkipped              AgentClientStatus = "skipped"
	AgentNotDetected          AgentClientStatus = "not_detected"
	AgentWritten              AgentClientStatus = "written"
	AgentPendingClientRestart AgentClientStatus = "pending_client_restart"
	AgentUnverified           AgentClientStatus = "unverified"
)

type AgentClientReport struct {
	Target         integrations.Target `json:"target"`
	Status         AgentClientStatus   `json:"status"`
	Command        string              `json:"command,omitempty"`
	Args           []string            `json:"args,omitempty"`
	ConfigPath     string              `json:"config_path,omitempty"`
	Detail         string              `json:"detail,omitempty"`
	Scope          string              `json:"scope,omitempty"`
	WorkspaceID    string              `json:"workspace_id,omitempty"`
	WorkspaceRoot  string              `json:"workspace_root,omitempty"`
	Binding        string              `json:"binding,omitempty"`
	Provenance     string              `json:"provenance,omitempty"`
	ServerName     string              `json:"server_name,omitempty"`
	SkillDir       string              `json:"skill_dir,omitempty"`
	SkillInstalled bool                `json:"skill_installed,omitempty"`
}

const (
	AgentScopeUser          = "user"
	AgentScopeProject       = "project"
	AgentBindingGlobal      = "global"
	AgentProvenanceNative   = "native_config"
	AgentProvenancePortable = "portable_descriptor"
)

func (c AgentClientReport) ArgvLine() string {
	parts := make([]string, 0, 1+len(c.Args))
	if strings.TrimSpace(c.Command) != "" {
		parts = append(parts, c.Command)
	}
	parts = append(parts, c.Args...)
	return strings.Join(parts, " ")
}

func (c AgentClientReport) ScopeLabel() string {
	switch c.Scope {
	case AgentScopeProject:
		if c.WorkspaceRoot != "" {
			return "project · " + filepath.Base(c.WorkspaceRoot)
		}
		if c.WorkspaceID != "" {
			return "project · " + c.WorkspaceID
		}
		return "project"
	case AgentScopeUser:
		return "user"
	default:
		if c.Provenance == AgentProvenancePortable {
			return "portable"
		}
		return "user"
	}
}

func (c AgentClientReport) StatusLabel() string {
	switch c.Status {
	case AgentWritten:
		return "configured"
	case AgentPendingClientRestart:
		return "configured · pending client restart"
	case AgentUnverified:
		return "unverified"
	case AgentNotDetected:
		return "not detected"
	case AgentSkipped:
		return "skipped"
	default:
		return string(c.Status)
	}
}

type AgentSetupReport struct {
	Attempted bool                `json:"attempted"`
	Clients   []AgentClientReport `json:"clients,omitempty"`
	Notes     []string            `json:"notes,omitempty"`
}

type BackupInitReport struct {
	Attempted    bool   `json:"attempted"`
	ReplicaReady bool   `json:"replica_ready"`
	CheckpointID string `json:"checkpoint_id,omitempty"`
	Detail       string `json:"detail,omitempty"`
}

type PathGrant struct {
	ID        string    `json:"id"`
	Path      string    `json:"path"`
	Purpose   string    `json:"purpose"`
	ExpiresAt time.Time `json:"expires_at"`
	Dev       uint64    `json:"dev,omitempty"`
	Ino       uint64    `json:"ino,omitempty"`
	// Source is "home" when Atlas Home minted the grant after a reviewed
	// directory preview. CLI grants omit it. Home-sourced grants require
	// confirm_path to match Path before consume.
	Source string `json:"source,omitempty"`
}

type DiscoverOptions struct {
	Roots    []string
	MaxDepth int
}

type DiscoveryHit struct {
	Path        string `json:"path"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	Registered  bool   `json:"registered"`
}

const (
	BoardsRootRef         = "boards"
	BoardsRootKind        = "atlas_boards"
	DiscoveryRootKind     = "discovery"
	maxAuthorizedRelDepth = 8
	maxAuthorizedChildren = 200
)

// AuthorizedRoot is a directory Home may create or attach under. The browser
// never posts the Path; it posts Ref plus a relative folder.
type AuthorizedRoot struct {
	Ref   string `json:"ref"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Path  string `json:"-"`
}

type AuthorizedChild struct {
	Name       string `json:"name"`
	Rel        string `json:"rel"`
	Workspace  bool   `json:"workspace,omitempty"`
	Registered bool   `json:"registered,omitempty"`
}

type DoctorOptions struct {
	Repair    bool
	Workspace string // empty: current CWD if it is a workspace
}

type DoctorReport struct {
	Kind             string         `json:"kind"`
	OK               bool           `json:"ok"`
	CurrentWorkspace string         `json:"current_workspace,omitempty"`
	Machine          map[string]any `json:"machine"`
	Workspace        map[string]any `json:"workspace,omitempty"`
	RepairRan        bool           `json:"repair_ran"`
	RepairActions    []string       `json:"repair_actions,omitempty"`
	IssueCodes       []string       `json:"issue_codes,omitempty"`
	Summary          string         `json:"summary"`
}

type AttentionOptions struct {
	WorkspaceID   string
	IncludeHidden bool
	Actor         contracts.Actor
	Limit         int
}

type AttentionItem struct {
	WorkspaceID string `json:"workspace_id"`
	Path        string `json:"path,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	TicketID    string `json:"ticket_id,omitempty"`
	Project     string `json:"project,omitempty"`
	Title       string `json:"title,omitempty"`
	Category    string `json:"category"`
	Reason      string `json:"reason,omitempty"`
	Health      Health `json:"health,omitempty"`
}

type AttentionReport struct {
	Kind    string            `json:"kind"`
	Items   []AttentionItem   `json:"items"`
	Missing []WorkspaceRecord `json:"unavailable,omitempty"`
	Counts  map[string]int    `json:"-"`
	HasMore bool              `json:"has_more,omitempty"`
	Failed  int               `json:"failed_workspaces,omitempty"`
}

type SearchOptions struct {
	Query string
	Limit int
}

type SearchHit struct {
	WorkspaceID string `json:"workspace_id"`
	TicketID    string `json:"ticket_id"`
	Project     string `json:"project"`
	Title       string `json:"title"`
	Status      string `json:"status"`
}

type SearchReport struct {
	Kind        string      `json:"kind"`
	Query       string      `json:"query"`
	Hits        []SearchHit `json:"hits"`
	HasMore     bool        `json:"has_more,omitempty"`
	Unavailable int         `json:"unavailable_workspaces,omitempty"`
	Failed      int         `json:"failed_workspaces,omitempty"`
}

type ServiceSettings struct {
	Bind      string `json:"bind"`
	Port      int    `json:"port"`
	Enabled   bool   `json:"enabled"`
	AutoStart bool   `json:"auto_start"`
}

type BrowserSettings struct {
	OpenHome bool `json:"open_home"`
}

type AgentSettings struct {
	AutoInstall bool `json:"auto_install"`
}

type DiscoverySettings struct {
	Enabled  bool     `json:"enabled"`
	Roots    []string `json:"roots"`
	MaxDepth int      `json:"max_depth"`
}

type HomeSettings struct {
	ShowHidden bool `json:"show_hidden"`
}

type MachineSettings struct {
	Format           string            `json:"format"`
	InstanceID       string            `json:"instance_id"`
	Service          ServiceSettings   `json:"service"`
	Browser          BrowserSettings   `json:"browser"`
	AutoRegister     bool              `json:"auto_register"`
	Agents           AgentSettings     `json:"agents"`
	DefaultProject   bool              `json:"default_project"`
	LocalCheckpoints bool              `json:"local_checkpoints"`
	Discovery        DiscoverySettings `json:"discovery"`
	Home             HomeSettings      `json:"home"`
	GitMode          GitMode           `json:"git_mode"`
}

type MachineSettingsPatch struct {
	Service          *ServiceSettings
	Browser          *BrowserSettings
	AutoRegister     *bool
	Agents           *AgentSettings
	DefaultProject   *bool
	LocalCheckpoints *bool
	Discovery        *DiscoverySettings
	Home             *HomeSettings
	GitMode          *GitMode
}

type ServiceStatus struct {
	Kind       string `json:"kind"`
	Running    bool   `json:"running"`
	Reused     bool   `json:"reused"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	URL        string `json:"url"`
	ClaimURL   string `json:"claim_url,omitempty"`
	InstanceID string `json:"instance_id"`
	PID        int    `json:"pid,omitempty"`
	IdentityOK bool   `json:"identity_ok"`
	Detail     string `json:"detail,omitempty"`
	// PortOwner is set when the configured port is held by something other
	// than this instance's Home. URL is then empty: OwnerURL is not ours.
	PortOwner       string `json:"port_owner,omitempty"`
	OwnerInstanceID string `json:"owner_instance_id,omitempty"`
	OwnerURL        string `json:"owner_url,omitempty"`
}

const (
	PortOwnerOtherAtlas = "other_atlas_instance"
	PortOwnerOtherApp   = "other_application"
)

type ServiceOptions struct {
	OpenBrowser bool
	Foreground  bool
}

// Workspace is the canonical bound workspace. Actions and Queries remain
// the authoritative mutation/query services.
type Workspace struct {
	Root    string
	ID      string
	Actions *service.ActionService
	Queries *service.QueryService
	Locks   service.WriteLockManager
	closeFn func() error
}

func (w *Workspace) Close() error {
	if w == nil || w.closeFn == nil {
		return nil
	}
	return w.closeFn()
}

const (
	DefaultHomePort                = 7432
	DefaultHomeBind                = "127.0.0.1"
	settingsFormat                 = "atlas_machine_settings_v1"
	registryFormatV2               = "atlas_workspace_registry_v2"
	GlobalMCPSubcommand            = "mcp"
	GlobalMCPServe                 = "serve"
	GlobalMCPFlag                  = "--global"
	GlobalMCPProfileFlag           = "--tool-profile"
	GlobalMCPProfile               = "workflow"
	GlobalMCPToolNameStyleFlag     = "--tool-name-style"
	GlobalMCPToolNameStylePortable = "portable"
	GlobalMCPServerName            = "atlas-tasker"
	PathGrantInit                  = "init"
	PathGrantRegister              = "register"
	PathGrantRepair                = "repair"
	PathGrantSourceHome            = "home"
	HomeLaunchdLabel               = "com.atlas-tasker.home"
	HomeSystemdService             = "atlas-home.service"
	HomeServiceMarker              = "Atlas-owned Home service. Do not edit by hand."
)
