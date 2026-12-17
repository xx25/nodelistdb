// Package main provides API-driven PSTN node fetching and time-aware scheduling
// for the modem-test CLI tool.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	modemPkg "github.com/nodelistdb/internal/modem"
	"github.com/nodelistdb/internal/testing/timeavail"
)

// NodeTarget represents a PSTN node fetched from the NodelistDB API.
type NodeTarget struct {
	Phone      string   // Normalized phone number (for dialing)
	PhoneRaw   string   // Original format from nodelist
	Zone       int      // FidoNet zone
	Net        int      // FidoNet net
	Node       int      // FidoNet node
	SystemName string   // BBS name
	SysopName  string   // Sysop name
	Location   string   // Node location
	IsCM       bool     // Continuous Mail (24/7)
	Flags      []string // General flags (CM, XA, TAN, etc.)
	ModemFlags []string // Modem capability flags (V34, V32B, etc.)
	MaxSpeed   uint32   // Maximum baud rate

	// SharedWith are the other nodes listing this same number, such as a
	// net's /0 entry pointing at its host's line. The number is dialled once
	// and the result recorded for each of them too. Set by groupByPhone.
	SharedWith []NodeTarget
}

// Address returns the FidoNet address string.
func (n *NodeTarget) Address() string {
	return fmt.Sprintf("%d:%d/%d", n.Zone, n.Net, n.Node)
}

// apiResponse matches the JSON response from GET /api/nodes/pstn.
type apiResponse struct {
	Nodes []apiNode `json:"nodes"`
	Count int       `json:"count"`
}

type apiNode struct {
	Zone            int      `json:"zone"`
	Net             int      `json:"net"`
	Node            int      `json:"node"`
	SystemName      string   `json:"system_name"`
	SysopName       string   `json:"sysop_name"`
	Location        string   `json:"location"`
	Phone           string   `json:"phone"`
	PhoneNormalized string   `json:"phone_normalized"`
	IsCM            bool     `json:"is_cm"`
	Flags           []string `json:"flags"`
	ModemFlags      []string `json:"modem_flags"`
	MaxSpeed        uint32   `json:"max_speed"`
	IsPSTNDead      bool     `json:"is_pstn_dead"`
	PSTNDeadKind    string   `json:"pstn_dead_kind"` // "dead" or "voice"; empty from older servers
}

// apiNodePhone is the node's number in dialling form, "" when unparseable.
func apiNodePhone(n apiNode) string {
	if n.PhoneNormalized != "" {
		return n.PhoneNormalized
	}
	return modemPkg.NormalizePhone(n.Phone)
}

// FetchPSTNNodes fetches PSTN nodes from the NodelistDB API.
func FetchPSTNNodes(apiURL string, timeout time.Duration, log *TestLogger) ([]NodeTarget, error) {
	nodes, _, err := FetchPSTNNodesWithCount(apiURL, timeout, log)
	return nodes, err
}

// FetchPSTNNodesWithCount fetches PSTN nodes and returns total count for truncation detection.
func FetchPSTNNodesWithCount(apiURL string, timeout time.Duration, log *TestLogger) ([]NodeTarget, int, error) {
	url := strings.TrimRight(apiURL, "/") + "/api/nodes/pstn?limit=10000"

	client := &http.Client{Timeout: timeout}
	resp, err := client.Get(url)
	if err != nil {
		return nil, 0, fmt.Errorf("HTTP request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, 0, fmt.Errorf("API returned status %d: %s", resp.StatusCode, string(body))
	}

	var apiResp apiResponse
	if err := json.NewDecoder(resp.Body).Decode(&apiResp); err != nil {
		return nil, 0, fmt.Errorf("failed to parse API response: %w", err)
	}

	nodes := make([]NodeTarget, 0, len(apiResp.Nodes))
	// A mark on any node listing a number holds for the number: a voice line
	// marked under a host is the same telephone under its /0 entry.
	deadPhones := make(map[string]string)
	for _, n := range apiResp.Nodes {
		if n.IsPSTNDead {
			kind := n.PSTNDeadKind
			if kind == "" {
				kind = pstnMarkKindDead
			}
			if prev := deadPhones[apiNodePhone(n)]; prev != pstnMarkKindVoice {
				deadPhones[apiNodePhone(n)] = kind
			}
		}
	}
	deadSkipped, voiceSkipped := 0, 0
	for _, n := range apiResp.Nodes {
		phone := apiNodePhone(n)
		if kind, dead := deadPhones[phone]; dead && phone != "" {
			deadSkipped++
			if kind == pstnMarkKindVoice {
				voiceSkipped++
			}
			continue
		}
		if n.IsPSTNDead {
			deadSkipped++ // marked, but no usable number to extend the mark to
			if n.PSTNDeadKind == pstnMarkKindVoice {
				voiceSkipped++
			}
			continue
		}
		if phone == "" {
			continue // Skip nodes with unparseable phones
		}

		nodes = append(nodes, NodeTarget{
			Phone:      phone,
			PhoneRaw:   n.Phone,
			Zone:       n.Zone,
			Net:        n.Net,
			Node:       n.Node,
			SystemName: n.SystemName,
			SysopName:  n.SysopName,
			Location:   n.Location,
			IsCM:       n.IsCM,
			Flags:      n.Flags,
			ModemFlags: n.ModemFlags,
			MaxSpeed:   n.MaxSpeed,
		})
	}

	if deadSkipped > 0 {
		log.Info("Skipped %d PSTN-dead nodes (%d of them voice lines, do not call)", deadSkipped, voiceSkipped)
	}

	// Return len(apiResp.Nodes) as the "fetched from API" count so callers can
	// detect actual API-level truncation (limit hit). Using len(nodes) would
	// false-alarm because dead/unparseable nodes are filtered locally.
	return nodes, len(apiResp.Nodes), nil
}

// recentSuccessResponse matches the JSON response from GET /api/nodes/pstn/recent-success.
type recentSuccessResponse struct {
	Phones []string `json:"phones"`
	Count  int      `json:"count"`
}

// FetchRecentSuccessPhones fetches phone numbers that were successfully tested via modem
// within the specified number of days. Returns a set for O(1) lookup.
func FetchRecentSuccessPhones(apiURL string, days int, timeout time.Duration) (map[string]bool, error) {
	url := fmt.Sprintf("%s/api/nodes/pstn/recent-success?days=%d",
		strings.TrimRight(apiURL, "/"), days)

	client := &http.Client{Timeout: timeout}
	resp, err := client.Get(url)
	if err != nil {
		return nil, fmt.Errorf("HTTP request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("API returned status %d: %s", resp.StatusCode, string(body))
	}

	var apiResp recentSuccessResponse
	if err := json.NewDecoder(resp.Body).Decode(&apiResp); err != nil {
		return nil, fmt.Errorf("failed to parse API response: %w", err)
	}

	phoneSet := make(map[string]bool, len(apiResp.Phones))
	for _, p := range apiResp.Phones {
		// Normalize: strip leading + so lookups match CLI's stripped phones
		phoneSet[strings.TrimPrefix(p, "+")] = true
	}

	return phoneSet, nil
}

// ParseNodeAddress parses "zone:net/node" format, returns error for points.
func ParseNodeAddress(addr string) (zone, net, node int, err error) {
	// Check for point address (not supported)
	if strings.Contains(addr, ".") {
		return 0, 0, 0, fmt.Errorf("point addresses are not supported")
	}

	// Parse zone:net/node
	parts := strings.Split(addr, ":")
	if len(parts) != 2 {
		return 0, 0, 0, fmt.Errorf("invalid format: expected zone:net/node")
	}

	_, err = fmt.Sscanf(parts[0], "%d", &zone)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid zone: %w", err)
	}

	netNode := strings.Split(parts[1], "/")
	if len(netNode) != 2 {
		return 0, 0, 0, fmt.Errorf("invalid format: expected net/node after zone")
	}

	_, err = fmt.Sscanf(netNode[0], "%d", &net)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid net: %w", err)
	}

	_, err = fmt.Sscanf(netNode[1], "%d", &node)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid node: %w", err)
	}

	return zone, net, node, nil
}

// singleNodeResponse matches the JSON response from GET /api/nodes/{zone}/{net}/{node}.
type singleNodeResponse struct {
	Zone            int      `json:"zone"`
	Net             int      `json:"net"`
	Node            int      `json:"node"`
	SystemName      string   `json:"system_name"`
	SysopName       string   `json:"sysop_name"`
	Location        string   `json:"location"`
	Phone           string   `json:"phone"`
	PhoneNormalized string   `json:"phone_normalized"`
	IsCM            bool     `json:"is_cm"`
	Flags           []string `json:"flags"`
	ModemFlags      []string `json:"modem_flags"`
	MaxSpeed        uint32   `json:"max_speed"`
}

// FetchNodeByAddress fetches a single node from the API by address.
func FetchNodeByAddress(apiURL string, zone, net, node int, timeout time.Duration) (*NodeTarget, error) {
	url := fmt.Sprintf("%s/api/nodes/%d/%d/%d", strings.TrimRight(apiURL, "/"), zone, net, node)

	client := &http.Client{Timeout: timeout}
	resp, err := client.Get(url)
	if err != nil {
		return nil, fmt.Errorf("HTTP request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("node %d:%d/%d not found", zone, net, node)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("API returned status %d: %s", resp.StatusCode, string(body))
	}

	var n singleNodeResponse
	if err := json.NewDecoder(resp.Body).Decode(&n); err != nil {
		return nil, fmt.Errorf("failed to parse API response: %w", err)
	}

	phone := n.PhoneNormalized
	if phone == "" {
		phone = modemPkg.NormalizePhone(n.Phone)
	}

	return &NodeTarget{
		Phone:      phone,
		PhoneRaw:   n.Phone,
		Zone:       n.Zone,
		Net:        n.Net,
		Node:       n.Node,
		SystemName: n.SystemName,
		SysopName:  n.SysopName,
		Location:   n.Location,
		IsCM:       n.IsCM,
		Flags:      n.Flags,
		ModemFlags: n.ModemFlags,
		MaxSpeed:   n.MaxSpeed,
	}, nil
}

// FilterExceptPrefixes returns nodes NOT matching any exception prefix.
func FilterExceptPrefixes(nodes []NodeTarget, exceptPrefixes []string) []NodeTarget {
	if len(exceptPrefixes) == 0 {
		return nodes
	}

	// Normalize exception prefixes
	normalizedExcept := make([]string, 0, len(exceptPrefixes))
	for _, p := range exceptPrefixes {
		normalized := modemPkg.NormalizePrefix(strings.TrimSpace(p))
		if normalized != "" {
			normalizedExcept = append(normalizedExcept, normalized)
		}
	}
	if len(normalizedExcept) == 0 {
		return nodes
	}

	var filtered []NodeTarget
	for _, n := range nodes {
		excluded := false
		for _, prefix := range normalizedExcept {
			if modemPkg.HasPhonePrefix(n.Phone, prefix) {
				excluded = true
				break
			}
		}
		if !excluded {
			filtered = append(filtered, n)
		}
	}
	return filtered
}

// FilterByPrefix filters nodes whose normalized phone starts with the given prefix.
func FilterByPrefix(nodes []NodeTarget, prefix string) []NodeTarget {
	normalizedPrefix := modemPkg.NormalizePrefix(prefix)
	if normalizedPrefix == "" {
		return nodes // Empty prefix = no filtering
	}

	var filtered []NodeTarget
	for _, n := range nodes {
		if modemPkg.HasPhonePrefix(n.Phone, normalizedPrefix) {
			filtered = append(filtered, n)
		}
	}
	return filtered
}

// BuildNodeLookupByPhone creates a map from normalized phone to NodeTarget.
// If multiple nodes share a phone, the first one wins (they share the same line).
func BuildNodeLookupByPhone(nodes []NodeTarget) map[string]*NodeTarget {
	grouped := groupByPhone(nodes)
	lookup := make(map[string]*NodeTarget, len(grouped))
	for i := range grouped {
		lookup[grouped[i].Phone] = &grouped[i]
	}
	return lookup
}

// groupByPhone folds nodes listing the same number into one target, so the
// number is dialled once. The target is the first ordinary node of the group
// (a coordinator's /0 entry usually lists its own node's line, whose flags
// describe the line); the rest go into its SharedWith. Groups keep the order
// of their first member, and targets that were grouped before are regrouped
// without losing their members.
func groupByPhone(nodes []NodeTarget) []NodeTarget {
	index := make(map[string]int)
	var groups [][]NodeTarget
	for _, n := range nodes {
		members := append([]NodeTarget{n}, n.SharedWith...)
		for _, m := range members {
			m.SharedWith = nil
			i, ok := index[m.Phone]
			if !ok {
				i = len(groups)
				index[m.Phone] = i
				groups = append(groups, nil)
			}
			if !containsAddress(groups[i], m.Address()) {
				groups[i] = append(groups[i], m)
			}
		}
	}

	out := make([]NodeTarget, 0, len(groups))
	for _, g := range groups {
		pick := 0
		for i, m := range g {
			if m.Node != 0 {
				pick = i
				break
			}
		}
		target := g[pick]
		for i, m := range g {
			if i != pick {
				target.SharedWith = append(target.SharedWith, m)
			}
		}
		out = append(out, target)
	}
	return out
}

func containsAddress(nodes []NodeTarget, addr string) bool {
	for i := range nodes {
		if nodes[i].Address() == addr {
			return true
		}
	}
	return false
}

// UniquePhones returns deduplicated phone numbers preserving order.
func UniquePhones(nodes []NodeTarget) []string {
	seen := make(map[string]bool, len(nodes))
	var phones []string
	for _, n := range nodes {
		if !seen[n.Phone] {
			seen[n.Phone] = true
			phones = append(phones, n.Phone)
		}
	}
	return phones
}

// callWindowMargin keeps calls this far inside a node's hours at both ends:
// its clock may be off, and a call that starts in time must also end in time.
// Outside its hours a person may answer the line.
const callWindowMargin = 5 * time.Minute

// GetNodeAvailability returns the hours a node may be called, from its flags.
// Flags that cannot be read leave the zone mail hour, never "any time", and so
// do nodes that share the number but declare different hours: mail hour is the
// one period they must all keep.
func GetNodeAvailability(node *NodeTarget) *timeavail.NodeAvailability {
	avail, err := timeavail.ParseAvailability(node.Flags, node.Zone, node.Phone)
	agreed := err == nil
	for i := range node.SharedWith {
		other, err := timeavail.ParseAvailability(node.SharedWith[i].Flags, node.SharedWith[i].Zone, node.Phone)
		agreed = agreed && err == nil &&
			timeavail.FormatAvailability(other) == timeavail.FormatAvailability(avail)
	}
	if !agreed {
		avail = &timeavail.NodeAvailability{
			Windows:      []timeavail.TimeWindow{*timeavail.GetZMHWindow(node.Zone)},
			IsDefaultZMH: true,
			HasPSTN:      true,
			PhoneNumber:  node.Phone,
		}
	}
	return avail.Narrowed(callWindowMargin)
}

// nodeCallSchedule pairs a node with its computed call schedule for sorting.
type nodeCallSchedule struct {
	node     NodeTarget
	schedule *timeavail.CallSchedule
	avail    *timeavail.NodeAvailability
}

// waitForCallWindow blocks until the target time or context cancellation,
// logging periodic reminders so the user knows the process is still alive.
func waitForCallWindow(ctx context.Context, target time.Time, nodeAddr, nodeName string, log *TestLogger) {
	const reminderInterval = 5 * time.Minute
	for {
		remaining := time.Until(target)
		if remaining <= 0 {
			return
		}
		// Use the shorter of remaining time or reminder interval
		waitDur := remaining
		if waitDur > reminderInterval {
			waitDur = reminderInterval
		}
		select {
		case <-time.After(waitDur):
			if time.Until(target) > 0 {
				log.Info("Node %s (%s): still waiting for call window at %s UTC (%v remaining, now %s UTC)",
					nodeAddr, nodeName, target.Format("15:04"),
					time.Until(target).Round(time.Second), time.Now().UTC().Format("15:04"))
			}
		case <-ctx.Done():
			return
		}
	}
}

// ScheduleNodes returns a channel that emits phoneJobs in time-aware order.
// CM and currently-callable nodes are emitted first, then deferred nodes are
// emitted when their call window opens. When operators are configured, each job
// includes the full operator list for failover (rather than emitting separate jobs).
// The goroutine exits when all nodes have been emitted or ctx is cancelled.
func ScheduleNodes(ctx context.Context, nodes []NodeTarget, operatorsForPhone func(string) []OperatorConfig, log *TestLogger) <-chan phoneJob {
	jobs := make(chan phoneJob, 100)
	nodes = groupByPhone(nodes) // one call per number, whoever lists it

	go func() {
		defer close(jobs)

		now := time.Now().UTC()
		sched := timeavail.NewScheduler(now)

		// Compute schedules and sort: callable first, then by next call time
		var scheduled []nodeCallSchedule
		for _, n := range nodes {
			avail := GetNodeAvailability(&n)
			cs := sched.GetNextCallTime(avail)
			scheduled = append(scheduled, nodeCallSchedule{node: n, schedule: cs, avail: avail})
		}

		sort.SliceStable(scheduled, func(i, j int) bool {
			si, sj := scheduled[i].schedule, scheduled[j].schedule
			// Callable before not-callable
			if si.IsCallable != sj.IsCallable {
				return si.IsCallable
			}
			// Both not callable: earlier window first
			if !si.IsCallable && !sj.IsCallable {
				if !si.NextCall.IsZero() && !sj.NextCall.IsZero() {
					return si.NextCall.Before(sj.NextCall)
				}
			}
			return false
		})

		testNum := 0
		for _, entry := range scheduled {
			n := entry.node
			cs := entry.schedule
			avail := entry.avail

			// Wait for call window if not currently callable
			if !cs.IsCallable {
				if cs.NextCall.IsZero() {
					log.Warn("Node %s (%s): no call window found, not calling", n.Address(), n.SystemName)
					continue
				} else {
					waitDur := time.Until(cs.NextCall)
					if waitDur > 0 {
						log.Info("Node %s (%s): waiting %v until call window at %s UTC (now %s UTC)",
							n.Address(), n.SystemName, waitDur.Round(time.Second), cs.NextCall.Format("15:04"), time.Now().UTC().Format("15:04"))
						waitForCallWindow(ctx, cs.NextCall, n.Address(), n.SystemName, log)
						if ctx.Err() != nil {
							return
						}
					}
				}
			}

			// Recheck availability with CURRENT time (queue delay may have closed the window)
			if avail != nil && !avail.IsCallableNow(time.Now().UTC()) {
				recheckSched := timeavail.NewScheduler(time.Now().UTC())
				recheckCS := recheckSched.GetNextCallTime(avail)
				if !recheckCS.NextCall.IsZero() {
					waitDur := time.Until(recheckCS.NextCall)
					if waitDur > 0 {
						log.Info("Node %s (%s): window closed during queue delay, waiting %v until %s UTC (now %s UTC)",
							n.Address(), n.SystemName, waitDur.Round(time.Second), recheckCS.NextCall.Format("15:04"), time.Now().UTC().Format("15:04"))
						waitForCallWindow(ctx, recheckCS.NextCall, n.Address(), n.SystemName, log)
						if ctx.Err() != nil {
							return
						}
					}
				}
			}

			// Emit ONE job per number with operator list for failover
			testNum++
			var ops []OperatorConfig
			if operatorsForPhone != nil {
				ops = operatorsForPhone(n.Phone)
			}
			nodeCopy := n // copy for pointer stability
			job := phoneJob{
				phone:            n.Phone,
				operators:        ops,
				testNum:          testNum,
				nodeAddress:      n.Address(),
				nodeSystemName:   strings.ReplaceAll(n.SystemName, "_", " "),
				nodeLocation:     strings.ReplaceAll(n.Location, "_", " "),
				nodeSysop:        strings.ReplaceAll(n.SysopName, "_", " "),
				nodeTarget:       &nodeCopy,
				nodeAvailability: avail,
			}
			log.Info("Node %s: hours %s UTC", n.Address(), timeavail.FormatAvailability(avail))

			select {
			case jobs <- job:
			case <-ctx.Done():
				return
			}
		}
	}()

	return jobs
}

// PSTN mark kinds understood by POST /api/modem/pstn-dead.
const (
	pstnMarkKindDead  = "dead"  // number does not answer / is disconnected
	pstnMarkKindVoice = "voice" // a person answers: never call
)

// pstnMarkRequest is the body of POST/DELETE /api/modem/pstn-dead.
type pstnMarkRequest struct {
	Zone   int    `json:"zone"`
	Net    int    `json:"net"`
	Node   int    `json:"node"`
	Reason string `json:"reason,omitempty"`
	Kind   string `json:"kind,omitempty"`
	// Phone binds the mark to one number (digits only): the server stops
	// applying it once the node lists a different one.
	Phone string `json:"phone,omitempty"`
}

// sendPSTNMark sets (POST) or clears (DELETE) a node's PSTN mark on the server.
func sendPSTNMark(ctx context.Context, baseURL, apiKey, method string, mark pstnMarkRequest) error {
	body, err := json.Marshal(mark)
	if err != nil {
		return fmt.Errorf("failed to encode request: %w", err)
	}

	apiURL := strings.TrimRight(baseURL, "/") + "/api/modem/pstn-dead"
	req, err := http.NewRequestWithContext(ctx, method, apiURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("API request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("API returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return nil
}

// handlePSTNDeadCommand handles the -mark-dead, -mark-voice and -unmark-dead
// CLI commands. Loads config for API URL/key, calls the API, and exits.
// kind and phone apply to marking only; unmarking clears either kind.
func handlePSTNDeadCommand(markAddr, unmarkAddr, reason, kind, phone, configPath string) {
	// Load config to get API credentials
	var cfg *Config
	var err error
	if configPath != "" {
		cfg, err = LoadConfig(configPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: Failed to load config: %v\n", err)
			os.Exit(1)
		}
	} else if discovered := DiscoverConfigFile(); discovered != "" {
		cfg, err = LoadConfig(discovered)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: Failed to load config %s: %v\n", discovered, err)
			os.Exit(1)
		}
	} else {
		cfg = DefaultConfig()
	}

	if cfg.NodelistDB.URL == "" {
		fmt.Fprintf(os.Stderr, "ERROR: nodelistdb.url is required in config for PSTN dead management\n")
		os.Exit(1)
	}
	if cfg.NodelistDB.APIKey == "" {
		fmt.Fprintf(os.Stderr, "ERROR: nodelistdb.api_key is required in config for PSTN dead management\n")
		os.Exit(1)
	}

	// Determine operation
	addr := markAddr
	method := "POST"
	if addr == "" {
		addr = unmarkAddr
		method = "DELETE"
	}

	zone, net, node, err := ParseNodeAddress(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: Invalid node address %q: %v\n", addr, err)
		os.Exit(1)
	}
	mark := pstnMarkRequest{Zone: zone, Net: net, Node: node}

	if method == "DELETE" {
		if err := sendPSTNMark(context.Background(), cfg.NodelistDB.URL, cfg.NodelistDB.APIKey, method, mark); err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "Unmarking node %d:%d/%d as PSTN dead: OK\n", zone, net, node)
		fmt.Fprintf(os.Stderr, "Note: the local do-not-call list (%s) is not changed; edit it by hand if the number may be dialled again\n", cfg.DoNotCallPath())
		return
	}

	mark.Reason = reason
	mark.Kind = kind
	if kind == pstnMarkKindVoice {
		// A voice mark is about a telephone number, not a node address: bind
		// it to the number so it lapses when the node lists a new one.
		mark.Phone = phoneDigits(phone)
		if mark.Phone == "" {
			target, err := FetchNodeByAddress(cfg.NodelistDB.URL, zone, net, node, 30*time.Second)
			if err != nil {
				fmt.Fprintf(os.Stderr, "WARNING: could not look up the node's phone (%v); the mark will apply to any number it lists. Use -mark-phone to bind it.\n", err)
			} else {
				mark.Phone = phoneDigits(target.Phone)
			}
		}
	}

	if err := sendPSTNMark(context.Background(), cfg.NodelistDB.URL, cfg.NodelistDB.APIKey, method, mark); err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
		os.Exit(1)
	}

	if kind != pstnMarkKindVoice {
		fmt.Fprintf(os.Stderr, "Marking node %d:%d/%d as PSTN dead: OK\n", zone, net, node)
		return
	}
	fmt.Fprintf(os.Stderr, "Marking node %d:%d/%d as a voice line (phone %q): OK\n", zone, net, node, mark.Phone)

	// The server mark only keeps a number out of API-driven runs; the local
	// list is what stops -phone and -node from dialling it.
	if mark.Phone == "" {
		return
	}
	listReason := reason
	if listReason == "" {
		listReason = "marked as a voice line by hand"
	}
	list, err := LoadDoNotCallList(cfg.DoNotCallPath())
	if err == nil {
		_, err = list.Add(mark.Phone, fmt.Sprintf("%d:%d/%d", zone, net, node), listReason, time.Now())
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: the number was NOT added to the local do-not-call list: %v\n", err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "Do-not-call list %s now holds %s\n", cfg.DoNotCallPath(), mark.Phone)
}
