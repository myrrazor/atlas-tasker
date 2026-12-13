package markdown

import (
	"fmt"
	"strings"
	"time"

	"github.com/myrrazor/atlas-tasker/internal/contracts"
	"gopkg.in/yaml.v3"
)

type ticketFrontmatter struct {
	EscapedBody          bool                       `yaml:"escaped_body,omitempty"`
	ID                   string                     `yaml:"id"`
	TicketUID            string                     `yaml:"ticket_uid,omitempty"`
	Project              string                     `yaml:"project"`
	Title                string                     `yaml:"title"`
	Type                 contracts.TicketType       `yaml:"type"`
	Status               contracts.Status           `yaml:"status"`
	Priority             contracts.Priority         `yaml:"priority"`
	Parent               string                     `yaml:"parent,omitempty"`
	Labels               []string                   `yaml:"labels"`
	Assignee             contracts.Actor            `yaml:"assignee,omitempty"`
	Reviewer             contracts.Actor            `yaml:"reviewer,omitempty"`
	BlockedBy            []string                   `yaml:"blocked_by"`
	Blocks               []string                   `yaml:"blocks"`
	CreatedAt            time.Time                  `yaml:"created_at"`
	UpdatedAt            time.Time                  `yaml:"updated_at"`
	SchemaVersion        int                        `yaml:"schema_version"`
	Archived             bool                       `yaml:"archived,omitempty"`
	Policy               contracts.TicketPolicy     `yaml:"policy,omitempty"`
	ReviewState          contracts.ReviewState      `yaml:"review_state,omitempty"`
	Lease                contracts.LeaseState       `yaml:"lease,omitempty"`
	Template             string                     `yaml:"template,omitempty"`
	SkillHint            string                     `yaml:"skill_hint,omitempty"`
	Blueprint            string                     `yaml:"blueprint,omitempty"`
	Progress             contracts.ProgressSummary  `yaml:"progress,omitempty"`
	RequiredCapabilities []string                   `yaml:"required_capabilities,omitempty"`
	DispatchMode         contracts.DispatchMode     `yaml:"dispatch_mode,omitempty"`
	AllowParallelRuns    bool                       `yaml:"allow_parallel_runs,omitempty"`
	Runbook              string                     `yaml:"runbook,omitempty"`
	LatestRunID          string                     `yaml:"latest_run_id,omitempty"`
	LatestHandoffID      string                     `yaml:"latest_handoff_id,omitempty"`
	OpenGateIDs          []string                   `yaml:"open_gate_ids,omitempty"`
	LastDispatchAt       time.Time                  `yaml:"last_dispatch_at,omitempty"`
	ChangeIDs            []string                   `yaml:"change_ids,omitempty"`
	ChangeReadyState     contracts.ChangeReadyState `yaml:"change_ready_state,omitempty"`
	ChangeReadyReasons   []string                   `yaml:"change_ready_reasons,omitempty"`
	PermissionProfiles   []string                   `yaml:"permission_profiles,omitempty"`
	Protected            bool                       `yaml:"protected,omitempty"`
	Sensitive            bool                       `yaml:"sensitive,omitempty"`
	Schedule             *contracts.TicketSchedule  `yaml:"schedule,omitempty"`
}

func EncodeTicketMarkdown(ticket contracts.TicketSnapshot) (string, error) {
	ticket = contracts.NormalizeTicketSnapshot(ticket)
	fm := ticketFrontmatter{
		ID:                   ticket.ID,
		TicketUID:            ticket.TicketUID,
		Project:              ticket.Project,
		Title:                ticket.Title,
		Type:                 ticket.Type,
		Status:               ticket.Status,
		Priority:             ticket.Priority,
		Parent:               ticket.Parent,
		Labels:               ticket.Labels,
		Assignee:             ticket.Assignee,
		Reviewer:             ticket.Reviewer,
		BlockedBy:            ticket.BlockedBy,
		Blocks:               ticket.Blocks,
		CreatedAt:            ticket.CreatedAt,
		UpdatedAt:            ticket.UpdatedAt,
		SchemaVersion:        ticket.SchemaVersion,
		Archived:             ticket.Archived,
		Policy:               ticket.Policy,
		ReviewState:          ticket.ReviewState,
		Lease:                ticket.Lease,
		Template:             ticket.Template,
		SkillHint:            ticket.SkillHint,
		Blueprint:            ticket.Blueprint,
		Progress:             ticket.Progress,
		RequiredCapabilities: ticket.RequiredCapabilities,
		DispatchMode:         ticket.DispatchMode,
		AllowParallelRuns:    ticket.AllowParallelRuns,
		Runbook:              ticket.Runbook,
		LatestRunID:          ticket.LatestRunID,
		LatestHandoffID:      ticket.LatestHandoffID,
		OpenGateIDs:          ticket.OpenGateIDs,
		LastDispatchAt:       ticket.LastDispatchAt,
		ChangeIDs:            ticket.ChangeIDs,
		ChangeReadyState:     ticket.ChangeReadyState,
		ChangeReadyReasons:   ticket.ChangeReadyReasons,
		PermissionProfiles:   ticket.PermissionProfiles,
		Protected:            ticket.Protected,
		Sensitive:            ticket.Sensitive,
		Schedule:             ticket.Schedule,
	}
	// Escape only structural lines. Mark escaped documents so old literal
	// backslashes keep their original meaning. Continuations of a multiline
	// criterion are indented to keep them in the same list item.
	escape := func(text string) string {
		lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n")), "\n")
		for i, line := range lines {
			if ticketHeading(line) || strings.HasPrefix(line, "\\") {
				lines[i] = "\\" + line
				fm.EscapedBody = true
			}
		}
		return strings.Join(lines, "\n")
	}
	var criteria []string
	for _, criterion := range ticket.AcceptanceCriteria {
		if item := escape(criterion); item != "" {
			if strings.Contains(item, "\n") {
				fm.EscapedBody = true
			}
			criteria = append(criteria, "- "+strings.ReplaceAll(item, "\n", "\n  "))
		}
	}

	body := strings.TrimSpace(fmt.Sprintf(`# Summary

%s

## Description

%s

## Acceptance Criteria

%s

## Notes

%s
`,
		escape(ticket.Summary),
		escape(ticket.Description),
		strings.Join(criteria, "\n"),
		escape(ticket.Notes),
	))
	rawFM, err := yaml.Marshal(fm)
	if err != nil {
		return "", fmt.Errorf("marshal ticket frontmatter: %w", err)
	}

	doc := fmt.Sprintf("---\n%s---\n\n%s\n", string(rawFM), body)
	return doc, nil
}

func DecodeTicketMarkdown(doc string) (contracts.TicketSnapshot, error) {
	fmRaw, body, err := splitFrontmatter(doc)
	if err != nil {
		return contracts.TicketSnapshot{}, err
	}

	var fm ticketFrontmatter
	if err := yaml.Unmarshal([]byte(fmRaw), &fm); err != nil {
		return contracts.TicketSnapshot{}, fmt.Errorf("unmarshal ticket frontmatter: %w", err)
	}

	summary, description, acceptance, notes := parseTicketBody(body, fm.EscapedBody)

	ticket := contracts.TicketSnapshot{
		ID:                   fm.ID,
		TicketUID:            strings.TrimSpace(fm.TicketUID),
		Project:              fm.Project,
		Title:                fm.Title,
		Type:                 fm.Type,
		Status:               fm.Status,
		Priority:             fm.Priority,
		Parent:               fm.Parent,
		Labels:               fm.Labels,
		Assignee:             fm.Assignee,
		Reviewer:             fm.Reviewer,
		BlockedBy:            fm.BlockedBy,
		Blocks:               fm.Blocks,
		CreatedAt:            fm.CreatedAt,
		UpdatedAt:            fm.UpdatedAt,
		SchemaVersion:        fm.SchemaVersion,
		Archived:             fm.Archived,
		Policy:               fm.Policy,
		ReviewState:          fm.ReviewState,
		Lease:                fm.Lease,
		Template:             strings.TrimSpace(fm.Template),
		SkillHint:            strings.TrimSpace(fm.SkillHint),
		Blueprint:            strings.TrimSpace(fm.Blueprint),
		Progress:             fm.Progress,
		RequiredCapabilities: fm.RequiredCapabilities,
		DispatchMode:         fm.DispatchMode,
		AllowParallelRuns:    fm.AllowParallelRuns,
		Runbook:              strings.TrimSpace(fm.Runbook),
		LatestRunID:          strings.TrimSpace(fm.LatestRunID),
		LatestHandoffID:      strings.TrimSpace(fm.LatestHandoffID),
		OpenGateIDs:          fm.OpenGateIDs,
		LastDispatchAt:       fm.LastDispatchAt,
		ChangeIDs:            fm.ChangeIDs,
		ChangeReadyState:     fm.ChangeReadyState,
		ChangeReadyReasons:   fm.ChangeReadyReasons,
		PermissionProfiles:   fm.PermissionProfiles,
		Protected:            fm.Protected,
		Sensitive:            fm.Sensitive,
		Schedule:             fm.Schedule,
		Summary:              summary,
		Description:          description,
		AcceptanceCriteria:   acceptance,
		Notes:                notes,
	}

	return contracts.NormalizeTicketSnapshot(ticket), nil
}

func splitFrontmatter(doc string) (string, string, error) {
	normalized := strings.ReplaceAll(doc, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return "", "", fmt.Errorf("missing frontmatter start")
	}
	parts := strings.SplitN(strings.TrimPrefix(normalized, "---\n"), "\n---\n", 2)
	if len(parts) != 2 {
		return "", "", fmt.Errorf("missing frontmatter end")
	}
	return parts[0], parts[1], nil
}

func ticketHeading(line string) bool {
	switch strings.TrimSpace(line) {
	case "# Summary", "## Description", "## Acceptance Criteria", "## Notes":
		return true
	}
	return false
}

func parseTicketBody(body string, escaped bool) (summary string, description string, acceptance []string, notes string) {
	lines := strings.Split(strings.TrimSpace(body), "\n")
	// Existing files may contain unescaped headings in the description.
	// Match the first summary and description, then the last criteria and
	// notes boundaries, preserving interior lines verbatim.
	start, desc, criteria, end := -1, -1, -1, -1
	for i, line := range lines {
		switch strings.TrimSpace(line) {
		case "# Summary":
			if start < 0 {
				start = i
			}
		case "## Description":
			if desc < 0 {
				desc = i
			}
		case "## Acceptance Criteria":
			criteria = i
		case "## Notes":
			end = i
		}
	}
	unescape := func(line string) string {
		if escaped {
			return strings.TrimPrefix(line, "\\")
		}
		return line
	}
	sections := map[int][]string{}
	current := -1
	for i, line := range lines {
		switch i {
		case start, desc, criteria, end:
			current = i
		default:
			if current == criteria && criteria >= 0 {
				if escaped && strings.HasPrefix(line, "  ") && len(acceptance) > 0 {
					acceptance[len(acceptance)-1] += "\n" + unescape(line[2:])
					continue
				}
				item := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
				if item != "" {
					acceptance = append(acceptance, unescape(item))
				}
			} else if current >= 0 {
				sections[current] = append(sections[current], unescape(line))
			}
		}
	}
	section := func(i int) string { return strings.TrimSpace(strings.Join(sections[i], "\n")) }
	return section(start), section(desc), acceptance, section(end)
}
