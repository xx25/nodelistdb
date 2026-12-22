package storage

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/nodelistdb/internal/database"
)

// FlagFirstAppearance represents the first occurrence of a flag
type FlagFirstAppearance struct {
	Zone         int       `json:"zone"`
	Net          int       `json:"net"`
	Node         int       `json:"node"`
	NodelistDate time.Time `json:"nodelist_date"`
	SystemName   string    `json:"system_name"`
	Location     string    `json:"location"`
	SysopName    string    `json:"sysop_name"`
}

// FlagUsageByYear represents flag usage statistics for a year
type FlagUsageByYear struct {
	Year       int     `json:"year"`
	NodeCount  int     `json:"node_count"`
	TotalNodes int     `json:"total_nodes"`
	Percentage float64 `json:"percentage"`
}

// NetworkAppearance represents a continuous period when a network was active
type NetworkAppearance struct {
	StartDate     time.Time `json:"start_date"`
	EndDate       time.Time `json:"end_date"`
	StartDayNum   int       `json:"start_day_num"`
	EndDayNum     int       `json:"end_day_num"`
	DurationDays  int       `json:"duration_days"`
	NodelistCount int       `json:"nodelist_count"`
}

// NetworkHistory represents the complete history of a network
type NetworkHistory struct {
	Zone        int                 `json:"zone"`
	Net         int                 `json:"net"`
	NetworkName string              `json:"network_name"`
	FirstSeen   time.Time           `json:"first_seen"`
	LastSeen    time.Time           `json:"last_seen"`
	TotalDays   int                 `json:"total_days"`
	ActiveDays  int                 `json:"active_days"`
	Appearances []NetworkAppearance `json:"appearances"`
}

// AnalyticsOperations handles analytics-related database operations
type AnalyticsOperations struct {
	db           database.DatabaseInterface
	queryBuilder QueryBuilderInterface
	resultParser ResultParserInterface
	pstnDeadOps  *PSTNDeadOperations
	mu           sync.RWMutex
}

// NewAnalyticsOperations creates a new AnalyticsOperations instance
func NewAnalyticsOperations(db database.DatabaseInterface, queryBuilder QueryBuilderInterface, resultParser ResultParserInterface, pstnDeadOps *PSTNDeadOperations) *AnalyticsOperations {
	return &AnalyticsOperations{
		db:           db,
		queryBuilder: queryBuilder,
		resultParser: resultParser,
		pstnDeadOps:  pstnDeadOps,
	}
}

// GetFlagFirstAppearance finds the first node that used a specific flag.
// An empty domain searches all networks.
func (ao *AnalyticsOperations) GetFlagFirstAppearance(ctx context.Context, flag string, domain string) (*FlagFirstAppearance, error) {
	ao.mu.RLock()
	defer ao.mu.RUnlock()

	if flag == "" {
		return nil, fmt.Errorf("flag cannot be empty")
	}

	conn := ao.db.Conn()
	query := ao.queryBuilder.FlagFirstAppearanceSQL()

	// Query uses pre-aggregated flag_statistics table
	row := conn.QueryRowContext(ctx, query, flag, domain, domain)

	var fa FlagFirstAppearance
	err := row.Scan(
		&fa.Zone,
		&fa.Net,
		&fa.Node,
		&fa.NodelistDate,
		&fa.SystemName,
		&fa.Location,
		&fa.SysopName,
	)

	if err != nil {
		if err.Error() == "sql: no rows in result set" {
			return nil, nil // No results found
		}
		return nil, fmt.Errorf("failed to scan flag first appearance: %w", err)
	}

	return &fa, nil
}

// GetFlagUsageByYear returns the usage statistics of a flag by year.
// Pass a concrete domain: totals are stored per network, and mixing
// networks would make the percentages meaningless.
func (ao *AnalyticsOperations) GetFlagUsageByYear(ctx context.Context, flag string, domain string) ([]FlagUsageByYear, error) {
	ao.mu.RLock()
	defer ao.mu.RUnlock()

	if flag == "" {
		return nil, fmt.Errorf("flag cannot be empty")
	}
	if domain == "" {
		domain = database.DefaultDomain
	}

	conn := ao.db.Conn()
	query := ao.queryBuilder.FlagUsageByYearSQL()

	// Query uses pre-aggregated flag_statistics table
	rows, err := conn.QueryContext(ctx, query, domain, domain, flag, domain, domain)
	if err != nil {
		return nil, fmt.Errorf("failed to query flag usage by year: %w", err)
	}
	defer rows.Close()

	var results []FlagUsageByYear
	for rows.Next() {
		var fu FlagUsageByYear
		err := rows.Scan(&fu.Year, &fu.TotalNodes, &fu.NodeCount, &fu.Percentage)
		if err != nil {
			return nil, fmt.Errorf("failed to scan flag usage row: %w", err)
		}
		results = append(results, fu)
	}

	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating rows: %w", err)
	}

	return results, nil
}

// GetNetworkHistory returns the complete appearance history of a network.
// An empty domain searches all FTN networks.
func (ao *AnalyticsOperations) GetNetworkHistory(ctx context.Context, zone, net int, domain string) (*NetworkHistory, error) {
	ao.mu.RLock()
	defer ao.mu.RUnlock()

	conn := ao.db.Conn()

	// First, get the network name from node 0 if it exists
	nameQuery := ao.queryBuilder.NetworkNameSQL()
	var networkName string
	err := conn.QueryRowContext(ctx, nameQuery, zone, net, domain, domain).Scan(&networkName)
	if err != nil {
		// Network might not have a coordinator, use default name
		networkName = fmt.Sprintf("Network %d:%d", zone, net)
	}

	// Get all appearances of the network
	historyQuery := ao.queryBuilder.NetworkHistorySQL()
	rows, err := conn.QueryContext(ctx, historyQuery, zone, net, domain, domain)
	if err != nil {
		return nil, fmt.Errorf("failed to query network history: %w", err)
	}
	defer rows.Close()

	var appearances []NetworkAppearance
	var firstSeen, lastSeen time.Time
	var totalNodelistCount int

	for rows.Next() {
		var app NetworkAppearance
		err := rows.Scan(
			&app.StartDate,
			&app.EndDate,
			&app.StartDayNum,
			&app.EndDayNum,
			&app.NodelistCount,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan network appearance: %w", err)
		}

		app.DurationDays = int(app.EndDate.Sub(app.StartDate).Hours()/24) + 1
		appearances = append(appearances, app)
		totalNodelistCount += app.NodelistCount

		if firstSeen.IsZero() || app.StartDate.Before(firstSeen) {
			firstSeen = app.StartDate
		}
		if app.EndDate.After(lastSeen) {
			lastSeen = app.EndDate
		}
	}

	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating rows: %w", err)
	}

	if len(appearances) == 0 {
		return nil, nil // Network not found
	}

	totalDays := int(lastSeen.Sub(firstSeen).Hours()/24) + 1

	return &NetworkHistory{
		Zone:        zone,
		Net:         net,
		NetworkName: networkName,
		FirstSeen:   firstSeen,
		LastSeen:    lastSeen,
		TotalDays:   totalDays,
		ActiveDays:  totalNodelistCount,
		Appearances: appearances,
	}, nil
}

// nodeFlagNamesSQL is every flag a stored node carries, as an array: the
// plain flags, the modem flags, and the names filed in the Internet
// configuration. Those are the keys of its three maps and the values of its
// information flags. They used to be picked out of its text as any three
// capitals between quotes, which missed IP and INO4. The keys are read from
// the column's own paths: writing it out as text, for every row ever stored,
// was nearly all of the time the statement took.
const nodeFlagNamesSQL = "arrayConcat(" +
	"flags, modem_flags, " +
	"arrayMap(p -> splitByChar('.', p)[2], arrayFilter(" +
	"p -> startsWith(p, 'protocols.') OR startsWith(p, 'defaults.') OR startsWith(p, 'email_protocols.'), " +
	"JSONAllPaths(internet_config))), " +
	"arrayMap(x -> assumeNotNull(x), internet_config.info_flags.:`Array(Nullable(String))`))"

// flagStatisticsYearSQL recomputes the flag statistics of one year of one
// network from the nodes stored for it, and inserts them: one row per flag,
// dated the last day of that year.
//
// A row says how many different nodes carried the flag in any nodelist of
// the year, how many nodes the year had, and which node carried the flag
// first, in any year. The date is the row's place in the table's key and its
// version, so the rows of a year replace the ones written for it before.
// They used to be dated by the nodelist that was imported and counted that
// one list, which left a row per flag for every list of the year, each with
// another number, and the flag page listed the year once for each.
//
// What it cannot do is take a row back: a flag that is gone from every
// nodelist of the year, after nodes were deleted and imported again, keeps
// the row it had. After such a repair, rebuild the table as migration 022
// does.
//
// Placeholders, in the order flagStatisticsYearArgs gives them: the first and the last day of the year and the
// network (the year's flags), the network twice (where each flag first
// appears, and that node's row), the first and the last day and the network
// (the year's nodes), then the year, its last day and the network (the
// columns written).
const flagStatisticsYearSQL = `
	INSERT INTO flag_statistics (
		flag,
		year,
		nodelist_date,
		domain,
		unique_nodes,
		total_nodes_in_year,
		first_zone,
		first_net,
		first_node,
		first_nodelist_date,
		first_day_number,
		first_system_name,
		first_location,
		first_sysop_name,
		first_phone,
		first_node_type,
		first_region,
		first_max_speed,
		first_is_cm,
		first_is_mo,
		first_has_inet,
		first_raw_line
	)
	WITH
	-- Every flag of every node in the nodelists of the year
	year_node_flags AS (
		SELECT
			zone,
			net,
			node,
			arrayJoin(` + nodeFlagNamesSQL + `) AS flag
		FROM nodes
		WHERE nodelist_date >= toDate(?) AND nodelist_date <= toDate(?) AND domain = ?
	),
	-- How many different nodes carried each flag in the year
	flag_year_stats AS (
		SELECT
			flag,
			uniqExact((zone, net, node)) AS unique_nodes
		FROM year_node_flags
		GROUP BY flag
	),
	-- Where each of those flags first appears, in any year: the earliest
	-- nodelist, and in it the lowest address, so that the same nodes give
	-- the same answer every time
	first_keys AS (
		SELECT flag, min((nodelist_date, zone, net, node, conflict_sequence)) AS k
		FROM (
			SELECT
				nodelist_date,
				zone,
				net,
				node,
				conflict_sequence,
				arrayJoin(` + nodeFlagNamesSQL + `) AS flag
			FROM nodes
			WHERE domain = ?
		)
		WHERE flag IN (SELECT flag FROM flag_year_stats)
		GROUP BY flag
	),
	-- That node's row
	first_rows AS (
		SELECT
			fk.flag AS flag,
			n.zone AS zone,
			n.net AS net,
			n.node AS node,
			n.nodelist_date AS nodelist_date,
			n.day_number AS day_number,
			n.system_name AS system_name,
			n.location AS location,
			n.sysop_name AS sysop_name,
			n.phone AS phone,
			toString(n.node_type) AS node_type,
			n.region AS region,
			n.max_speed AS max_speed,
			n.is_cm AS is_cm,
			n.is_mo AS is_mo,
			n.has_inet AS has_inet,
			n.raw_line AS raw_line
		FROM nodes AS n
		INNER JOIN first_keys AS fk
			ON n.nodelist_date = tupleElement(fk.k, 1)
			AND n.zone = tupleElement(fk.k, 2)
			AND n.net = tupleElement(fk.k, 3)
			AND n.node = tupleElement(fk.k, 4)
			AND n.conflict_sequence = tupleElement(fk.k, 5)
		WHERE n.domain = ?
		  AND n.nodelist_date IN (SELECT tupleElement(k, 1) FROM first_keys)
		LIMIT 1 BY fk.flag
	),
	-- How many different nodes the year had
	year_nodes AS (
		SELECT uniqExact((zone, net, node)) AS total_nodes
		FROM nodes
		WHERE nodelist_date >= toDate(?) AND nodelist_date <= toDate(?) AND domain = ?
	)
	SELECT
		s.flag,
		toUInt16(?) AS year,
		toDate(?) AS nodelist_date,
		? AS domain,
		s.unique_nodes,
		(SELECT total_nodes FROM year_nodes) AS total_nodes_in_year,
		f.zone,
		f.net,
		f.node,
		f.nodelist_date,
		f.day_number,
		f.system_name,
		f.location,
		f.sysop_name,
		f.phone,
		f.node_type,
		f.region,
		f.max_speed,
		f.is_cm,
		f.is_mo,
		f.has_inet,
		f.raw_line
	FROM flag_year_stats AS s
	INNER JOIN first_rows AS f ON s.flag = f.flag
`

// flagStatisticsYearArgs are the statement's arguments for one year of one
// network. The days are text, which the statement's toDate reads.
func flagStatisticsYearArgs(year int, domain string) []any {
	first, last := fmt.Sprintf("%04d-01-01", year), fmt.Sprintf("%04d-12-31", year)
	return []any{
		first, last, domain, // the year's flags
		domain, domain, // first appearances, and their rows
		first, last, domain, // the year's nodes
		year, last, domain, // the columns written
	}
}

// UpdateFlagStatistics brings flag_statistics up to date after a nodelist of
// the given date was imported into one network: the statistics of that
// nodelist's year are computed again from all its nodelists. Networks never
// mix.
func (ao *AnalyticsOperations) UpdateFlagStatistics(nodelistDate time.Time, domain string) error {
	ao.mu.Lock()
	defer ao.mu.Unlock()

	if nodelistDate.IsZero() {
		return fmt.Errorf("nodelist date cannot be zero")
	}
	if domain == "" {
		domain = database.DefaultDomain
	}

	conn := ao.db.Conn()

	_, err := conn.Exec(flagStatisticsYearSQL, flagStatisticsYearArgs(nodelistDate.Year(), domain)...)
	if err != nil {
		return fmt.Errorf("failed to update flag_statistics for date %s: %w", nodelistDate.Format("2006-01-02"), err)
	}

	return nil
}

// GetOnThisDayNodes finds nodes that were first added on this day (month/day) in previous years
// A node is considered "new" when a sysop first appears with that node address
// YearsActive is calculated from first appearance to final disappearance (ignoring temporary gaps)
func (ao *AnalyticsOperations) GetOnThisDayNodes(ctx context.Context, month, day int, limit int, activeOnly bool, domain string) ([]OnThisDayNode, error) {
	ao.mu.RLock()
	defer ao.mu.RUnlock()

	conn := ao.db.Conn()

	// Scope both nodes scans to one FTN network ("" = all networks)
	domainFilter := domainFilterSQL(domain, "")

	// Build the active filter clause
	activeFilter := ""
	if activeOnly {
		activeFilter = "AND nl.last_seen >= md.latest_date"
	}

	// Build limit clause
	limitClause := ""
	if limit > 0 {
		limitClause = fmt.Sprintf("LIMIT %d", limit)
	}

	// Query explanation:
	// 1. Find the first and last appearance of each (zone, net, node, sysop_name) combination
	// 2. Filter to only those whose first appearance was on the specified month/day
	// 3. Check if still active by comparing last_seen to the max nodelist date
	// 4. Calculate years active from first to last appearance
	query := fmt.Sprintf(`
		WITH
		-- Latest nodelist date per network, to determine if a node is still active
		max_date AS (
			SELECT domain, max(nodelist_date) as latest_date FROM nodes WHERE 1 = 1 %s GROUP BY domain
		),
		-- Get first and last appearance for each (domain, zone, net, node, sysop_name) combination
		node_lifetimes AS (
			SELECT
				domain,
				zone,
				net,
				node,
				sysop_name,
				argMin(system_name, nodelist_date) as first_system_name,
				argMin(location, nodelist_date) as first_location,
				min(nodelist_date) as first_appeared,
				max(nodelist_date) as last_seen,
				argMin(
					concat(
						if(node_type != '', node_type, ''),
						if(node_type != '', ',', ''),
						toString(node), ',',
						system_name, ',',
						location, ',',
						sysop_name, ',',
						phone, ',',
						toString(max_speed),
						if(length(flags) > 0, ',', ''),
						arrayStringConcat(flags, ',')
					),
					nodelist_date
				) as raw_line
			FROM nodes
			-- the lists of 1985 name no sysops
			WHERE sysop_name != '' %s
			GROUP BY domain, zone, net, node, sysop_name
		)
		SELECT
			nl.zone,
			nl.net,
			nl.node,
			nl.sysop_name,
			nl.first_system_name,
			nl.first_location,
			nl.first_appeared,
			nl.last_seen,
			toYear(nl.last_seen) - toYear(nl.first_appeared) + 1 as years_active,
			nl.last_seen >= md.latest_date as still_active,
			nl.raw_line
		FROM node_lifetimes nl
		INNER JOIN max_date md ON nl.domain = md.domain
		WHERE toMonth(nl.first_appeared) = ?
		  AND toDayOfMonth(nl.first_appeared) = ?
		  AND toYear(nl.first_appeared) < toYear(today())
		  %s
		ORDER BY nl.first_appeared DESC, nl.zone, nl.net, nl.node
		%s
	`, domainFilter, domainFilter, activeFilter, limitClause)

	rows, err := conn.QueryContext(ctx, query, month, day)
	if err != nil {
		return nil, fmt.Errorf("failed to query on this day nodes: %w", err)
	}
	defer rows.Close()

	var results []OnThisDayNode
	for rows.Next() {
		var n OnThisDayNode
		err := rows.Scan(
			&n.Zone,
			&n.Net,
			&n.Node,
			&n.SysopName,
			&n.SystemName,
			&n.Location,
			&n.FirstAppeared,
			&n.LastSeen,
			&n.YearsActive,
			&n.StillActive,
			&n.RawLine,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan on this day node row: %w", err)
		}
		results = append(results, n)
	}

	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating on this day rows: %w", err)
	}

	return results, nil
}

// pstnPhoneCleanRegex removes non-digit characters except leading +
var pstnPhoneCleanRegex = regexp.MustCompile(`[^\d+]`)

// normalizePhone converts a phone number to standard format for display.
// Duplicates modem.NormalizePhone logic to avoid import cycle (modem imports storage).
func normalizePhone(phone string) string {
	if phone == "" {
		return ""
	}
	phone = strings.TrimSpace(phone)
	lower := strings.ToLower(phone)
	if lower == "-unpublished-" || lower == "unpublished" || lower == "-" || lower == "none" {
		return ""
	}
	cleaned := pstnPhoneCleanRegex.ReplaceAllString(phone, "")
	if !strings.HasPrefix(cleaned, "+") {
		cleaned = "+" + cleaned
	}
	if len(cleaned) < 4 {
		return ""
	}
	return cleaned
}

// MaxPSTNSearchLimit is the maximum number of PSTN nodes that can be returned.
// Higher than MaxSearchLimit because modem-tester needs the full list.
const MaxPSTNSearchLimit = 10000

// GetPSTNCMNodes returns nodes from the latest nodelist that have valid phone numbers and CM flag
// Phone numbers like "-Unpublished-" and "000-000-000-000" are excluded
// Down and Hold nodes are excluded as they are not operational
func (ao *AnalyticsOperations) GetPSTNCMNodes(ctx context.Context, limit int) ([]PSTNNode, error) {
	ao.mu.RLock()
	defer ao.mu.RUnlock()

	if limit <= 0 {
		limit = DefaultSearchLimit
	}
	if limit > MaxSearchLimit {
		limit = MaxSearchLimit
	}

	conn := ao.db.Conn()

	query := `
		WITH latest_date AS (
			SELECT MAX(nodelist_date) as max_date FROM nodes WHERE domain = 'fidonet'
		)
		SELECT
			zone,
			net,
			node,
			system_name,
			location,
			sysop_name,
			phone,
			is_cm,
			nodelist_date,
			node_type,
			max_speed,
			flags,
			modem_flags
		FROM nodes
		WHERE domain = 'fidonet'
		  AND nodelist_date = (SELECT max_date FROM latest_date)
		  AND conflict_sequence = 0
		  AND is_cm = true
		  AND phone != ''
		  AND phone != '-Unpublished-'
		  AND phone != '000-000-000-000'
		  AND node_type NOT IN ('Down', 'Hold')
		ORDER BY zone, net, node
		LIMIT ?`

	rows, err := conn.QueryContext(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to query PSTN CM nodes: %w", err)
	}
	defer rows.Close()

	var results []PSTNNode
	for rows.Next() {
		var n PSTNNode
		var flags []string
		var modemFlags []string
		err := rows.Scan(
			&n.Zone,
			&n.Net,
			&n.Node,
			&n.SystemName,
			&n.Location,
			&n.SysopName,
			&n.Phone,
			&n.IsCM,
			&n.NodelistDate,
			&n.NodeType,
			&n.MaxSpeed,
			&flags,
			&modemFlags,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan PSTN CM node row: %w", err)
		}
		n.Flags = flags
		n.ModemFlags = modemFlags
		n.PhoneNormalized = normalizePhone(n.Phone)
		results = append(results, n)
	}

	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating PSTN CM rows: %w", err)
	}

	return results, nil
}

// GetPSTNNodes returns ALL nodes from the latest nodelist that have valid phone numbers.
// Unlike GetPSTNCMNodes, this includes both CM and non-CM nodes.
// Excludes Down/Hold nodes and unpublished/invalid phones. Coordinator entries
// (node 0) are included: they are tested like any node, and modem-test dials a
// number listed by several entries once, recording the result for each.
// zone=0 returns all zones. An empty domain searches all FTN networks.
func (ao *AnalyticsOperations) GetPSTNNodes(ctx context.Context, limit int, zone int, domain string) ([]PSTNNode, error) {
	ao.mu.RLock()
	defer ao.mu.RUnlock()

	if limit <= 0 {
		limit = DefaultSearchLimit
	}
	if limit > MaxPSTNSearchLimit {
		limit = MaxPSTNSearchLimit
	}

	conn := ao.db.Conn()

	domainFilter := domainFilterSQL(domain, "")

	// "Latest nodelist" is resolved PER NETWORK: with an empty domain a
	// single global MAX(nodelist_date) would silently drop every network
	// whose newest import is older than the newest overall (weekly fsxNet
	// vs daily fidonet). Same pattern as GetFileRequestNodes.
	query := fmt.Sprintf(`
		SELECT
			zone,
			net,
			node,
			system_name,
			location,
			sysop_name,
			phone,
			is_cm,
			nodelist_date,
			node_type,
			max_speed,
			flags,
			modem_flags
		FROM nodes
		WHERE (domain, nodelist_date) IN (
			SELECT domain, MAX(nodelist_date) FROM nodes WHERE 1 = 1 %s GROUP BY domain
		  )
		  %s
		  AND conflict_sequence = 0
		  AND phone != ''
		  AND phone != '-Unpublished-'
		  AND phone != '000-000-000-000'
		  AND node_type NOT IN ('Down', 'Hold')`, domainFilter, domainFilter)

	args := []interface{}{}
	if zone > 0 {
		query += " AND zone = ?"
		args = append(args, zone)
	}
	query += " ORDER BY zone, net, node LIMIT ?"
	args = append(args, limit)

	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query PSTN nodes: %w", err)
	}
	defer rows.Close()

	var results []PSTNNode
	for rows.Next() {
		var n PSTNNode
		var flags []string
		var modemFlags []string
		err := rows.Scan(
			&n.Zone,
			&n.Net,
			&n.Node,
			&n.SystemName,
			&n.Location,
			&n.SysopName,
			&n.Phone,
			&n.IsCM,
			&n.NodelistDate,
			&n.NodeType,
			&n.MaxSpeed,
			&flags,
			&modemFlags,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan PSTN node row: %w", err)
		}
		n.Flags = flags
		n.ModemFlags = modemFlags
		n.PhoneNormalized = normalizePhone(n.Phone)
		results = append(results, n)
	}

	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating PSTN rows: %w", err)
	}

	// Enrich with PSTN dead status. The dead-node table is keyed by bare
	// zone:net/node with no domain column, and markers have only ever been
	// recorded for fidonet — so skip the enrichment for other networks
	// rather than mislabel an unrelated address that reuses the same 3-D key.
	if ao.pstnDeadOps != nil && (domain == "" || domain == "fidonet") {
		deadSet, err := ao.pstnDeadOps.GetDeadNodeSet(ctx)
		if cerr := contextErr(err); cerr != nil {
			// Not "no markers"; the request is over. Returning the rows
			// unenriched would cache every dead number as callable.
			return nil, cerr
		}
		if err == nil && len(deadSet) > 0 {
			for i := range results {
				key := [3]int{results[i].Zone, results[i].Net, results[i].Node}
				if mark, ok := deadSet[key]; ok && mark.AppliesTo(results[i].Phone) {
					results[i].IsPSTNDead = true
					results[i].PSTNDeadReason = mark.Reason
					results[i].PSTNDeadKind = mark.Kind
				}
			}
		}
	}

	return results, nil
}

// GetFileRequestNodes returns nodes from the latest nodelist that have file request flags (XA-XX)
// Excludes Down/Hold nodes, coordinators (node=0), and conflict duplicates.
// An empty domain searches all FTN networks.
func (ao *AnalyticsOperations) GetFileRequestNodes(ctx context.Context, limit int, domain string) ([]FileRequestNode, error) {
	ao.mu.RLock()
	defer ao.mu.RUnlock()

	if limit <= 0 {
		limit = DefaultSearchLimit
	}
	if limit > MaxPSTNSearchLimit {
		limit = MaxPSTNSearchLimit
	}

	conn := ao.db.Conn()

	domainFilter := domainFilterSQL(domain, "")

	query := fmt.Sprintf(`
		SELECT
			zone,
			net,
			node,
			system_name,
			location,
			sysop_name,
			arrayFirst(f -> f IN ('XA', 'XB', 'XC', 'XP', 'XR', 'XW', 'XX'), flags) as file_request_flag,
			nodelist_date,
			node_type,
			flags
		FROM nodes
		WHERE (domain, nodelist_date) IN (SELECT domain, MAX(nodelist_date) FROM nodes WHERE 1 = 1 %s GROUP BY domain)
		  %s
		  AND conflict_sequence = 0
		  AND hasAny(flags, ['XA', 'XB', 'XC', 'XP', 'XR', 'XW', 'XX'])
		  AND node != 0
		  AND node_type NOT IN ('Down', 'Hold')
		ORDER BY zone, net, node
		LIMIT ?`, domainFilter, domainFilter)

	rows, err := conn.QueryContext(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to query file request nodes: %w", err)
	}
	defer rows.Close()

	var results []FileRequestNode
	for rows.Next() {
		var n FileRequestNode
		var flags []string
		err := rows.Scan(
			&n.Zone,
			&n.Net,
			&n.Node,
			&n.SystemName,
			&n.Location,
			&n.SysopName,
			&n.FileRequestFlag,
			&n.NodelistDate,
			&n.NodeType,
			&flags,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan file request node row: %w", err)
		}
		n.Flags = flags
		results = append(results, n)
	}

	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating file request rows: %w", err)
	}

	return results, nil
}

// Close closes the analytics operations
func (ao *AnalyticsOperations) Close() error {
	ao.mu.Lock()
	defer ao.mu.Unlock()
	// Nothing to close at this level
	return nil
}
