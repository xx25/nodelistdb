package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/nodelistdb/internal/database"
)

// GetNodeChanges analyzes the history of a node and returns detected changes.
// An empty domain matches all networks; gap detection then uses the union of
// all networks' dates, so pass a concrete domain whenever it is known.
func (so *SearchOperations) GetNodeChanges(ctx context.Context, zone, net, node int, domain string) ([]database.NodeChange, error) {
	timeline, err := so.GetNodeTimeline(ctx, zone, net, node, domain)
	if err != nil {
		return nil, err
	}
	return timeline.Changes, nil
}

// NodeTimeline is a node's history and the changes derived from it, read once
// and cached as one value.
//
// One value rather than two caches, because the two must agree. A node page
// needs both, and computing changes from a separately cached history would pair
// a history from before an import with an "is it still listed" check from after
// it, reporting a node that is still there as removed. An import landing between
// this read's own two queries can still do that; the window is the query's
// length, once a day, and the entry expires with the node TTL.
type NodeTimeline struct {
	History []database.Node       `json:"history"`
	Changes []database.NodeChange `json:"changes"`
}

// GetNodeTimeline reads a node's history once and derives its changes from that
// same read. Asking for the two separately ran the history query twice per page.
func (so *SearchOperations) GetNodeTimeline(ctx context.Context, zone, net, node int, domain string) (NodeTimeline, error) {
	// Get all historical entries using node operations
	history, err := so.nodeOps.GetNodeHistory(ctx, zone, net, node, domain)
	if err != nil {
		return NodeTimeline{}, fmt.Errorf("failed to get node history: %w", err)
	}

	if len(history) == 0 {
		return NodeTimeline{}, nil
	}

	changes, err := so.computeNodeChanges(ctx, history, domain)
	if err != nil {
		return NodeTimeline{}, err
	}
	return NodeTimeline{History: history, Changes: changes}, nil
}

// computeNodeChanges derives the change list from a non-empty history.
func (so *SearchOperations) computeNodeChanges(ctx context.Context, history []database.Node, domain string) ([]database.NodeChange, error) {
	// Pre-load this network's nodelist dates for efficient gap checking
	allDates, err := so.getAllNodelistDates(ctx, domain)
	if err != nil {
		return nil, fmt.Errorf("failed to load nodelist dates: %w", err)
	}

	var changes []database.NodeChange

	// Add the first appearance
	changes = append(changes, database.NodeChange{
		Date:       history[0].NodelistDate,
		DayNumber:  history[0].DayNumber,
		ChangeType: "added",
		Changes:    make(map[string]string),
		NewNode:    &history[0],
	})

	// Track changes between consecutive entries
	since := 0 // where the node was last added
	for i := 1; i < len(history); i++ {
		prev := &history[i-1]
		curr := &history[i]

		// Skip if same date but different conflict sequence
		if prev.NodelistDate.Equal(curr.NodelistDate) {
			continue
		}

		// Check if node was removed (gap in dates)
		if !so.isConsecutiveNodelist(prev.NodelistDate, curr.NodelistDate, allDates) {
			// Node was removed and then re-added
			changes = append(changes, database.NodeChange{
				Date:       so.getNextNodelistDate(ctx, prev.NodelistDate, domain),
				DayNumber:  so.getNextDayNumber(prev.DayNumber),
				ChangeType: "removed",
				Changes:    make(map[string]string),
				OldNode:    prev,
			})

			changes = append(changes, database.NodeChange{
				Date:       curr.NodelistDate,
				DayNumber:  curr.DayNumber,
				ChangeType: "added",
				Changes:    make(map[string]string),
				NewNode:    curr,
			})
			since = i
			continue
		}

		// Detect field changes
		before := *prev
		before.SysopName = lastSysopNamed(history[since:i])
		fieldChanges := so.detectFieldChanges(&before, curr)

		if len(fieldChanges) > 0 {
			changes = append(changes, database.NodeChange{
				Date:       curr.NodelistDate,
				DayNumber:  curr.DayNumber,
				ChangeType: "modified",
				Changes:    fieldChanges,
				OldNode:    prev,
				NewNode:    curr,
			})
		}
	}

	// Check if node is currently removed. isCurrentlyActive reads false on any
	// error, which for a cancelled request would invent a "removed" event and
	// cache it - so ask the context first.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	lastNode := &history[len(history)-1]
	if !so.isCurrentlyActive(ctx, lastNode, domain) {
		changes = append(changes, database.NodeChange{
			Date:       so.getNextNodelistDate(ctx, lastNode.NodelistDate, domain),
			DayNumber:  so.getNextDayNumber(lastNode.DayNumber),
			ChangeType: "removed",
			Changes:    make(map[string]string),
			OldNode:    lastNode,
		})
	}

	return changes, nil
}

// lastSysopNamed returns the sysop in the last entry that has one. The lists of
// 1985 name no sysops, and one who took over meanwhile is a change from the
// sysop before them.
func lastSysopNamed(history []database.Node) string {
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].SysopName != "" {
			return history[i].SysopName
		}
	}
	return ""
}

// detectFieldChanges analyzes two consecutive node entries for changes
func (so *SearchOperations) detectFieldChanges(prev, curr *database.Node) map[string]string {
	fieldChanges := make(map[string]string)

	if prev.NodeType != curr.NodeType {
		fieldChanges["status"] = fmt.Sprintf("%s → %s", prev.NodeType, curr.NodeType)
	}
	if prev.SystemName != curr.SystemName {
		fieldChanges["name"] = fmt.Sprintf("%s → %s", prev.SystemName, curr.SystemName)
	}
	if prev.Location != curr.Location {
		fieldChanges["location"] = fmt.Sprintf("%s → %s", prev.Location, curr.Location)
	}
	// The lists of 1985 name no sysops, which does not mean the node had none.
	if prev.SysopName != curr.SysopName && prev.SysopName != "" && curr.SysopName != "" {
		fieldChanges["sysop"] = fmt.Sprintf("%s → %s", prev.SysopName, curr.SysopName)
	}
	if prev.Phone != curr.Phone {
		fieldChanges["phone"] = fmt.Sprintf("%s → %s", prev.Phone, curr.Phone)
	}
	if prev.MaxSpeed != curr.MaxSpeed {
		fieldChanges["speed"] = fmt.Sprintf("%d → %d", prev.MaxSpeed, curr.MaxSpeed)
	}
	if !so.equalStringSlices(prev.Flags, curr.Flags) {
		fieldChanges["flags"] = fmt.Sprintf("%v → %v", prev.Flags, curr.Flags)
	}

	// Internet connectivity changes
	prevBinkp := so.hasBinkpFromJSON(prev.InternetConfig)
	currBinkp := so.hasBinkpFromJSON(curr.InternetConfig)
	if prevBinkp != currBinkp {
		fieldChanges["binkp"] = fmt.Sprintf("%t → %t", prevBinkp, currBinkp)
	}

	if !so.equalStringSlices(prev.ModemFlags, curr.ModemFlags) {
		fieldChanges["modem_flags"] = fmt.Sprintf("%v → %v", prev.ModemFlags, curr.ModemFlags)
	}

	// Detect internet configuration changes from JSON
	internetChanges := so.detectInternetConfigChanges(prev.InternetConfig, curr.InternetConfig)
	for key, change := range internetChanges {
		fieldChanges[key] = change
	}

	// Check has_inet changes
	if prev.HasInet != curr.HasInet {
		fieldChanges["has_inet"] = fmt.Sprintf("%t → %t", prev.HasInet, curr.HasInet)
	}

	return fieldChanges
}

// Helper functions for change detection

// equalStringSlices compares two string slices for equality
func (so *SearchOperations) equalStringSlices(a, b []string) bool {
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

// getAllNodelistDates loads all unique nodelist dates from the database.
// An empty domain returns dates across all networks.
func (so *SearchOperations) getAllNodelistDates(ctx context.Context, domain string) ([]time.Time, error) {
	conn := so.db.Conn()
	query := "SELECT DISTINCT nodelist_date FROM nodes WHERE " + optionalDomainSQL + " ORDER BY nodelist_date"

	rows, err := conn.QueryContext(ctx, query, domain, domain)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var dates []time.Time
	for rows.Next() {
		var date time.Time
		if err := rows.Scan(&date); err != nil {
			return nil, err
		}
		dates = append(dates, date)
	}

	return dates, rows.Err()
}

// isConsecutiveNodelist checks if two dates are consecutive in the nodelist
func (so *SearchOperations) isConsecutiveNodelist(date1, date2 time.Time, allDates []time.Time) bool {
	// Use the pre-loaded dates list instead of expensive database query
	// Check if there's any date between date1 and date2
	for _, date := range allDates {
		if date.After(date1) && date.Before(date2) {
			return false
		}
	}
	return true
}

// getNextNodelistDate gets the next nodelist date after the given date
func (so *SearchOperations) getNextNodelistDate(ctx context.Context, afterDate time.Time, domain string) time.Time {
	conn := so.db.Conn()
	var nextDate time.Time
	query := so.queryBuilder.NextNodelistDateSQL()
	err := conn.QueryRowContext(ctx, query, afterDate, domain, domain).Scan(&nextDate)

	if err != nil {
		return afterDate.AddDate(0, 0, 7) // Assume weekly
	}
	return nextDate
}

// getNextDayNumber calculates the next day number
func (so *SearchOperations) getNextDayNumber(afterDay int) int {
	// Simple increment, could be improved with actual lookup
	return afterDay + 7
}

// isCurrentlyActive checks if a node is currently active in the latest nodelist
// of its network
func (so *SearchOperations) isCurrentlyActive(ctx context.Context, node *database.Node, domain string) bool {
	if domain == "" && node.Domain != "" {
		domain = node.Domain
	}
	conn := so.db.Conn()
	var maxDate time.Time
	query := so.queryBuilder.LatestDateSQL()
	err := conn.QueryRowContext(ctx, query, domain, domain).Scan(&maxDate)

	if err != nil {
		// "Not in the latest nodelist" is the safe reading of a failed lookup
		// here, but say so rather than letting a real outage look like a node
		// removal. GetNodeChanges checks ctx.Err() before calling, so a
		// cancelled request never reaches this.
		logQueryFailure("isCurrentlyActive: latest nodelist date lookup failed", err)
		return false
	}

	return node.NodelistDate.Equal(maxDate)
}

// hasBinkpFromJSON checks if IBN or BND protocols exist in the JSON config
func (so *SearchOperations) hasBinkpFromJSON(config json.RawMessage) bool {
	if len(config) == 0 {
		return false
	}

	var internetConfig database.InternetConfiguration
	if err := json.Unmarshal(config, &internetConfig); err != nil {
		return false
	}

	_, hasIBN := internetConfig.Protocols["IBN"]
	_, hasBND := internetConfig.Protocols["BND"]
	return hasIBN || hasBND
}
