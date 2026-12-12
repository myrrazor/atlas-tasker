package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/myrrazor/atlas-tasker/internal/apperr"
	"github.com/myrrazor/atlas-tasker/internal/contracts"
	"github.com/myrrazor/atlas-tasker/internal/domain"
	"github.com/myrrazor/atlas-tasker/internal/storage"
)

type ActionService struct {
	Root                            string
	Projects                        contracts.ProjectStore
	Tickets                         contracts.TicketStore
	Collaborators                   contracts.CollaboratorStore
	Memberships                     contracts.MembershipStore
	Mentions                        contracts.MentionStore
	SyncRemotes                     contracts.SyncRemoteStore
	SyncJobs                        contracts.SyncJobStore
	Conflicts                       contracts.ConflictStore
	Agents                          contracts.AgentStore
	PermissionProfiles              contracts.PermissionProfileStore
	Runs                            contracts.RunStore
	Runbooks                        contracts.RunbookStore
	Gates                           contracts.GateStore
	Evidence                        contracts.EvidenceStore
	Handoffs                        contracts.HandoffStore
	Changes                         contracts.ChangeStore
	Checks                          contracts.CheckStore
	ImportJobs                      contracts.ImportJobStore
	ExportBundles                   contracts.ExportBundleStore
	RetentionPolicies               contracts.RetentionPolicyStore
	Archives                        contracts.ArchiveRecordStore
	SecurityKeys                    SecurityKeyStore
	TrustBindings                   SecurityTrustStore
	Signatures                      SecuritySignatureStore
	GovernancePolicies              GovernancePolicyStore
	GovernancePacks                 GovernancePackStore
	Classifications                 ClassificationLabelStore
	RedactionRules                  RedactionRuleStore
	RedactionPreviews               RedactionPreviewStore
	AuditReports                    AuditReportStore
	AuditPackets                    AuditPacketStore
	Backups                         BackupSnapshotStore
	RestorePlans                    RestorePlanStore
	GoalManifests                   GoalManifestStore
	Events                          contracts.EventLog
	Projection                      contracts.ProjectionStore
	Clock                           func() time.Time
	LockManager                     WriteLockManager
	Notifier                        Notifier
	Automation                      *AutomationEngine
	StateDir                        string
	Home                            string
	Getenv                          func(string) string
	GOOS                            string
	GitPath                         string
	CheckpointCrashAt               string
	QuietPeriod                     time.Duration
	MaxUnbackedDelay                time.Duration
	MaxEventsPerCheckpoint          int
	WatchInterval                   time.Duration
	GitMaintenanceEvery             int
	RequirePreDestructiveCheckpoint bool
	ScheduleHome                    string
	TrackerBinary                   string
}

func NewActionService(root string, projects contracts.ProjectStore, tickets contracts.TicketStore, events contracts.EventLog, projection contracts.ProjectionStore, clock func() time.Time, locks WriteLockManager, notifier Notifier, automation *AutomationEngine) *ActionService {
	canonicalRoot, err := CanonicalWorkspaceRoot(root)
	if err != nil {
		canonicalRoot = root
	}
	if fm, ok := locks.(FileLockManager); ok {
		fm.Root = canonicalRoot
		locks = fm
	}
	return &ActionService{Root: canonicalRoot, Projects: projects, Tickets: tickets, Collaborators: CollaboratorStore{Root: canonicalRoot}, Memberships: MembershipStore{Root: canonicalRoot}, Mentions: MentionStore{Root: canonicalRoot}, SyncRemotes: SyncRemoteStore{Root: canonicalRoot}, SyncJobs: SyncJobStore{Root: canonicalRoot}, Conflicts: ConflictStore{Root: canonicalRoot}, Agents: AgentStore{Root: canonicalRoot}, PermissionProfiles: PermissionProfileStore{Root: canonicalRoot}, Runs: RunStore{Root: canonicalRoot}, Runbooks: RunbookStore{Root: canonicalRoot}, Gates: GateStore{Root: canonicalRoot}, Evidence: EvidenceStore{Root: canonicalRoot}, Handoffs: HandoffStore{Root: canonicalRoot}, Changes: ChangeStore{Root: canonicalRoot}, Checks: CheckStore{Root: canonicalRoot}, ImportJobs: ImportJobStore{Root: canonicalRoot}, ExportBundles: ExportBundleStore{Root: canonicalRoot}, RetentionPolicies: RetentionPolicyStore{Root: canonicalRoot}, Archives: ArchiveRecordStore{Root: canonicalRoot}, SecurityKeys: SecurityKeyStore{Root: canonicalRoot}, TrustBindings: SecurityTrustStore{Root: canonicalRoot}, Signatures: SecuritySignatureStore{Root: canonicalRoot}, GovernancePolicies: GovernancePolicyStore{Root: canonicalRoot}, GovernancePacks: GovernancePackStore{Root: canonicalRoot}, Classifications: ClassificationLabelStore{Root: canonicalRoot}, RedactionRules: RedactionRuleStore{Root: canonicalRoot}, RedactionPreviews: RedactionPreviewStore{Root: canonicalRoot}, AuditReports: AuditReportStore{Root: canonicalRoot}, AuditPackets: AuditPacketStore{Root: canonicalRoot}, Backups: BackupSnapshotStore{Root: canonicalRoot}, RestorePlans: RestorePlanStore{Root: canonicalRoot}, GoalManifests: GoalManifestStore{Root: canonicalRoot}, Events: events, Projection: projection, Clock: clock, LockManager: locks, Notifier: notifier, Automation: automation}
}

func (s *ActionService) now() time.Time {
	if s.Clock != nil {
		return s.Clock().UTC()
	}
	return time.Now().UTC()
}

func (s *ActionService) journal() MutationJournal {
	return MutationJournal{Root: s.Root, Clock: s.Clock}
}

func (s *ActionService) newEvent(ctx context.Context, project string, at time.Time, actor contracts.Actor, reason string, eventType contracts.EventType, ticketID string, payload any) (contracts.Event, error) {
	if !lockHeld(ctx) {
		return contracts.Event{}, apperr.New(apperr.CodeInternal, "event allocation requires workspace write lock")
	}
	workspaceID, err := ensureWorkspaceIdentity(s.Root)
	if err != nil {
		return contracts.Event{}, err
	}
	eventID, err := s.NextEventID(ctx, project)
	if err != nil {
		return contracts.Event{}, err
	}
	logicalClock, err := s.NextLogicalClock(ctx)
	if err != nil {
		return contracts.Event{}, err
	}
	return contracts.NormalizeEvent(contracts.Event{
		EventID:           eventID,
		EventUID:          contracts.CanonicalEventUID(contracts.Event{EventID: eventID, Timestamp: at.UTC(), OriginWorkspaceID: workspaceID, LogicalClock: logicalClock, Type: eventType, Project: project, TicketID: ticketID, SchemaVersion: contracts.CurrentSchemaVersion}),
		Timestamp:         at.UTC(),
		OriginWorkspaceID: workspaceID,
		LogicalClock:      logicalClock,
		Actor:             actor,
		Reason:            reason,
		Type:              eventType,
		Project:           project,
		TicketID:          ticketID,
		Payload:           payload,
		Metadata:          eventMetadataFromContext(ctx, actor),
		SchemaVersion:     contracts.CurrentSchemaVersion,
	}), nil
}

func (s *ActionService) commitMutation(ctx context.Context, purpose string, canonicalKind string, event contracts.Event, writeCanonical func(context.Context) error) error {
	// A browser reload or tab close cancels the request context between the
	// event append and the projection update, which leaves a pending journal
	// and makes doctor fail. The mutation itself must finish either way.
	ctx = context.WithoutCancel(ctx)
	ctx = contextWithDefaultReplayMode(ctx)
	if lockHeld(ctx) {
		normalized, err := s.normalizeAppendOnlyEvent(ctx, event)
		if err != nil {
			return err
		}
		event = normalized
	} else {
		event = contracts.NormalizeEvent(event)
	}
	journal, err := s.journal().Begin(purpose, canonicalKind, event)
	if err != nil {
		return err
	}
	if writeCanonical != nil {
		if canonicalEventLogSwap(ctx) {
			// remember every id the old log issued before it is replaced
			if err := raiseEventWatermark(ctx, s.Root, s.Events); err != nil {
				_ = s.journal().Complete(journal.ID)
				return err
			}
		}
		if err := writeCanonical(ctx); err != nil {
			_ = s.journal().Complete(journal.ID)
			return err
		}
		updated, markErr := s.journal().Mark(journal, MutationStageCanonicalWritten, "")
		if markErr != nil {
			return apperr.Wrap(apperr.CodeRepairNeeded, markErr, "record canonical mutation stage")
		}
		journal = updated
		if canonicalEventLogSwap(ctx) {
			reallocated, changed, err := s.reallocateAfterLogSwap(ctx, event)
			if err != nil {
				_, _ = s.journal().Mark(journal, journal.Stage, err.Error())
				return apperr.Wrap(apperr.CodeRepairNeeded, err, "reassign event id after event log swap")
			}
			if changed {
				rekeyed, err := s.journal().Rekey(journal, reallocated)
				if err != nil {
					return apperr.Wrap(apperr.CodeRepairNeeded, err, "rekey mutation journal after event log swap")
				}
				journal, event = rekeyed, reallocated
			}
		}
	}
	if err := s.Events.AppendEvent(ctx, event); err != nil {
		_, _ = s.journal().Mark(journal, journal.Stage, err.Error())
		if writeCanonical != nil {
			return apperr.Wrap(apperr.CodeRepairNeeded, err, "event append failed after canonical write")
		}
		return err
	}
	updated, markErr := s.journal().Mark(journal, MutationStageEventAppended, "")
	if markErr != nil {
		return apperr.Wrap(apperr.CodeRepairNeeded, markErr, "record event append stage")
	}
	journal = updated
	if s.Projection != nil {
		if err := s.Projection.ApplyEvent(ctx, event); err != nil {
			_, _ = s.journal().Mark(journal, journal.Stage, err.Error())
			return apperr.Wrap(apperr.CodeRepairNeeded, err, "projection apply failed after event commit")
		}
		updated, markErr = s.journal().Mark(journal, MutationStageProjectionApplied, "")
		if markErr != nil {
			return apperr.Wrap(apperr.CodeRepairNeeded, markErr, "record projection stage")
		}
		journal = updated
	}
	if !historicalReplay(ctx) && s.Notifier != nil {
		_ = s.Notifier.Notify(ctx, event)
	}
	if err := s.journal().Complete(journal.ID); err != nil {
		return apperr.Wrap(apperr.CodeRepairNeeded, err, "finalize mutation journal")
	}
	if !historicalReplay(ctx) {
		s.emitAgentWakeups(ctx, event)
		s.emitReviewWakeups(ctx, event)
	}
	if !historicalReplay(ctx) && s.Automation != nil {
		// The triggering write has committed. Returning a failure here could
		// cause callers to retry a successful write and duplicate its effects.
		if _, err := s.Automation.Run(ctx, s, NewQueryService(s.Root, s.Projects, s.Tickets, s.Events, s.Projection, s.Clock), event); err != nil {
			warnings := s.Automation.Warnings
			if warnings == nil {
				warnings = os.Stderr
			}
			fmt.Fprintf(warnings, "[tracker] warning: %s %s saved. Automation failed: %v\n", event.Type, event.TicketID, err)
		}
	}
	if !historicalReplay(ctx) {
		s.markBackupOutbox(ctx, event)
	}
	return nil
}

func (s *ActionService) commitTicketSnapshotEvent(ctx context.Context, purpose string, ticket contracts.TicketSnapshot, actor contracts.Actor, reason string, eventType contracts.EventType, payload any) error {
	if payload == nil {
		payload = ticket
	}
	event, err := s.newEvent(ctx, ticket.Project, ticket.UpdatedAt, actor, reason, eventType, ticket.ID, payload)
	if err != nil {
		return err
	}
	return s.commitMutation(ctx, purpose, "ticket_snapshot", event, func(ctx context.Context) error {
		return s.UpdateTicket(ctx, ticket)
	})
}

func (s *ActionService) NextEventID(ctx context.Context, project string) (int64, error) {
	return withWriteLock(ctx, s.LockManager, "allocate event id", func(ctx context.Context) (int64, error) {
		events, err := s.Events.StreamEvents(ctx, project, 0)
		if err != nil {
			return 0, err
		}
		mark, err := loadEventWatermark(s.Root)
		if err != nil {
			return 0, err
		}
		maxID := mark.Projects[project]
		for _, event := range events {
			if event.EventID > maxID {
				maxID = event.EventID
			}
		}
		return maxID + 1, nil
	})
}

func (s *ActionService) NextLogicalClock(ctx context.Context) (int64, error) {
	return withWriteLock(ctx, s.LockManager, "allocate logical clock", func(ctx context.Context) (int64, error) {
		events, err := s.Events.StreamEvents(ctx, "", 0)
		if err != nil {
			return 0, err
		}
		mark, err := loadEventWatermark(s.Root)
		if err != nil {
			return 0, err
		}
		maxClock := mark.LogicalClock
		for _, event := range events {
			if event.LogicalClock > maxClock {
				maxClock = event.LogicalClock
			}
			if event.LogicalClock == 0 && event.EventID > maxClock {
				maxClock = event.EventID
			}
		}
		return maxClock + 1, nil
	})
}

func (s *ActionService) CreateProject(ctx context.Context, project contracts.Project) error {
	_, err := withWriteLock(ctx, s.LockManager, "create project", func(ctx context.Context) (struct{}, error) {
		return struct{}{}, s.Projects.CreateProject(ctx, contracts.NormalizeProject(project))
	})
	return err
}

func (s *ActionService) UpdateProject(ctx context.Context, project contracts.Project) error {
	_, err := withWriteLock(ctx, s.LockManager, "update project", func(ctx context.Context) (struct{}, error) {
		return struct{}{}, s.Projects.UpdateProject(ctx, contracts.NormalizeProject(project))
	})
	return err
}

func (s *ActionService) SaveAgentProfile(ctx context.Context, profile contracts.AgentProfile, actor contracts.Actor, reason string) (contracts.AgentProfile, error) {
	return s.saveAgentProfile(ctx, profile, actor, reason, false)
}

// CreateAgentProfile checks the canonical ID while holding the same lock as the write.
func (s *ActionService) CreateAgentProfile(ctx context.Context, profile contracts.AgentProfile, actor contracts.Actor, reason string) (contracts.AgentProfile, error) {
	return s.saveAgentProfile(ctx, profile, actor, reason, true)
}

func (s *ActionService) saveAgentProfile(ctx context.Context, profile contracts.AgentProfile, actor contracts.Actor, reason string, createOnly bool) (contracts.AgentProfile, error) {
	return withWriteLock(ctx, s.LockManager, "save agent profile", func(ctx context.Context) (contracts.AgentProfile, error) {
		if !actor.IsValid() {
			return contracts.AgentProfile{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid actor: %s", actor))
		}
		profile.AgentID = sanitizeAgentID(profile.AgentID)
		existing, err := s.Agents.LoadAgent(ctx, profile.AgentID)
		eventType := contracts.EventAgentCreated
		if err == nil {
			if createOnly {
				return contracts.AgentProfile{}, apperr.New(apperr.CodeConflict, fmt.Sprintf("agent %s already exists", profile.AgentID))
			}
			eventType = contracts.EventAgentUpdated
			if strings.TrimSpace(profile.DisplayName) == "" {
				profile.DisplayName = existing.DisplayName
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return contracts.AgentProfile{}, err
		}
		event, err := s.newEvent(ctx, workspaceProjectKey, s.now(), actor, reason, eventType, "", profile)
		if err != nil {
			return contracts.AgentProfile{}, err
		}
		if err := s.commitMutation(ctx, "save agent profile", "agent_profile", event, func(ctx context.Context) error {
			return s.Agents.SaveAgent(ctx, profile)
		}); err != nil {
			return contracts.AgentProfile{}, err
		}
		return profile, nil
	})
}

func (s *ActionService) SetAgentEnabled(ctx context.Context, agentID string, enabled bool, actor contracts.Actor, reason string) (contracts.AgentProfile, error) {
	return withWriteLock(ctx, s.LockManager, "set agent enabled", func(ctx context.Context) (contracts.AgentProfile, error) {
		if !actor.IsValid() {
			return contracts.AgentProfile{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid actor: %s", actor))
		}
		profile, err := s.Agents.LoadAgent(ctx, agentID)
		if err != nil {
			return contracts.AgentProfile{}, err
		}
		profile.Enabled = enabled
		eventType := contracts.EventAgentDisabled
		if enabled {
			eventType = contracts.EventAgentEnabled
		}
		event, err := s.newEvent(ctx, workspaceProjectKey, s.now(), actor, reason, eventType, "", profile)
		if err != nil {
			return contracts.AgentProfile{}, err
		}
		if err := s.commitMutation(ctx, "set agent enabled", "agent_profile", event, func(ctx context.Context) error {
			return s.Agents.SaveAgent(ctx, profile)
		}); err != nil {
			return contracts.AgentProfile{}, err
		}
		return profile, nil
	})
}

func (s *ActionService) CreateTicket(ctx context.Context, ticket contracts.TicketSnapshot) error {
	_, err := withWriteLock(ctx, s.LockManager, "create ticket snapshot", func(ctx context.Context) (struct{}, error) {
		return struct{}{}, s.Tickets.CreateTicket(ctx, contracts.NormalizeTicketSnapshot(ticket))
	})
	return err
}

func (s *ActionService) UpdateTicket(ctx context.Context, ticket contracts.TicketSnapshot) error {
	_, err := withWriteLock(ctx, s.LockManager, "update ticket snapshot", func(ctx context.Context) (struct{}, error) {
		return struct{}{}, s.Tickets.UpdateTicket(ctx, contracts.NormalizeTicketSnapshot(ticket))
	})
	return err
}

func (s *ActionService) SoftDeleteTicket(ctx context.Context, id string, actor contracts.Actor, reason string) error {
	_, err := withWriteLock(ctx, s.LockManager, "soft delete ticket", func(ctx context.Context) (struct{}, error) {
		return struct{}{}, s.Tickets.SoftDeleteTicket(ctx, id, actor, reason)
	})
	return err
}

func (s *ActionService) AppendAndProject(ctx context.Context, event contracts.Event) error {
	_, err := withWriteLock(ctx, s.LockManager, "append and project event", func(ctx context.Context) (struct{}, error) {
		normalized, err := s.normalizeAppendOnlyEvent(ctx, event)
		if err != nil {
			return struct{}{}, err
		}
		return struct{}{}, s.commitMutation(ctx, "append and project event", "event_only", normalized, nil)
	})
	return err
}

func (s *ActionService) normalizeAppendOnlyEvent(ctx context.Context, event contracts.Event) (contracts.Event, error) {
	event = contracts.NormalizeEvent(event)
	if event.OriginWorkspaceID == "" {
		workspaceID, err := ensureWorkspaceIdentity(s.Root)
		if err != nil {
			return contracts.Event{}, err
		}
		event.OriginWorkspaceID = workspaceID
	}
	if event.LogicalClock == 0 {
		next, err := s.NextLogicalClock(ctx)
		if err != nil {
			return contracts.Event{}, err
		}
		event.LogicalClock = next
	}
	if event.EventUID == "" {
		event.EventUID = contracts.CanonicalEventUID(event)
	}
	return contracts.NormalizeEvent(event), nil
}

func (s *ActionService) AllocateTicketID(ctx context.Context, project string) (string, error) {
	return withWriteLock(ctx, s.LockManager, "allocate ticket id", func(ctx context.Context) (string, error) {
		tickets, err := s.Tickets.ListTickets(ctx, contracts.TicketListOptions{Project: strings.TrimSpace(project), IncludeArchived: true})
		if err != nil {
			return "", err
		}
		max := 0
		prefix := strings.TrimSpace(project) + "-"
		for _, ticket := range tickets {
			if !strings.HasPrefix(ticket.ID, prefix) {
				continue
			}
			raw := strings.TrimPrefix(ticket.ID, prefix)
			n, err := strconv.Atoi(raw)
			if err == nil && n > max {
				max = n
			}
		}
		return fmt.Sprintf("%s-%d", strings.TrimSpace(project), max+1), nil
	})
}

func (s *ActionService) CreateTrackedTicket(ctx context.Context, ticket contracts.TicketSnapshot, actor contracts.Actor, reason string) (contracts.TicketSnapshot, error) {
	return withWriteLock(ctx, s.LockManager, "create tracked ticket", func(ctx context.Context) (contracts.TicketSnapshot, error) {
		if !actor.IsValid() {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid actor: %s", actor))
		}
		if _, err := s.Projects.GetProject(ctx, ticket.Project); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		normalized := contracts.NormalizeTicketSnapshot(ticket)
		if strings.TrimSpace(normalized.ID) == "" {
			id, err := s.AllocateTicketID(ctx, normalized.Project)
			if err != nil {
				return contracts.TicketSnapshot{}, err
			}
			normalized.ID = id
		}
		if normalized.SchemaVersion == 0 {
			normalized.SchemaVersion = contracts.CurrentSchemaVersion
		}
		normalized.Parent = strings.TrimSpace(normalized.Parent)
		if normalized.Parent != "" {
			mapped, err := s.loadTicketsMap(ctx)
			if err != nil {
				return contracts.TicketSnapshot{}, err
			}
			mapped[normalized.ID] = normalized
			if err := domain.ApplyLink(mapped, normalized.ID, normalized.Parent, domain.LinkParent); err != nil {
				return contracts.TicketSnapshot{}, apperr.New(apperr.CodeInvalidInput, err.Error())
			}
		}
		if normalized.Reviewer == "" {
			policy, err := resolveEffectivePolicy(ctx, s.Root, s.Projects, s.Tickets, normalized)
			if err != nil {
				return contracts.TicketSnapshot{}, err
			}
			if policy.RequiredReviewer != "" {
				normalized.Reviewer = policy.RequiredReviewer
			}
		}
		event, err := s.newEvent(ctx, normalized.Project, normalized.UpdatedAt, actor, reason, contracts.EventTicketCreated, normalized.ID, normalized)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if err := s.commitMutation(ctx, "create tracked ticket", "ticket_snapshot", event, func(ctx context.Context) error {
			return s.CreateTicket(ctx, normalized)
		}); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		return normalized, nil
	})
}

func (s *ActionService) SaveTrackedTicket(ctx context.Context, ticket contracts.TicketSnapshot, actor contracts.Actor, reason string) (contracts.TicketSnapshot, error) {
	return withWriteLock(ctx, s.LockManager, "save tracked ticket", func(ctx context.Context) (contracts.TicketSnapshot, error) {
		if !actor.IsValid() {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid actor: %s", actor))
		}
		normalized := contracts.NormalizeTicketSnapshot(ticket)
		if err := normalized.ValidateForCreate(); err != nil {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid ticket %s: %v", normalized.ID, err))
		}
		before, after, err := s.reviewGateReassignment(ctx, &normalized)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		var payload any = normalized
		if after != nil {
			payload = map[string]any{"ticket": normalized, "gate": *after}
		}
		event, err := s.newEvent(ctx, normalized.Project, normalized.UpdatedAt, actor, reason, contracts.EventTicketUpdated, normalized.ID, payload)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if err := s.commitMutation(ctx, "save tracked ticket", "ticket_snapshot", event, func(ctx context.Context) error {
			if after != nil {
				if err := s.Gates.SaveGate(ctx, *after); err != nil {
					return err
				}
			}
			if err := s.UpdateTicket(ctx, normalized); err != nil {
				if before != nil {
					return errors.Join(err, s.Gates.SaveGate(ctx, *before))
				}
				return err
			}
			return nil
		}); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		return normalized, nil
	})
}

func (s *ActionService) MutateTrackedTicket(ctx context.Context, ticketID string, actor contracts.Actor, reason string, purpose string, mutate func(*contracts.TicketSnapshot) error) (contracts.TicketSnapshot, error) {
	if strings.TrimSpace(purpose) == "" {
		purpose = "mutate tracked ticket"
	}
	return withWriteLock(ctx, s.LockManager, purpose, func(ctx context.Context) (contracts.TicketSnapshot, error) {
		if !actor.IsValid() {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid actor: %s", actor))
		}
		ticket, err := s.Tickets.GetTicket(ctx, ticketID)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if err := mutate(&ticket); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		ticket.UpdatedAt = s.now()
		return s.SaveTrackedTicket(ctx, ticket, actor, reason)
	})
}

func (s *ActionService) DeleteTrackedTicket(ctx context.Context, ticketID string, actor contracts.Actor, reason string) (contracts.TicketSnapshot, error) {
	return withWriteLock(ctx, s.LockManager, "delete tracked ticket", func(ctx context.Context) (contracts.TicketSnapshot, error) {
		if !actor.IsValid() {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid actor: %s", actor))
		}
		ticket, err := s.Tickets.GetTicket(ctx, ticketID)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		now := s.now()
		if ticket.Status != contracts.StatusDone {
			ticket.Status = contracts.StatusCanceled
		}
		ticket.Archived = true
		ticket.UpdatedAt = now
		auditLine := fmt.Sprintf("Archived by %s at %s", actor, now.Format(time.RFC3339))
		if strings.TrimSpace(reason) != "" {
			auditLine += " — " + strings.TrimSpace(reason)
		}
		if strings.TrimSpace(ticket.Notes) == "" {
			ticket.Notes = auditLine
		} else {
			ticket.Notes = strings.TrimSpace(ticket.Notes) + "\n\n" + auditLine
		}
		event, err := s.newEvent(ctx, ticket.Project, now, actor, reason, contracts.EventTicketClosed, ticket.ID, ticket)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if err := s.commitMutation(ctx, "delete tracked ticket", "ticket_snapshot", event, func(ctx context.Context) error {
			return s.UpdateTicket(ctx, ticket)
		}); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		return ticket, nil
	})
}

func (s *ActionService) AssignTicket(ctx context.Context, ticketID string, assignee contracts.Actor, actor contracts.Actor, reason string) (contracts.TicketSnapshot, error) {
	return withWriteLock(ctx, s.LockManager, "assign ticket", func(ctx context.Context) (contracts.TicketSnapshot, error) {
		if !actor.IsValid() {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid actor: %s", actor))
		}
		if assignee != "" && !assignee.IsValid() {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid assignee actor: %s", assignee))
		}
		ticket, err := s.Tickets.GetTicket(ctx, ticketID)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		ticket.Assignee = assignee
		ticket.UpdatedAt = s.now()
		return s.SaveTrackedTicket(ctx, ticket, actor, reason)
	})
}

func (s *ActionService) CommentTicket(ctx context.Context, ticketID string, body string, actor contracts.Actor, reason string) error {
	_, err := withWriteLock(ctx, s.LockManager, "comment ticket", func(ctx context.Context) (struct{}, error) {
		if !actor.IsValid() {
			return struct{}{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid actor: %s", actor))
		}
		body = strings.TrimSpace(body)
		if body == "" {
			return struct{}{}, apperr.New(apperr.CodeInvalidInput, "comment body is required in v1 non-interactive mode")
		}
		ticket, err := s.Tickets.GetTicket(ctx, ticketID)
		if err != nil {
			return struct{}{}, err
		}
		now := s.now()
		event, err := s.newEvent(ctx, ticket.Project, now, actor, reason, contracts.EventTicketCommented, ticket.ID, map[string]any{"body": body})
		if err != nil {
			return struct{}{}, err
		}
		mentions, err := s.extractMentions(ctx, event, "ticket_comment", event.EventUID, ticket.ID, body)
		if err != nil {
			return struct{}{}, err
		}
		if err := s.commitMutation(ctx, "comment ticket", "comment", event, func(ctx context.Context) error {
			for _, mention := range mentions.Mentions {
				if err := s.Mentions.SaveMention(ctx, mention); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return struct{}{}, err
		}
		if err := s.recordMentionEvents(ctx, ticket.Project, actor, reason, mentions.Mentions); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, nil
	})
	return err
}

// A link writes both tickets. Catch pre-existing invalid snapshots before
// the first file is changed, including when a structured import adds links.
func validateLinkedTickets(mapped map[string]contracts.TicketSnapshot, id, otherID string) error {
	for _, key := range []string{strings.TrimSpace(id), strings.TrimSpace(otherID)} {
		if err := mapped[key].ValidateForCreate(); err != nil {
			return apperr.Wrap(apperr.CodeRepairNeeded, err, "invalid ticket %s: %v", key, err)
		}
	}
	return nil
}

func (s *ActionService) LinkTickets(ctx context.Context, id string, otherID string, kind domain.LinkKind, actor contracts.Actor, reason string) (contracts.Event, error) {
	return withWriteLock(ctx, s.LockManager, "link tickets", func(ctx context.Context) (contracts.Event, error) {
		if !actor.IsValid() {
			return contracts.Event{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid actor: %s", actor))
		}
		mapped, err := s.loadTicketsMap(ctx)
		if err != nil {
			return contracts.Event{}, err
		}
		if err := domain.ApplyLink(mapped, id, otherID, kind); err != nil {
			return contracts.Event{}, err
		}
		if err := validateLinkedTickets(mapped, id, otherID); err != nil {
			return contracts.Event{}, err
		}
		now := s.now()
		trimmedOther := strings.TrimSpace(otherID)
		for _, ticketID := range []string{strings.TrimSpace(id), trimmedOther} {
			ticket := mapped[ticketID]
			ticket.UpdatedAt = now
			mapped[ticketID] = ticket
		}
		event, err := s.newEvent(ctx, mapped[strings.TrimSpace(id)].Project, now, actor, reason, contracts.EventTicketLinked, strings.TrimSpace(id), map[string]any{
			"id":           strings.TrimSpace(id),
			"other_id":     trimmedOther,
			"kind":         kind,
			"ticket":       mapped[strings.TrimSpace(id)],
			"other_ticket": mapped[trimmedOther],
		})
		if err != nil {
			return contracts.Event{}, err
		}
		if err := s.commitMutation(ctx, "link tickets", "multi_ticket_snapshot", event, func(ctx context.Context) error {
			for _, ticketID := range []string{strings.TrimSpace(id), trimmedOther} {
				if err := s.UpdateTicket(ctx, mapped[ticketID]); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return contracts.Event{}, err
		}
		return event, nil
	})
}

func (s *ActionService) UnlinkTickets(ctx context.Context, id string, otherID string, actor contracts.Actor, reason string) (contracts.Event, error) {
	return withWriteLock(ctx, s.LockManager, "unlink tickets", func(ctx context.Context) (contracts.Event, error) {
		if !actor.IsValid() {
			return contracts.Event{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid actor: %s", actor))
		}
		mapped, err := s.loadTicketsMap(ctx)
		if err != nil {
			return contracts.Event{}, err
		}
		if err := domain.RemoveLink(mapped, id, otherID); err != nil {
			return contracts.Event{}, err
		}
		if err := validateLinkedTickets(mapped, id, otherID); err != nil {
			return contracts.Event{}, err
		}
		now := s.now()
		trimmedID := strings.TrimSpace(id)
		trimmedOther := strings.TrimSpace(otherID)
		for _, ticketID := range []string{trimmedID, trimmedOther} {
			ticket := mapped[ticketID]
			ticket.UpdatedAt = now
			mapped[ticketID] = ticket
		}
		event, err := s.newEvent(ctx, mapped[trimmedID].Project, now, actor, reason, contracts.EventTicketUnlinked, trimmedID, map[string]any{
			"id":           trimmedID,
			"other_id":     trimmedOther,
			"ticket":       mapped[trimmedID],
			"other_ticket": mapped[trimmedOther],
		})
		if err != nil {
			return contracts.Event{}, err
		}
		if err := s.commitMutation(ctx, "unlink tickets", "multi_ticket_snapshot", event, func(ctx context.Context) error {
			for _, ticketID := range []string{trimmedID, trimmedOther} {
				if err := s.UpdateTicket(ctx, mapped[ticketID]); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return contracts.Event{}, err
		}
		return event, nil
	})
}

func (s *ActionService) ClaimTicket(ctx context.Context, ticketID string, actor contracts.Actor, reason string) (contracts.TicketSnapshot, error) {
	return withWriteLock(ctx, s.LockManager, "claim ticket", func(ctx context.Context) (contracts.TicketSnapshot, error) {
		if !actor.IsValid() {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid actor: %s", actor))
		}
		ticket, err := s.Tickets.GetTicket(ctx, ticketID)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if err := checkClaimAssignee(ticket, actor); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if ticket.Lease.Actor != "" && !ticket.Lease.Active(s.now()) {
			if _, err := s.expireLease(ctx, &ticket, "lease expired before claim"); err != nil {
				return contracts.TicketSnapshot{}, err
			}
		}
		if ticket.Lease.Active(s.now()) && ticket.Lease.Actor == actor {
			return ticket, nil
		}
		if ticket.Lease.Active(s.now()) && ticket.Lease.Actor != actor {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodeConflict, fmt.Sprintf("ticket %s is already claimed by %s", ticket.ID, ticket.Lease.Actor))
		}
		policy, err := resolveEffectivePolicy(ctx, s.Root, s.Projects, s.Tickets, ticket)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if !workerAllowedByPolicy(policy, actor) {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodePermissionDenied, fmt.Sprintf("actor %s is not allowed by effective policy", actor))
		}

		kind := contracts.LeaseKindWork
		if ticket.Status == contracts.StatusInReview {
			policy, err := resolveEffectivePolicy(ctx, s.Root, s.Projects, s.Tickets, ticket)
			if err != nil {
				return contracts.TicketSnapshot{}, err
			}
			if actor != effectiveReviewer(ticket, policy) && actor != contracts.Actor("human:owner") {
				return contracts.TicketSnapshot{}, apperr.New(apperr.CodePermissionDenied, "review claims must belong to the reviewer or owner")
			}
			kind = contracts.LeaseKindReview
		}
		now := s.now()
		ticket.Lease = contracts.LeaseState{
			Actor:           actor,
			Kind:            kind,
			AcquiredAt:      now,
			ExpiresAt:       now.Add(policy.LeaseTTL),
			LastHeartbeatAt: now,
		}
		ticket.UpdatedAt = now
		if err := s.commitTicketSnapshotEvent(ctx, "claim ticket", ticket, actor, reason, contracts.EventTicketClaimed, ticket); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		return ticket, nil
	})
}

func checkClaimAssignee(ticket contracts.TicketSnapshot, actor contracts.Actor) error {
	// Review work belongs to the reviewer; its implementation assignee remains
	// on the ticket while the review lease is acquired.
	if ticket.Status != contracts.StatusInReview && ticket.Assignee != "" && ticket.Assignee != actor {
		return apperr.New(apperr.CodeConflict, fmt.Sprintf("ticket %s is assigned to %s; reassign it explicitly before claiming", ticket.ID, ticket.Assignee))
	}
	return nil
}

func (s *ActionService) ReleaseTicket(ctx context.Context, ticketID string, actor contracts.Actor, reason string) (contracts.TicketSnapshot, error) {
	return withWriteLock(ctx, s.LockManager, "release ticket", func(ctx context.Context) (contracts.TicketSnapshot, error) {
		if !actor.IsValid() {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid actor: %s", actor))
		}
		ticket, err := s.Tickets.GetTicket(ctx, ticketID)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if ticket.Lease.Actor == "" {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodeConflict, fmt.Sprintf("ticket %s is not claimed", ticket.ID))
		}
		if ticket.Lease.Actor != actor && actor != contracts.Actor("human:owner") {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodePermissionDenied, fmt.Sprintf("ticket %s is claimed by %s", ticket.ID, ticket.Lease.Actor))
		}
		now := s.now()
		ticket.Lease = contracts.LeaseState{}
		ticket.UpdatedAt = now
		if err := s.commitTicketSnapshotEvent(ctx, "release ticket", ticket, actor, reason, contracts.EventTicketReleased, ticket); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		return ticket, nil
	})
}

func (s *ActionService) HeartbeatTicket(ctx context.Context, ticketID string, actor contracts.Actor, reason string) (contracts.TicketSnapshot, error) {
	return withWriteLock(ctx, s.LockManager, "heartbeat ticket", func(ctx context.Context) (contracts.TicketSnapshot, error) {
		if !actor.IsValid() {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid actor: %s", actor))
		}
		ticket, err := s.Tickets.GetTicket(ctx, ticketID)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if ticket.Lease.Actor == "" || ticket.Lease.Actor != actor || !ticket.Lease.Active(s.now()) {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodePermissionDenied, fmt.Sprintf("actor %s does not hold an active lease on %s", actor, ticket.ID))
		}
		policy, err := resolveEffectivePolicy(ctx, s.Root, s.Projects, s.Tickets, ticket)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		now := s.now()
		ticket.Lease.LastHeartbeatAt = now
		ticket.Lease.ExpiresAt = now.Add(policy.LeaseTTL)
		ticket.UpdatedAt = now
		if err := s.commitTicketSnapshotEvent(ctx, "heartbeat ticket", ticket, actor, reason, contracts.EventTicketHeartbeat, ticket); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		return ticket, nil
	})
}

func (s *ActionService) SweepExpiredClaims(ctx context.Context, actor contracts.Actor, reason string) ([]contracts.TicketSnapshot, error) {
	return withWriteLock(ctx, s.LockManager, "sweep expired claims", func(ctx context.Context) ([]contracts.TicketSnapshot, error) {
		if !actor.IsValid() {
			return nil, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid actor: %s", actor))
		}
		tickets, err := s.Tickets.ListTickets(ctx, contracts.TicketListOptions{IncludeArchived: false})
		if err != nil {
			return nil, err
		}
		expired := make([]contracts.TicketSnapshot, 0)
		for _, ticket := range tickets {
			if ticket.Lease.Actor == "" || ticket.Lease.Active(s.now()) || ticket.Lease.ExpiresAt.IsZero() {
				continue
			}
			updated, err := s.expireLease(ctx, &ticket, reason)
			if err != nil {
				return nil, err
			}
			expired = append(expired, updated)
		}
		return expired, nil
	})
}

func (s *ActionService) MoveTicket(ctx context.Context, ticketID string, to contracts.Status, actor contracts.Actor, reason string) (contracts.TicketSnapshot, error) {
	return withWriteLock(ctx, s.LockManager, "move ticket", func(ctx context.Context) (contracts.TicketSnapshot, error) {
		if !actor.IsValid() {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid actor: %s", actor))
		}
		ticket, err := s.Tickets.GetTicket(ctx, ticketID)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if ticket.Status == to {
			return ticket, nil
		}
		if to == contracts.StatusDone {
			return s.CompleteTicket(ctx, ticketID, actor, reason)
		}
		if to == contracts.StatusInReview {
			return s.RequestReview(ctx, ticketID, actor, reason)
		}
		if unsafeDependencyProgress(to) {
			if err := s.requireNoUnresolvedDependencies(ctx, ticket); err != nil {
				return contracts.TicketSnapshot{}, err
			}
		}
		policy, err := resolveEffectivePolicy(ctx, s.Root, s.Projects, s.Tickets, ticket)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if err := validateTicketMove(ticket, to); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		now := s.now()
		from := ticket.Status
		priorReviewState := ticket.ReviewState
		ticket.Status = to
		if to == contracts.StatusInProgress && from == contracts.StatusInReview && priorReviewState == contracts.ReviewStateApproved && policy.CompletionMode != contracts.CompletionModeReviewGate {
			ticket.ReviewState = contracts.ReviewStateChangesRequested
		} else {
			ticket.ReviewState = contracts.ReviewStateNone
		}
		if from == contracts.StatusInReview && ticket.Lease.Kind == contracts.LeaseKindReview {
			ticket.Lease = contracts.LeaseState{}
		}
		ticket.UpdatedAt = now
		payload := map[string]any{"from": from, "to": to, "ticket": ticket}
		if overridePayload, err := s.dependencyOverridePayload(ctx, ticket); err != nil {
			return contracts.TicketSnapshot{}, err
		} else if overridePayload != nil {
			payload["dependency_override"] = overridePayload
		}
		if err := s.commitTicketSnapshotEvent(ctx, "move ticket", ticket, actor, reason, contracts.EventTicketMoved, payload); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		return ticket, nil
	})
}

func (s *ActionService) RequestReview(ctx context.Context, ticketID string, actor contracts.Actor, reason string) (contracts.TicketSnapshot, error) {
	return s.RequestReviewWithReviewer(ctx, ticketID, "", actor, reason)
}

func (s *ActionService) RequestReviewWithReviewer(ctx context.Context, ticketID string, reviewer contracts.Actor, actor contracts.Actor, reason string) (contracts.TicketSnapshot, error) {
	return withWriteLock(ctx, s.LockManager, "request review", func(ctx context.Context) (contracts.TicketSnapshot, error) {
		if !actor.IsValid() {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid actor: %s", actor))
		}
		ticket, err := s.Tickets.GetTicket(ctx, ticketID)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if err := domain.ValidateTransition(ticket.Status, contracts.StatusInReview); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if err := s.requireNoUnresolvedDependencies(ctx, ticket); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		policy, err := resolveEffectivePolicy(ctx, s.Root, s.Projects, s.Tickets, ticket)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		reviewer = contracts.Actor(strings.TrimSpace(string(reviewer)))
		if err := validateRequestedReviewer(ticket, policy, reviewer); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if reviewer == "" {
			reviewer = effectiveReviewer(ticket, policy)
		}
		now := s.now()
		ticket.Status = contracts.StatusInReview
		ticket.ReviewState = contracts.ReviewStatePending
		if reviewer != "" {
			ticket.Reviewer = reviewer
		}
		if ticket.Lease.Kind == contracts.LeaseKindWork {
			ticket.Lease = contracts.LeaseState{}
		}
		ticket.UpdatedAt = now
		gate, gateChanged, gateCreated, err := s.ensureTicketReviewGateOpenLocked(ctx, ticket, actor)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if gateCreated {
			ticket.OpenGateIDs = appendStringUnique(ticket.OpenGateIDs, gate.GateID)
		}
		payload := map[string]any{"ticket": ticket}
		if overridePayload, err := s.dependencyOverridePayload(ctx, ticket); err != nil {
			return contracts.TicketSnapshot{}, err
		} else if overridePayload != nil {
			payload["dependency_override"] = overridePayload
		}
		if gate.GateID != "" {
			payload["gate"] = gate
		}
		event, err := s.newEvent(ctx, ticket.Project, now, actor, reason, contracts.EventTicketReviewRequested, ticket.ID, payload)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if err := s.commitMutation(ctx, "request review", "ticket_snapshot", event, func(ctx context.Context) error {
			if gateChanged {
				if err := s.Gates.SaveGate(ctx, gate); err != nil {
					return err
				}
			}
			if err := s.UpdateTicket(ctx, ticket); err != nil {
				if gateCreated {
					_ = os.Remove(storage.GateFile(s.Root, gate.GateID))
				}
				return err
			}
			return nil
		}); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		return ticket, nil
	})
}

func (s *ActionService) ensureTicketReviewGateOpenLocked(ctx context.Context, ticket contracts.TicketSnapshot, actor contracts.Actor) (contracts.GateSnapshot, bool, bool, error) {
	existing, err := s.Gates.ListGates(ctx, ticket.ID)
	if err != nil {
		return contracts.GateSnapshot{}, false, false, err
	}
	runID := strings.TrimSpace(ticket.LatestRunID)
	for _, gate := range existing {
		if gate.Kind == contracts.GateKindReview && gate.State == contracts.GateStateOpen {
			required := strings.TrimSpace(string(ticket.Reviewer))
			if gate.RequiredAgentID != required {
				gate.RequiredAgentID = required
				return gate, true, false, gate.Validate()
			}
			return gate, false, false, nil
		}
	}
	replacesGateID := ""
	for i := len(existing) - 1; i >= 0; i-- {
		gate := existing[i]
		if gate.Kind == contracts.GateKindReview && gate.State != contracts.GateStateOpen {
			replacesGateID = gate.GateID
			break
		}
	}
	relatedRuns := []string{}
	if runID != "" {
		relatedRuns = []string{runID}
	}
	gate := contracts.GateSnapshot{
		GateID:          "gate_" + NewOpaqueID(),
		TicketID:        ticket.ID,
		RunID:           runID,
		Kind:            contracts.GateKindReview,
		State:           contracts.GateStateOpen,
		RequiredRole:    contracts.AgentRoleReviewer,
		RequiredAgentID: strings.TrimSpace(string(ticket.Reviewer)),
		CreatedBy:       actor,
		RelatedRunIDs:   relatedRuns,
		ReplacesGateID:  replacesGateID,
		CreatedAt:       s.now(),
		SchemaVersion:   contracts.CurrentSchemaVersion,
	}
	return gate, true, true, gate.Validate()
}

func (s *ActionService) ApproveTicket(ctx context.Context, ticketID string, actor contracts.Actor, reason string) (contracts.TicketSnapshot, error) {
	return withWriteLock(ctx, s.LockManager, "approve ticket", func(ctx context.Context) (contracts.TicketSnapshot, error) {
		if !actor.IsValid() {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid actor: %s", actor))
		}
		ticket, err := s.Tickets.GetTicket(ctx, ticketID)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if ticket.Status != contracts.StatusInReview {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("ticket %s is not in review", ticket.ID))
		}
		policy, err := resolveEffectivePolicy(ctx, s.Root, s.Projects, s.Tickets, ticket)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if err := s.requireNoUnresolvedDependencies(ctx, ticket); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		reviewer, allowed := approvalReviewerForActor(ticket, policy, actor, s.now())
		if actor != contracts.Actor("human:owner") && !allowed {
			if effectiveReviewer(ticket, policy) != "" {
				return contracts.TicketSnapshot{}, apperr.New(apperr.CodePermissionDenied, "only the assigned reviewer or human:owner can approve")
			}
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodePermissionDenied, "only the assignee, active worker, or human:owner can approve when no reviewer is configured")
		}
		actorAgent, _ := actorAgentProfile(ctx, s.Agents, actor)
		changedFiles, known := permissionChangedFilesForTicket(ctx, s.Runs, s.Changes, s.Root, ticket)
		permissionInput := permissionEvalInput{
			Action: contracts.PermissionActionGateApprove, Actor: actor, Ticket: ticket,
			ActorAgent: actorAgent, Runbook: permissionRunbook(ticket, nil),
			ChangedFiles: changedFiles, ChangedFilesKnown: known,
		}
		if _, err := s.requirePermission(ctx, permissionInput); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if policy.CompletionMode == contracts.CompletionModeReviewGate {
			permissionInput.Action = contracts.PermissionActionTicketComplete
			if _, err := s.requirePermission(ctx, permissionInput); err != nil {
				return contracts.TicketSnapshot{}, err
			}
		}
		governanceInput := GovernanceEvaluationInput{
			Action:   contracts.ProtectedActionTicketApprove,
			Target:   "ticket:" + ticket.ID,
			Actor:    actor,
			Reason:   reason,
			TicketID: ticket.ID,
		}
		governanceExplanation, err := s.requireGovernance(ctx, governanceInput)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		now := s.now()
		ticket.ReviewState = contracts.ReviewStateApproved
		if ticket.Reviewer == "" && reviewer != "" {
			ticket.Reviewer = reviewer
		}
		ticket.UpdatedAt = now
		gate, hasGate, err := s.decideOpenTicketReviewGateLocked(ctx, &ticket, actor, reason, contracts.GateStateApproved)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if ticket.Lease.Kind == contracts.LeaseKindReview {
			ticket.Lease = contracts.LeaseState{}
		}
		if policy.CompletionMode == contracts.CompletionModeReviewGate {
			if err := requireClosedGates(ticket); err != nil {
				return contracts.TicketSnapshot{}, err
			}
			ticket.Status = contracts.StatusDone
			ticket.Lease = contracts.LeaseState{}
		}
		payload := map[string]any{"ticket": ticket}
		if overridePayload, err := s.dependencyOverridePayload(ctx, ticket); err != nil {
			return contracts.TicketSnapshot{}, err
		} else if overridePayload != nil {
			payload["dependency_override"] = overridePayload
		}
		if hasGate {
			payload["gate"] = gate
		}
		event, err := s.newEvent(ctx, ticket.Project, now, actor, reason, contracts.EventTicketApproved, ticket.ID, payload)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if err := s.commitMutation(ctx, "approve ticket", "ticket_snapshot", event, func(ctx context.Context) error {
			if hasGate {
				if err := s.Gates.SaveGate(ctx, gate); err != nil {
					return err
				}
			}
			return s.UpdateTicket(ctx, ticket)
		}); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if err := s.recordGovernanceOverrideIfApplied(ctx, governanceInput, governanceExplanation); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		return ticket, nil
	})
}

func (s *ActionService) RejectTicket(ctx context.Context, ticketID string, actor contracts.Actor, reason string) (contracts.TicketSnapshot, error) {
	return withWriteLock(ctx, s.LockManager, "reject ticket", func(ctx context.Context) (contracts.TicketSnapshot, error) {
		if !actor.IsValid() {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid actor: %s", actor))
		}
		if strings.TrimSpace(reason) == "" {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodeInvalidInput, "reject requires a reason")
		}
		ticket, err := s.Tickets.GetTicket(ctx, ticketID)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if ticket.Status != contracts.StatusInReview {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("ticket %s is not in review", ticket.ID))
		}
		policy, err := resolveEffectivePolicy(ctx, s.Root, s.Projects, s.Tickets, ticket)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if actor != contracts.Actor("human:owner") && actor != effectiveReviewer(ticket, policy) {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodePermissionDenied, "only the assigned reviewer or human:owner can reject")
		}
		now := s.now()
		ticket.Status = contracts.StatusInProgress
		ticket.ReviewState = contracts.ReviewStateChangesRequested
		if ticket.Lease.Kind == contracts.LeaseKindReview {
			ticket.Lease = contracts.LeaseState{}
		}
		ticket.UpdatedAt = now
		gate, hasGate, err := s.decideOpenTicketReviewGateLocked(ctx, &ticket, actor, reason, contracts.GateStateRejected)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		payload := map[string]any{"ticket": ticket}
		if hasGate {
			payload["gate"] = gate
		}
		event, err := s.newEvent(ctx, ticket.Project, now, actor, reason, contracts.EventTicketRejected, ticket.ID, payload)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if err := s.commitMutation(ctx, "reject ticket", "ticket_snapshot", event, func(ctx context.Context) error {
			if hasGate {
				if err := s.Gates.SaveGate(ctx, gate); err != nil {
					return err
				}
			}
			return s.UpdateTicket(ctx, ticket)
		}); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		return ticket, nil
	})
}

func (s *ActionService) decideOpenTicketReviewGateLocked(ctx context.Context, ticket *contracts.TicketSnapshot, actor contracts.Actor, reason string, next contracts.GateState) (contracts.GateSnapshot, bool, error) {
	gates, err := s.Gates.ListGates(ctx, ticket.ID)
	if err != nil {
		return contracts.GateSnapshot{}, false, err
	}
	for _, gate := range gates {
		if gate.Kind != contracts.GateKindReview || gate.State != contracts.GateStateOpen {
			continue
		}
		gate.State = next
		gate.DecidedBy = actor
		gate.DecisionReason = strings.TrimSpace(reason)
		gate.DecidedAt = s.now()
		ticket.OpenGateIDs = removeString(ticket.OpenGateIDs, gate.GateID)
		return gate, true, gate.Validate()
	}
	return contracts.GateSnapshot{}, false, nil
}

func (s *ActionService) CompleteTicket(ctx context.Context, ticketID string, actor contracts.Actor, reason string) (contracts.TicketSnapshot, error) {
	return withWriteLock(ctx, s.LockManager, "complete ticket", func(ctx context.Context) (contracts.TicketSnapshot, error) {
		if !actor.IsValid() {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid actor: %s", actor))
		}
		ticket, err := s.Tickets.GetTicket(ctx, ticketID)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if err := s.requireNoUnresolvedDependencies(ctx, ticket); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		policy, err := resolveEffectivePolicy(ctx, s.Root, s.Projects, s.Tickets, ticket)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		openSoloClose := policy.CompletionMode == contracts.CompletionModeOpen && ticket.Status == contracts.StatusInProgress
		if !openSoloClose {
			if ticket.Status != contracts.StatusInReview {
				return contracts.TicketSnapshot{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("ticket %s must be in_review to complete", ticket.ID))
			}
			if ticket.ReviewState != contracts.ReviewStateApproved {
				return contracts.TicketSnapshot{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("ticket %s must be approved before completion", ticket.ID))
			}
		}
		if err := requireClosedGates(ticket); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		actorAgent, _ := actorAgentProfile(ctx, s.Agents, actor)
		changedFiles, known := permissionChangedFilesForTicket(ctx, s.Runs, s.Changes, s.Root, ticket)
		if _, err := s.requirePermission(ctx, permissionEvalInput{
			Action:            contracts.PermissionActionTicketComplete,
			Actor:             actor,
			Ticket:            ticket,
			ActorAgent:        actorAgent,
			Runbook:           permissionRunbook(ticket, nil),
			ChangedFiles:      changedFiles,
			ChangedFilesKnown: known,
		}); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if err := domain.CheckCompletionPermission(policy.CompletionMode, actor, effectiveReviewer(ticket, policy)); err != nil {
			return contracts.TicketSnapshot{}, &apperr.Error{Code: apperr.CodePermissionDenied, Message: err.Error(), Cause: err}
		}
		governanceInput := GovernanceEvaluationInput{
			Action:   contracts.ProtectedActionTicketComplete,
			Target:   "ticket:" + ticket.ID,
			Actor:    actor,
			Reason:   reason,
			TicketID: ticket.ID,
		}
		governanceExplanation, err := s.requireGovernance(ctx, governanceInput)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		now := s.now()
		from := ticket.Status
		ticket.Status = contracts.StatusDone
		if openSoloClose && ticket.ReviewState != contracts.ReviewStateApproved {
			ticket.ReviewState = contracts.ReviewStateApproved
		}
		ticket.Lease = contracts.LeaseState{}
		ticket.UpdatedAt = now
		payload := map[string]any{"from": from, "to": contracts.StatusDone, "ticket": ticket}
		if overridePayload, err := s.dependencyOverridePayload(ctx, ticket); err != nil {
			return contracts.TicketSnapshot{}, err
		} else if overridePayload != nil {
			payload["dependency_override"] = overridePayload
		}
		if err := s.commitTicketSnapshotEvent(ctx, "complete ticket", ticket, actor, reason, contracts.EventTicketMoved, payload); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		if err := s.recordGovernanceOverrideIfApplied(ctx, governanceInput, governanceExplanation); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		return ticket, nil
	})
}

func (s *ActionService) GetTicketPolicy(ctx context.Context, ticketID string) (contracts.TicketPolicy, EffectivePolicyView, error) {
	ticket, err := s.Tickets.GetTicket(ctx, ticketID)
	if err != nil {
		return contracts.TicketPolicy{}, EffectivePolicyView{}, err
	}
	effective, err := resolveEffectivePolicy(ctx, s.Root, s.Projects, s.Tickets, ticket)
	if err != nil {
		return contracts.TicketPolicy{}, EffectivePolicyView{}, err
	}
	return ticket.Policy, effective, nil
}

func (s *ActionService) SetTicketPolicy(ctx context.Context, ticketID string, policy contracts.TicketPolicy, actor contracts.Actor, reason string) (contracts.TicketSnapshot, error) {
	return withWriteLock(ctx, s.LockManager, "set ticket policy", func(ctx context.Context) (contracts.TicketSnapshot, error) {
		if !actor.IsValid() {
			return contracts.TicketSnapshot{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid actor: %s", actor))
		}
		if err := policy.Validate(); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		ticket, err := s.Tickets.GetTicket(ctx, ticketID)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
		ticket.Policy = policy
		ticket.UpdatedAt = s.now()
		if err := s.commitTicketSnapshotEvent(ctx, "set ticket policy", ticket, actor, reason, contracts.EventTicketPolicyUpdated, ticket); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		return ticket, nil
	})
}

func (s *ActionService) GetProjectPolicy(ctx context.Context, key string) (contracts.ProjectDefaults, error) {
	project, err := s.Projects.GetProject(ctx, key)
	if err != nil {
		return contracts.ProjectDefaults{}, err
	}
	return project.Defaults, nil
}

func (s *ActionService) SetProjectPolicy(ctx context.Context, key string, defaults contracts.ProjectDefaults, actor contracts.Actor, reason string) (contracts.Project, error) {
	return withWriteLock(ctx, s.LockManager, "set project policy", func(ctx context.Context) (contracts.Project, error) {
		if !actor.IsValid() {
			return contracts.Project{}, apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid actor: %s", actor))
		}
		if err := defaults.Validate(); err != nil {
			return contracts.Project{}, err
		}
		project, err := s.Projects.GetProject(ctx, key)
		if err != nil {
			return contracts.Project{}, err
		}
		project.Defaults = defaults
		event, err := s.newEvent(ctx, key, s.now(), actor, reason, contracts.EventProjectPolicyUpdated, "", project)
		if err != nil {
			return contracts.Project{}, err
		}
		if err := s.commitMutation(ctx, "set project policy", "project_snapshot", event, func(ctx context.Context) error {
			return s.UpdateProject(ctx, project)
		}); err != nil {
			return contracts.Project{}, err
		}
		return project, nil
	})
}

func (s *ActionService) expireLease(ctx context.Context, ticket *contracts.TicketSnapshot, reason string) (contracts.TicketSnapshot, error) {
	now := s.now()
	expiredActor := ticket.Lease.Actor
	ticket.Lease = contracts.LeaseState{}
	ticket.UpdatedAt = now
	eventID, err := s.NextEventID(ctx, ticket.Project)
	if err != nil {
		return contracts.TicketSnapshot{}, err
	}
	why := strings.TrimSpace(reason)
	if why == "" {
		why = "lease expired"
	}
	event := contracts.Event{
		EventID:       eventID,
		Timestamp:     now,
		Actor:         expiredActor,
		Reason:        why,
		Type:          contracts.EventTicketLeaseExpired,
		Project:       ticket.Project,
		TicketID:      ticket.ID,
		Payload:       *ticket,
		SchemaVersion: contracts.CurrentSchemaVersion,
	}
	if err := s.commitMutation(ctx, "expire lease", "ticket_snapshot", event, func(ctx context.Context) error {
		return s.UpdateTicket(ctx, *ticket)
	}); err != nil {
		return contracts.TicketSnapshot{}, err
	}
	return *ticket, nil
}

func (s *ActionService) loadTicketsMap(ctx context.Context) (map[string]contracts.TicketSnapshot, error) {
	tickets, err := s.Tickets.ListTickets(ctx, contracts.TicketListOptions{IncludeArchived: true})
	if err != nil {
		return nil, err
	}
	mapped := make(map[string]contracts.TicketSnapshot, len(tickets))
	for _, ticket := range tickets {
		mapped[ticket.ID] = ticket
	}
	return mapped, nil
}

type canonicalEventLogSwapKey struct{}

// withCanonicalEventLogSwap marks a mutation whose canonical write can replace
// the event log itself (backup restore). Its event id and logical clock were
// allocated against the old log, so they are reassigned after the write.
func withCanonicalEventLogSwap(ctx context.Context) context.Context {
	return context.WithValue(ctx, canonicalEventLogSwapKey{}, true)
}

func canonicalEventLogSwap(ctx context.Context) bool {
	swapped, _ := ctx.Value(canonicalEventLogSwapKey{}).(bool)
	return swapped
}

// reallocateAfterLogSwap gives event the next id and logical clock of the log
// as it is now on disk, recomputing its uid. changed is false when the
// original allocation is still valid.
func (s *ActionService) reallocateAfterLogSwap(ctx context.Context, event contracts.Event) (contracts.Event, bool, error) {
	nextID, err := s.NextEventID(ctx, event.Project)
	if err != nil {
		return event, false, err
	}
	nextClock, err := s.NextLogicalClock(ctx)
	if err != nil {
		return event, false, err
	}
	if nextID == event.EventID && nextClock <= event.LogicalClock {
		return event, false, nil
	}
	return renumberEvent(event, nextID, max(nextClock, event.LogicalClock)), true, nil
}

// renumberEvent moves an event that never landed to a new id and clock.
func renumberEvent(event contracts.Event, id int64, clock int64) contracts.Event {
	event.EventID = id
	event.LogicalClock = clock
	event.EventUID = contracts.CanonicalEventUID(contracts.Event{EventID: id, Timestamp: event.Timestamp.UTC(), OriginWorkspaceID: event.OriginWorkspaceID, LogicalClock: clock, Type: event.Type, Project: event.Project, TicketID: event.TicketID, SchemaVersion: event.SchemaVersion})
	return contracts.NormalizeEvent(event)
}
