package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/myrrazor/atlas-tasker/internal/apperr"
	"github.com/myrrazor/atlas-tasker/internal/contracts"
	"github.com/myrrazor/atlas-tasker/internal/storage"
)

type AgentAutoMode string

const (
	AgentAutoModeNotify  AgentAutoMode = "notify"
	AgentAutoModeCommand AgentAutoMode = "command"
)

type AgentAutoConfig struct {
	AgentID   string          `json:"agent_id"`
	Mode      AgentAutoMode   `json:"mode"`
	Argv      []string        `json:"argv,omitempty"`
	UpdatedAt time.Time       `json:"updated_at"`
	UpdatedBy contracts.Actor `json:"updated_by,omitempty"`
}

type AgentWakeupState string

const (
	AgentWakeupPending  AgentWakeupState = "pending"
	AgentWakeupAcked    AgentWakeupState = "acked"
	AgentWakeupLaunched AgentWakeupState = "launched"
	AgentWakeupFailed   AgentWakeupState = "failed"
)

type AgentWakeup struct {
	WakeupID        string            `json:"wakeup_id"`
	TicketID        string            `json:"ticket_id"`
	BlockerTicketID string            `json:"blocker_ticket_id,omitempty"`
	Source          string            `json:"source,omitempty"`
	ScheduledAt     time.Time         `json:"scheduled_at,omitempty"`
	Actor           contracts.Actor   `json:"actor"`
	AgentID         string            `json:"agent_id"`
	State           AgentWakeupState  `json:"state"`
	Mode            AgentAutoMode     `json:"mode"`
	Reason          string            `json:"reason"`
	Command         []string          `json:"command,omitempty"`
	ProcessID       int               `json:"process_id,omitempty"`
	Error           string            `json:"error,omitempty"`
	CreatedAt       time.Time         `json:"created_at"`
	AckedAt         time.Time         `json:"acked_at,omitempty"`
	Metadata        map[string]string `json:"metadata,omitempty"`
}

type AgentWakeupStore struct {
	Root string
}

func (s AgentWakeupStore) SaveWakeup(wakeup AgentWakeup) error {
	if strings.TrimSpace(wakeup.WakeupID) == "" {
		return fmt.Errorf("wakeup_id is required")
	}
	if err := os.MkdirAll(agentWakeupsDir(s.Root), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(wakeup, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.wakeupPath(wakeup.WakeupID), append(raw, '\n'), 0o644)
}

func (s AgentWakeupStore) LoadWakeup(id string) (AgentWakeup, error) {
	raw, err := os.ReadFile(s.wakeupPath(id))
	if err != nil {
		return AgentWakeup{}, err
	}
	var wakeup AgentWakeup
	if err := json.Unmarshal(raw, &wakeup); err != nil {
		return AgentWakeup{}, err
	}
	return wakeup, nil
}

func (s AgentWakeupStore) ListWakeups(agentID string) ([]AgentWakeup, error) {
	entries, err := os.ReadDir(agentWakeupsDir(s.Root))
	if err != nil {
		if os.IsNotExist(err) {
			return []AgentWakeup{}, nil
		}
		return nil, err
	}
	items := make([]AgentWakeup, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		item, err := s.LoadWakeup(strings.TrimSuffix(entry.Name(), ".json"))
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(agentID) != "" && item.AgentID != strings.TrimSpace(agentID) {
			continue
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		if !items[i].CreatedAt.Equal(items[j].CreatedAt) {
			return items[i].CreatedAt.After(items[j].CreatedAt)
		}
		return items[i].WakeupID < items[j].WakeupID
	})
	return items, nil
}

func (s AgentWakeupStore) Exists(id string) bool {
	_, err := os.Stat(s.wakeupPath(id))
	return err == nil
}

func (s AgentWakeupStore) wakeupPath(id string) string {
	return filepath.Join(agentWakeupsDir(s.Root), safeFileStem(id)+".json")
}

type AgentAutoStore struct {
	Root string
}

func (s AgentAutoStore) SaveConfig(config AgentAutoConfig) error {
	config.AgentID = strings.TrimSpace(config.AgentID)
	if config.AgentID == "" {
		return fmt.Errorf("agent_id is required")
	}
	if err := validateAgentAutoConfig(config); err != nil {
		return err
	}
	if err := os.MkdirAll(agentAutoDir(s.Root), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(agentAutoDir(s.Root), safeFileStem(config.AgentID)+".json"), append(raw, '\n'), 0o644)
}

func (s AgentAutoStore) LoadConfig(agentID string) (AgentAutoConfig, error) {
	raw, err := os.ReadFile(filepath.Join(agentAutoDir(s.Root), safeFileStem(agentID)+".json"))
	if err != nil {
		if os.IsNotExist(err) {
			return AgentAutoConfig{AgentID: strings.TrimSpace(agentID), Mode: AgentAutoModeNotify}, nil
		}
		return AgentAutoConfig{}, err
	}
	var config AgentAutoConfig
	if err := json.Unmarshal(raw, &config); err != nil {
		return AgentAutoConfig{}, err
	}
	if config.Mode == "" {
		config.Mode = AgentAutoModeNotify
	}
	return config, validateAgentAutoConfig(config)
}

func (s AgentAutoStore) DeleteConfig(agentID string) error {
	err := os.Remove(filepath.Join(agentAutoDir(s.Root), safeFileStem(agentID)+".json"))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func validateAgentAutoConfig(config AgentAutoConfig) error {
	switch config.Mode {
	case "", AgentAutoModeNotify:
		return nil
	case AgentAutoModeCommand:
		if len(config.Argv) == 0 || strings.TrimSpace(config.Argv[0]) == "" {
			return fmt.Errorf("command mode requires at least one argv value")
		}
		if isShellInterpreter(config.Argv[0]) {
			return fmt.Errorf("command mode refuses shell interpreters; provide the agent executable and arguments directly")
		}
		return nil
	default:
		return fmt.Errorf("invalid agent auto mode: %s", config.Mode)
	}
}

func (s *QueryService) AgentWakeups(ctx context.Context, agentID string) ([]AgentWakeup, error) {
	return AgentWakeupStore{Root: s.Root}.ListWakeups(agentID)
}

func (s *QueryService) AgentWakeup(ctx context.Context, wakeupID string) (AgentWakeup, error) {
	return AgentWakeupStore{Root: s.Root}.LoadWakeup(wakeupID)
}

func (s *QueryService) AgentAutoStatus(ctx context.Context, agentID string) (AgentAutoConfig, error) {
	if strings.TrimSpace(agentID) == "" {
		return AgentAutoConfig{}, fmt.Errorf("agent id is required")
	}
	return AgentAutoStore{Root: s.Root}.LoadConfig(agentID)
}

func (s *ActionService) SetAgentAuto(ctx context.Context, agentID string, mode AgentAutoMode, argv []string, actor contracts.Actor, reason string) (AgentAutoConfig, error) {
	return withWriteLock(ctx, s.LockManager, "set agent auto", func(ctx context.Context) (AgentAutoConfig, error) {
		if actor != contracts.Actor("human:owner") {
			return AgentAutoConfig{}, apperr.New(apperr.CodePermissionDenied, "agent auto mode can only be configured by human:owner")
		}
		if strings.TrimSpace(reason) == "" {
			return AgentAutoConfig{}, apperr.New(apperr.CodeInvalidInput, "agent auto mode requires a reason")
		}
		config := AgentAutoConfig{AgentID: strings.TrimSpace(agentID), Mode: mode, Argv: cleanArgv(argv), UpdatedAt: s.now(), UpdatedBy: actor}
		if config.Mode == "" {
			config.Mode = AgentAutoModeNotify
		}
		if err := validateAgentAutoConfig(config); err != nil {
			return AgentAutoConfig{}, apperr.New(apperr.CodeInvalidInput, err.Error())
		}
		event, err := s.newEvent(ctx, workspaceProjectKey, config.UpdatedAt, actor, reason, contracts.EventAgentUpdated, "", map[string]any{"agent_id": config.AgentID, "auto": config})
		if err != nil {
			return AgentAutoConfig{}, err
		}
		if err := s.commitMutation(ctx, "set agent auto", "agent_auto", event, func(context.Context) error {
			return AgentAutoStore{Root: s.Root}.SaveConfig(config)
		}); err != nil {
			return AgentAutoConfig{}, err
		}
		return config, nil
	})
}

func (s *ActionService) DisableAgentAuto(ctx context.Context, agentID string, actor contracts.Actor, reason string) (AgentAutoConfig, error) {
	return withWriteLock(ctx, s.LockManager, "disable agent auto", func(ctx context.Context) (AgentAutoConfig, error) {
		if actor != contracts.Actor("human:owner") {
			return AgentAutoConfig{}, apperr.New(apperr.CodePermissionDenied, "agent auto mode can only be configured by human:owner")
		}
		if strings.TrimSpace(reason) == "" {
			return AgentAutoConfig{}, apperr.New(apperr.CodeInvalidInput, "agent auto mode requires a reason")
		}
		config := AgentAutoConfig{AgentID: strings.TrimSpace(agentID), Mode: AgentAutoModeNotify, UpdatedAt: s.now(), UpdatedBy: actor}
		event, err := s.newEvent(ctx, workspaceProjectKey, config.UpdatedAt, actor, reason, contracts.EventAgentUpdated, "", map[string]any{"agent_id": config.AgentID, "auto": config})
		if err != nil {
			return AgentAutoConfig{}, err
		}
		store := AgentAutoStore{Root: s.Root}
		if err := s.commitMutation(ctx, "disable agent auto", "agent_auto", event, func(context.Context) error {
			if err := store.DeleteConfig(config.AgentID); err != nil {
				return err
			}
			return store.SaveConfig(config)
		}); err != nil {
			return AgentAutoConfig{}, err
		}
		return config, nil
	})
}

func (s *ActionService) AckAgentWakeup(ctx context.Context, wakeupID string, actor contracts.Actor, reason string) (AgentWakeup, error) {
	return withWriteLock(ctx, s.LockManager, "ack agent wakeup", func(ctx context.Context) (AgentWakeup, error) {
		if !actor.IsValid() {
			return AgentWakeup{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid actor: %s", actor))
		}
		if strings.TrimSpace(reason) == "" {
			return AgentWakeup{}, apperr.New(apperr.CodeInvalidInput, "ack requires a reason")
		}
		store := AgentWakeupStore{Root: s.Root}
		wakeup, err := store.LoadWakeup(wakeupID)
		if err != nil {
			return AgentWakeup{}, err
		}
		wakeup.State = AgentWakeupAcked
		wakeup.AckedAt = s.now()
		event, err := s.newEvent(ctx, workspaceProjectKey, wakeup.AckedAt, actor, reason, contracts.EventAgentUpdated, wakeup.TicketID, map[string]any{"wakeup": wakeup, "acked": true})
		if err != nil {
			return AgentWakeup{}, err
		}
		if err := s.commitMutation(ctx, "ack agent wakeup", "agent_wakeup", event, func(context.Context) error {
			return store.SaveWakeup(wakeup)
		}); err != nil {
			return AgentWakeup{}, err
		}
		return wakeup, nil
	})
}

func (s *ActionService) emitAgentWakeups(ctx context.Context, event contracts.Event) {
	if !ticketCompletionEvent(event) || strings.TrimSpace(event.TicketID) == "" {
		return
	}
	completed, err := s.Tickets.GetTicket(ctx, event.TicketID)
	if err != nil || completed.Status != contracts.StatusDone {
		return
	}
	tickets, err := s.Tickets.ListTickets(ctx, contracts.TicketListOptions{IncludeArchived: false})
	if err != nil {
		return
	}
	queries := NewQueryService(s.Root, s.Projects, s.Tickets, s.Events, s.Projection, s.Clock)
	for _, candidate := range tickets {
		if candidate.ID == completed.ID || !containsString(candidate.BlockedBy, completed.ID) || contracts.IsTerminalStatus(candidate.Status) {
			continue
		}
		if len(candidate.BlockedBy) == 0 || len(candidate.Assignee) == 0 || !strings.HasPrefix(string(candidate.Assignee), "agent:") {
			continue
		}
		blockers, err := unresolvedBlockersFromStore(ctx, s.Tickets, candidate)
		if err != nil || len(blockers) > 0 {
			continue
		}
		view, err := queries.AgentWork(ctx, candidate.Assignee)
		if err != nil || !agentWakeupEligible(view, candidate) {
			continue
		}
		notice := agentWakeupNotice{Ticket: candidate, BlockerID: completed.ID, Cause: event, Reason: wakeupReasonWorkAvailable}
		if candidate.Status == contracts.StatusBacklog {
			// a persisted `blocked` is left alone -- someone may have set it on
			// purpose for a reason the tracker can't see
			notice = s.promoteUnblockedDependent(ctx, notice)
		}
		if err := s.createAgentWakeup(ctx, notice); err != nil {
			s.recordWakeupFailure(notice, err)
		}
	}
}

const (
	wakeupReasonWorkAvailable = "dependency completed; assigned work is available"
	wakeupReasonPromoted      = "dependency completed; ticket promoted to ready"
)

// what emitAgentWakeups worked out about a dependent before poking its agent
type agentWakeupNotice struct {
	Ticket    contracts.TicketSnapshot
	BlockerID string
	Cause     contracts.Event
	Reason    string
	Metadata  map[string]string
}

// promoteUnblockedDependent moves a backlog dependent to ready so the woken
// agent's own queries actually show it. Best-effort on purpose: the blocker
// completion has already committed, so a failed move degrades to the plain
// wakeup and records why instead of surfacing an error nobody can act on. If
// the move died after its canonical write, its journal entry stays behind for
// doctor and the wakeup commit that follows refuses to reuse the event id, so
// the wakeup lands as a failed record pointing at doctor --repair.
func (s *ActionService) promoteUnblockedDependent(ctx context.Context, notice agentWakeupNotice) agentWakeupNotice {
	cause := notice.Cause
	rootActor := cause.Metadata.RootActor
	if rootActor == "" {
		rootActor = cause.Actor
	}
	promoteCtx := WithEventMetadata(ctx, EventMetaContext{CorrelationID: cause.Metadata.CorrelationID, CausationEventID: cause.EventID, RootActor: rootActor})
	// agent:atlas rather than whoever completed the blocker: they never touched
	// the dependent. The reason keeps the who-did-what in the audit trail.
	// ctx still carries the write lock marker, so this nests without deadlock;
	// the resulting ticket.moved re-enters emitAgentWakeups and bails on the
	// status != done check.
	reason := fmt.Sprintf("unblocked: %s completed by %s", notice.BlockerID, cause.Actor)
	promoted, err := s.MoveTicket(promoteCtx, notice.Ticket.ID, contracts.StatusReady, contracts.ActorAtlasSystem, reason)
	if err != nil {
		notice.Metadata = map[string]string{"promoted": "false", "promotion_error": errorWithCauses(err)}
		return notice
	}
	notice.Ticket = promoted
	notice.Reason = wakeupReasonPromoted
	notice.Metadata = map[string]string{"promoted": "true"}
	return notice
}

func (s *ActionService) createAgentWakeup(ctx context.Context, notice agentWakeupNotice) error {
	ticket := notice.Ticket
	store := AgentWakeupStore{Root: s.Root}
	wakeupID := agentWakeupID(ticket.ID, notice.BlockerID)
	if store.Exists(wakeupID) {
		return nil
	}
	agentID := agentIDFromActor(ticket.Assignee)
	auto, err := AgentAutoStore{Root: s.Root}.LoadConfig(agentID)
	if err != nil {
		auto = AgentAutoConfig{AgentID: agentID, Mode: AgentAutoModeNotify}
	}
	metadata := map[string]string{"causation_event_id": fmt.Sprintf("%d", notice.Cause.EventID)}
	for key, value := range notice.Metadata {
		metadata[key] = value
	}
	wakeup := AgentWakeup{
		WakeupID:        wakeupID,
		TicketID:        ticket.ID,
		BlockerTicketID: notice.BlockerID,
		Actor:           ticket.Assignee,
		AgentID:         agentID,
		State:           AgentWakeupPending,
		Mode:            auto.Mode,
		Reason:          notice.Reason,
		Source:          "dependency",
		CreatedAt:       s.now(),
		Metadata:        metadata,
	}
	if err := s.commitAgentWakeup(ctx, ticket.Project, wakeup); err != nil {
		return err
	}
	if auto.Mode == AgentAutoModeCommand {
		updated := launchAgentWakeupCommand(ctx, s.Root, wakeup, auto)
		return store.SaveWakeup(updated)
	}
	return nil
}

func (s *ActionService) commitAgentWakeup(ctx context.Context, project string, wakeup AgentWakeup) error {
	event, err := s.newEvent(ctx, project, wakeup.CreatedAt, contracts.ActorAtlasSystem, wakeup.Reason, contracts.EventAgentWorkAvailable, wakeup.TicketID, map[string]any{"wakeup": wakeup})
	if err != nil {
		return err
	}
	return s.commitMutation(ctx, "agent work wakeup", "agent_wakeup", event, func(context.Context) error {
		return AgentWakeupStore{Root: s.Root}.SaveWakeup(wakeup)
	})
}

func ticketCompletionEvent(event contracts.Event) bool {
	switch event.Type {
	case contracts.EventTicketMoved, contracts.EventTicketApproved:
		return true
	default:
		return false
	}
}

// agentWakeupEligible decides whether the assignee should be poked about this
// ticket now that its final blocker is done. Anything already available
// qualifies outright (an unblocked backlog ticket lands there as a "promote"
// action). backlog/blocked tickets still parked in pending qualify too when
// stale status is all that's left in the way -- emitAgentWakeups promotes a
// backlog one itself before the wakeup goes out. Real obstacles (disabled
// agent, someone else's lease, missing capability, open gate) keep the wakeup
// suppressed.
func agentWakeupEligible(view AgentWorkView, ticket contracts.TicketSnapshot) bool {
	for _, entry := range view.Available {
		if entry.Ticket.ID == ticket.ID {
			return true
		}
	}
	if ticket.Status != contracts.StatusBacklog && ticket.Status != contracts.StatusBlocked {
		return false
	}
	for _, entry := range view.Pending {
		if entry.Ticket.ID != ticket.ID {
			continue
		}
		for _, code := range entry.ReasonCodes {
			// dependency_blocked here is just the persisted-status echo:
			// emitAgentWakeups already checked every blocker is done.
			if code != AgentWorkReasonNotReadyStatus && code != AgentWorkReasonDependencyBlocked {
				return false
			}
		}
		return true
	}
	return false
}

func agentWakeupID(ticketID, blockerID string) string {
	return fmt.Sprintf("wakeup_%s_after_%s", safeFileStem(ticketID), safeFileStem(blockerID))
}

// recordWakeupFailure keeps a failed wakeup visible in `agent wakeups list`
// instead of dropping it. Wakeups are post-commit side effects, so there is no
// mutation left to fail by the time we get here.
func (s *ActionService) recordWakeupFailure(notice agentWakeupNotice, cause error) {
	ticket := notice.Ticket
	store := AgentWakeupStore{Root: s.Root}
	id := agentWakeupID(ticket.ID, notice.BlockerID)
	wakeup, err := store.LoadWakeup(id)
	if err != nil {
		wakeup = AgentWakeup{
			WakeupID:        id,
			TicketID:        ticket.ID,
			BlockerTicketID: notice.BlockerID,
			Actor:           ticket.Assignee,
			AgentID:         agentIDFromActor(ticket.Assignee),
			Mode:            AgentAutoModeNotify,
			Reason:          wakeupReasonWorkAvailable,
			Source:          "dependency",
			CreatedAt:       s.now(),
		}
	}
	// keep whatever the promotion attempt found out; a failed record that
	// says "promoted=false, here's why" beats one that just says failed
	if len(notice.Metadata) > 0 && wakeup.Metadata == nil {
		wakeup.Metadata = map[string]string{}
	}
	for key, value := range notice.Metadata {
		wakeup.Metadata[key] = value
	}
	wakeup.State = AgentWakeupFailed
	wakeup.Error = errorWithCauses(cause)
	// nowhere left to report to if even this write fails
	_ = store.SaveWakeup(wakeup)
}

// apperr wrappers answer Error() with only their own message, so "event
// append failed after canonical write" hides the disk-full / sqlite-locked /
// whatever underneath. Walk the chain so the record says what actually broke.
func errorWithCauses(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	for cause := errors.Unwrap(err); cause != nil; cause = errors.Unwrap(cause) {
		text := cause.Error()
		if text != "" && !strings.Contains(msg, text) {
			msg += ": " + text
		}
	}
	return msg
}

func launchAgentWakeupCommand(ctx context.Context, root string, wakeup AgentWakeup, config AgentAutoConfig) AgentWakeup {
	wakeup.Command = substituteWakeupArgv(config.Argv, wakeup)
	if err := validateAgentAutoConfig(AgentAutoConfig{AgentID: config.AgentID, Mode: AgentAutoModeCommand, Argv: wakeup.Command}); err != nil {
		wakeup.State = AgentWakeupFailed
		wakeup.Error = err.Error()
		return wakeup
	}
	// Wakeups are post-commit background work. A request or CLI context may be
	// canceled as soon as the triggering response is returned, so do not let
	// that cancellation kill the newly launched agent process.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), wakeup.Command[0], wakeup.Command[1:]...)
	cmd.Dir = root
	if err := cmd.Start(); err != nil {
		wakeup.State = AgentWakeupFailed
		wakeup.Error = err.Error()
		return wakeup
	}
	wakeup.State = AgentWakeupLaunched
	wakeup.ProcessID = cmd.Process.Pid
	_ = cmd.Process.Release()
	return wakeup
}

func substituteWakeupArgv(argv []string, wakeup AgentWakeup) []string {
	out := make([]string, 0, len(argv))
	scheduledAt := ""
	if !wakeup.ScheduledAt.IsZero() {
		scheduledAt = wakeup.ScheduledAt.UTC().Format(time.RFC3339)
	}
	replacements := map[string]string{
		"{ticket_id}":    wakeup.TicketID,
		"{blocker_id}":   wakeup.BlockerTicketID,
		"{agent_id}":     wakeup.AgentID,
		"{actor}":        string(wakeup.Actor),
		"{wakeup_id}":    wakeup.WakeupID,
		"{scheduled_at}": scheduledAt,
	}
	for _, arg := range argv {
		item := arg
		for from, to := range replacements {
			item = strings.ReplaceAll(item, from, to)
		}
		out = append(out, item)
	}
	return out
}

func cleanArgv(argv []string) []string {
	out := make([]string, 0, len(argv))
	for _, arg := range argv {
		arg = strings.TrimSpace(arg)
		if arg != "" {
			out = append(out, arg)
		}
	}
	return out
}

func isShellInterpreter(path string) bool {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(path)))
	switch base {
	case "sh", "bash", "zsh", "fish", "cmd", "cmd.exe", "powershell", "powershell.exe", "pwsh", "pwsh.exe":
		return true
	default:
		return false
	}
}

func safeFileStem(raw string) string {
	raw = strings.TrimSpace(raw)
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	if b.Len() == 0 {
		return "item"
	}
	return b.String()
}

func agentWakeupsDir(root string) string {
	return filepath.Join(storage.TrackerDir(root), "runtime", "agent-wakeups")
}

func agentAutoDir(root string) string {
	return filepath.Join(storage.TrackerDir(root), "agent-auto")
}
