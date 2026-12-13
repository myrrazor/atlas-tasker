package mcp

import (
	"encoding/json"
	"strconv"

	"github.com/myrrazor/atlas-tasker/internal/contracts"
	"github.com/myrrazor/atlas-tasker/internal/service"
)

// Only called on the already redacted result. A receipt must survive even
// when snapshots, comments or a long history would consume the whole budget.
func compactTicketResult(payload any, fits func(any) bool) any {
	var count int
	switch v := payload.(type) {
	case service.BulkOperationResult:
		receipt := bulkReceipt(v)
		if !fits(receipt) {
			for i := range v.Results {
				v.Results[i].Error = ""
			}
			receipt = bulkReceipt(v)
		}
		return receipt
	case service.TicketDetailView:
		count = len(v.History)
		v.History, v.Comments, v.CommentEntries = nil, nil, nil
		payload = v
	case service.InspectView:
		count = len(v.History)
		v.History = nil
		payload = v
	case pageResult:
		if events, ok := v.Items.([]contracts.Event); ok {
			return smallerEventPage(events, "", v.Total, v.NextCursor, fits)
		}
		return nil
	case map[string]any:
		if history, ok := v["history"].(service.HistoryView); ok {
			return smallerEventPage(history.Events, history.TicketID, v["total"].(int), v["next_cursor"].(string), fits)
		}
		return nil
	default:
		return nil
	}
	detail := asJSONValue(payload).(map[string]any)
	detail["truncated"] = true
	detail["history_total"] = count
	detail["hint"] = "Read events and comments with atlas.ticket.history using this ticket_id."
	return detail
}

// Keep every failed ID and its reason, so the caller can retry just those IDs.
func bulkReceipt(result service.BulkOperationResult) map[string]any {
	failures := make([]service.BulkTicketResult, 0, result.Summary.Failed)
	for _, row := range result.Results {
		if !row.OK {
			row.Ticket, row.Reason = nil, ""
			failures = append(failures, row)
		}
	}
	return map[string]any{
		"batch_id": result.BatchID, "dry_run": result.Preview.DryRun, "summary": result.Summary,
		"results": failures, "truncated": true, "hint": "Only failures are listed. Retry only failed ticket IDs.",
	}
}

// The normal page already exceeded the budget. Keep its starting position
// and advance the cursor only past events actually returned to the client.
func smallerEventPage(events []contracts.Event, ticketID string, total int, next string, fits func(any) bool) any {
	end := total
	if next != "" {
		end = parseCursor(next)
	}
	start := end - len(events)
	for len(events) > 0 {
		metadataOnly := len(events) == 1
		if metadataOnly {
			events[0].Payload = nil
		} else {
			events = events[:len(events)/2]
		}
		if start+len(events) < total {
			next = strconv.Itoa(start + len(events))
		}
		out := map[string]any{"total": total, "next_cursor": next, "truncated": true}
		if ticketID == "" {
			out["items"] = events
		} else {
			out["history"] = service.HistoryView{TicketID: ticketID, Events: events}
		}
		if metadataOnly {
			out["hint"] = "This event exceeds the result limit. Its payload was omitted."
		}
		if fits(out) {
			return out
		}
		if metadataOnly {
			break
		}
	}
	return nil
}

// Reserve space for a code per ID even if every row fails. Refuse a batch
// before writing if even a minimal receipt could not fit.
func bulkReceiptFits(ids []string, opts Options) bool {
	if opts.MaxResultBytes <= 0 {
		return true
	}
	encoded, _ := json.Marshal(ids)
	// Envelope, summary and batch ID, plus per-row JSON and longest error code.
	return len(encoded)+512+96*len(ids) <= opts.MaxResultBytes
}
