package app

import (
	"context"
	"strings"

	"github.com/myrrazor/atlas-tasker/internal/contracts"
	"github.com/myrrazor/atlas-tasker/internal/service"
)

func (a *App) Attention(ctx context.Context, opts AttentionOptions) (AttentionReport, error) {
	limit := opts.Limit
	if limit <= 0 {
		limit = 50
	}
	report := AttentionReport{Kind: "attention", Counts: make(map[string]int)}
	// The sidebar needs counts for every workspace, even when the feed is full.
	add := func(item AttentionItem) {
		report.Counts[item.WorkspaceID]++
		if len(report.Items) < limit {
			report.Items = append(report.Items, item)
		} else {
			report.HasMore = true
		}
	}
	workspaces, err := a.ListWorkspaces(ctx, ListOptions{IncludeHidden: opts.IncludeHidden || a.snapshotSettings().Home.ShowHidden})
	if err != nil {
		return AttentionReport{}, err
	}
	for _, rec := range workspaces {
		if opts.WorkspaceID != "" && rec.WorkspaceID != opts.WorkspaceID {
			continue
		}
		if rec.Health != HealthAvailable {
			report.Missing = append(report.Missing, rec)
			add(AttentionItem{
				WorkspaceID: rec.WorkspaceID,
				Path:        rec.Path,
				DisplayName: rec.DisplayName,
				Category:    "workspace",
				Reason:      rec.HealthDetail,
				Health:      rec.Health,
			})
			continue
		}
		ws, err := a.hub.Bind(ctx, rec.WorkspaceID)
		if err != nil {
			report.Missing = append(report.Missing, rec)
			continue
		}
		actor := opts.Actor
		if actor == "" {
			actor, _ = ws.Queries.ResolveActor(ctx, "")
		}
		queue, err := ws.Queries.Queue(ctx, actor)
		if err != nil {
			report.Failed++
			continue
		}
		report.Counts[rec.WorkspaceID] = 0
		order := []service.QueueCategory{
			service.QueueBlockedForMe,
			service.QueueStaleClaims,
			service.QueueNeedsReview,
			service.QueueAwaitingOwner,
			service.QueueReadyForMe,
			service.QueueUnblockedForMe,
			service.QueueAssignedBacklog,
		}
		for _, cat := range order {
			for _, entry := range queue.Categories[cat] {
				add(AttentionItem{
					WorkspaceID: rec.WorkspaceID,
					Path:        rec.Path,
					DisplayName: rec.DisplayName,
					TicketID:    entry.Ticket.ID,
					Project:     entry.Ticket.Project,
					Title:       entry.Ticket.Title,
					Category:    string(cat),
					Reason:      firstNonEmpty(entry.Reason, string(cat)),
					Health:      rec.Health,
				})
			}
		}
	}
	return report, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func (a *App) Search(ctx context.Context, opts SearchOptions) (SearchReport, error) {
	limit := opts.Limit
	if limit <= 0 {
		limit = 40
	}
	report := SearchReport{Kind: "search", Query: opts.Query}
	if strings.TrimSpace(opts.Query) == "" {
		return report, nil
	}
	query, err := contracts.ParseSearchQueryFlexible(opts.Query)
	if err != nil {
		return SearchReport{}, err
	}
	workspaces, err := a.ListWorkspaces(ctx, ListOptions{})
	if err != nil {
		return SearchReport{}, err
	}
	for _, rec := range workspaces {
		if rec.Health != HealthAvailable {
			report.Unavailable++
			continue
		}
		ws, err := a.hub.Bind(ctx, rec.WorkspaceID)
		if err != nil {
			report.Unavailable++
			continue
		}
		tickets, err := ws.Queries.Search(ctx, query)
		if err != nil {
			report.Failed++
			continue
		}
		for _, ticket := range tickets {
			if len(report.Hits) >= limit {
				report.HasMore = true
				break
			}
			report.Hits = append(report.Hits, SearchHit{
				WorkspaceID: rec.WorkspaceID,
				TicketID:    ticket.ID,
				Project:     ticket.Project,
				Title:       ticket.Title,
				Status:      string(ticket.Status),
			})
		}
	}
	return report, nil
}
