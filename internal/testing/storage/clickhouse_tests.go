package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nodelistdb/internal/testing/models"
)

// StoreTestResult stores a single test result.
// Safe for concurrent use: the daemon's worker goroutines call this directly,
// once per hostname, while testing a multi-hostname node.
func (s *ClickHouseStorage) StoreTestResult(ctx context.Context, result *models.TestResult) error {
	s.batchMu.Lock()
	defer s.batchMu.Unlock()

	// Add to batch
	s.resultsBatch = append(s.resultsBatch, result)

	// Check if we should flush
	if len(s.resultsBatch) >= s.batchSize || time.Since(s.lastFlush) > s.flushInterval {
		return s.flushBatchLocked(ctx)
	}

	return nil
}

// StoreTestResults stores multiple test results
func (s *ClickHouseStorage) StoreTestResults(ctx context.Context, results []*models.TestResult) error {
	s.batchMu.Lock()
	defer s.batchMu.Unlock()

	// Add all to batch
	s.resultsBatch = append(s.resultsBatch, results...)

	// Always flush to ensure data is persisted
	// This is called after each batch from the daemon, so we want to persist immediately
	return s.flushBatchLocked(ctx)
}

// StoreBatchTestResults stores multiple test results as a batch (for per-hostname testing)
func (s *ClickHouseStorage) StoreBatchTestResults(ctx context.Context, results []*models.TestResult) error {
	// For batch inserts, ensure legacy compatibility
	for _, result := range results {
		if result.HostnameIndex == 0 && !result.IsAggregated && result.TestedHostname == "" {
			// Mark as legacy if not explicitly set
			result.HostnameIndex = -1
			result.IsAggregated = true
		}
	}

	// Use existing batch storage mechanism
	return s.StoreTestResults(ctx, results)
}

// flushBatchLocked flushes the current batch to ClickHouse.
// The caller must hold batchMu.
func (s *ClickHouseStorage) flushBatchLocked(ctx context.Context) error {
	if len(s.resultsBatch) == 0 {
		return nil
	}

	batch, err := s.conn.PrepareBatch(ctx, `INSERT INTO node_test_results (
		test_time, test_date, zone, net, node, address,
		hostname, resolved_ipv4, resolved_ipv6, dns_error,
		country, country_code, city, region, latitude, longitude, isp, org, asn,
		binkp_tested, binkp_success, binkp_response_ms,
		binkp_system_name, binkp_sysop, binkp_location, binkp_version,
		binkp_addresses, binkp_capabilities, binkp_error,
		ifcico_tested, ifcico_success, ifcico_response_ms,
		ifcico_mailer_info, ifcico_system_name, ifcico_addresses,
		ifcico_response_type, ifcico_error,
		telnet_tested, telnet_success, telnet_response_ms, telnet_error,
		telnet_mailer_info, telnet_system_name, telnet_addresses, telnet_banner,
		ftp_tested, ftp_success, ftp_response_ms, ftp_error,
		vmodem_tested, vmodem_success, vmodem_response_ms, vmodem_error,
		vmodem_variant, vmodem_conformant, vmodem_software, vmodem_system_name,
		vmodem_sysop, vmodem_location, vmodem_addresses,
		vmodem_detail, vmodem_call_outcome, vmodem_banner,
		is_operational, has_connectivity_issues, address_validated,
		ipv4_skipped,
		binkp_ipv4_tested, binkp_ipv4_success, binkp_ipv4_response_ms, binkp_ipv4_address, binkp_ipv4_error,
		binkp_ipv6_tested, binkp_ipv6_success, binkp_ipv6_response_ms, binkp_ipv6_address, binkp_ipv6_error,
		ifcico_ipv4_tested, ifcico_ipv4_success, ifcico_ipv4_response_ms, ifcico_ipv4_address, ifcico_ipv4_error,
		ifcico_ipv6_tested, ifcico_ipv6_success, ifcico_ipv6_response_ms, ifcico_ipv6_address, ifcico_ipv6_error,
		telnet_ipv4_tested, telnet_ipv4_success, telnet_ipv4_response_ms, telnet_ipv4_address, telnet_ipv4_error,
		telnet_ipv6_tested, telnet_ipv6_success, telnet_ipv6_response_ms, telnet_ipv6_address, telnet_ipv6_error,
		ftp_ipv4_tested, ftp_ipv4_success, ftp_ipv4_response_ms, ftp_ipv4_address, ftp_ipv4_error,
		ftp_ipv6_tested, ftp_ipv6_success, ftp_ipv6_response_ms, ftp_ipv6_address, ftp_ipv6_error,
		vmodem_ipv4_tested, vmodem_ipv4_success, vmodem_ipv4_response_ms, vmodem_ipv4_address, vmodem_ipv4_error,
		vmodem_ipv6_tested, vmodem_ipv6_success, vmodem_ipv6_response_ms, vmodem_ipv6_address, vmodem_ipv6_error,
		tested_hostname, hostname_index, is_aggregated, total_hostnames, hostnames_tested, hostnames_operational,
		binkp_ipv4_addresses, binkp_ipv6_addresses, ifcico_ipv4_addresses, ifcico_ipv6_addresses,
		address_validated_ipv4, address_validated_ipv6,
		ftp_anon_success,
		domain, derived_from_address,
		dns_error_kind, dns_fallback_attempted, dns_fallback_ipv4, dns_fallback_ipv6,
		dns_fallback_source, dns_fallback_age_hours, dns_fallback_success,
		dns_fallback_protocols, dns_fallback_address_validated, dns_fallback_error
	)`)
	if err != nil {
		return fmt.Errorf("failed to prepare batch: %w", err)
	}

	for _, r := range s.resultsBatch {
		err := batch.Append(s.resultToValues(r)...)
		if err != nil {
			return fmt.Errorf("failed to append to batch: %w", err)
		}
	}

	if err := batch.Send(); err != nil {
		return fmt.Errorf("failed to send batch: %w", err)
	}

	// Clear batch
	s.resultsBatch = s.resultsBatch[:0]
	s.lastFlush = time.Now()

	return nil
}

// GetLatestTestResults retrieves the most recent test results
func (s *ClickHouseStorage) GetLatestTestResults(ctx context.Context, limit int) ([]*models.TestResult, error) {
	query := `
		SELECT
			test_time, test_date,
			zone, net, node, address,
			hostname, resolved_ipv4, resolved_ipv6, dns_error,
			country, country_code, city, region,
			latitude, longitude, isp, org, asn,
			binkp_tested, binkp_success, binkp_response_ms,
			binkp_system_name, binkp_sysop, binkp_location,
			binkp_version, binkp_addresses, binkp_capabilities, binkp_error,
			ifcico_tested, ifcico_success, ifcico_response_ms,
			ifcico_mailer_info, ifcico_system_name, ifcico_addresses,
			ifcico_response_type, ifcico_error,
			telnet_tested, telnet_success, telnet_response_ms, telnet_error,
		telnet_mailer_info, telnet_system_name, telnet_addresses, telnet_banner,
			ftp_tested, ftp_success, ftp_response_ms, ftp_error,
			vmodem_tested, vmodem_success, vmodem_response_ms, vmodem_error,
			vmodem_variant, vmodem_conformant, vmodem_software, vmodem_system_name,
			vmodem_sysop, vmodem_location, vmodem_addresses,
			vmodem_detail, vmodem_call_outcome, vmodem_banner,
			is_operational, has_connectivity_issues, address_validated
		FROM node_test_results
		ORDER BY test_time DESC
		LIMIT ?
	`

	rows, err := s.conn.Query(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to query latest test results: %w", err)
	}
	defer rows.Close()

	var results []*models.TestResult
	for rows.Next() {
		r := &models.TestResult{}
		var testDate time.Time
		var zone, net, node uint16 // ClickHouse uses UInt16 for these columns
		var dnsError, binkpError, ifcicoError, telnetError, ftpError, vmodemError string
		var binkpTested, binkpSuccess, ifcicoTested, ifcicoSuccess bool
		var telnetTested, telnetSuccess, ftpTested, ftpSuccess bool
		var telnetMailerInfo, telnetSystemName, telnetBanner string
		var telnetAddresses []string
		var vmodemTested, vmodemSuccess bool
		var vmodemConformant bool
		var vmodemVariant, vmodemSoftware, vmodemSystemName string
		var vmodemSysop, vmodemLocation string
		var vmodemAddresses []string
		var vmodemDetail, vmodemCallOutcome, vmodemBanner string
		var binkpResponseMs, ifcicoResponseMs, telnetResponseMs uint32
		var ftpResponseMs, vmodemResponseMs uint32
		var binkpSystemName, binkpSysop, binkpLocation, binkpVersion string
		var binkpAddresses, binkpCapabilities []string
		var ifcicoMailerInfo, ifcicoSystemName, ifcicoResponseType string
		var ifcicoAddresses []string

		err := rows.Scan(
			&r.TestTime, &testDate,
			&zone, &net, &node, &r.Address,
			&r.Hostname, &r.ResolvedIPv4, &r.ResolvedIPv6, &dnsError,
			&r.Country, &r.CountryCode, &r.City, &r.Region,
			&r.Latitude, &r.Longitude, &r.ISP, &r.Org, &r.ASN,
			&binkpTested, &binkpSuccess, &binkpResponseMs,
			&binkpSystemName, &binkpSysop, &binkpLocation,
			&binkpVersion, &binkpAddresses, &binkpCapabilities, &binkpError,
			&ifcicoTested, &ifcicoSuccess, &ifcicoResponseMs,
			&ifcicoMailerInfo, &ifcicoSystemName, &ifcicoAddresses,
			&ifcicoResponseType, &ifcicoError,
			&telnetTested, &telnetSuccess, &telnetResponseMs, &telnetError,
			&telnetMailerInfo, &telnetSystemName, &telnetAddresses, &telnetBanner,
			&ftpTested, &ftpSuccess, &ftpResponseMs, &ftpError,
			&vmodemTested, &vmodemSuccess, &vmodemResponseMs, &vmodemError,
			&vmodemVariant, &vmodemConformant, &vmodemSoftware, &vmodemSystemName,
			&vmodemSysop, &vmodemLocation, &vmodemAddresses,
			&vmodemDetail, &vmodemCallOutcome, &vmodemBanner,
			&r.IsOperational, &r.HasConnectivityIssues, &r.AddressValidated,
		)
		if err != nil {
			// Log error but continue to process remaining rows
			fmt.Printf("Warning: failed to scan row in GetLatestTestResults: %v\n", err)
			continue
		}

		// Convert UInt16 to int
		r.Zone = int(zone)
		r.Net = int(net)
		r.Node = int(node)
		r.TestDate = testDate
		r.DNSError = dnsError

		// Populate BinkP result if tested
		if binkpTested {
			r.BinkPResult = &models.ProtocolTestResult{
				Tested:     true,
				Success:    binkpSuccess,
				ResponseMs: binkpResponseMs,
				Error:      binkpError,
				Details:    make(map[string]interface{}),
			}
			if binkpSystemName != "" || binkpSysop != "" {
				r.BinkPResult.Details["system_name"] = binkpSystemName
				r.BinkPResult.Details["sysop"] = binkpSysop
				r.BinkPResult.Details["location"] = binkpLocation
				r.BinkPResult.Details["version"] = binkpVersion
				r.BinkPResult.Details["addresses"] = binkpAddresses
				r.BinkPResult.Details["capabilities"] = binkpCapabilities
			}
		}

		// Populate IFCICO result if tested
		if ifcicoTested {
			r.IfcicoResult = &models.ProtocolTestResult{
				Tested:     true,
				Success:    ifcicoSuccess,
				ResponseMs: ifcicoResponseMs,
				Error:      ifcicoError,
				Details:    make(map[string]interface{}),
			}
			if ifcicoSystemName != "" || ifcicoMailerInfo != "" {
				r.IfcicoResult.Details["system_name"] = ifcicoSystemName
				r.IfcicoResult.Details["mailer_info"] = ifcicoMailerInfo
				r.IfcicoResult.Details["addresses"] = ifcicoAddresses
				r.IfcicoResult.Details["response_type"] = ifcicoResponseType
			}
		}

		// Populate Telnet result if tested
		if telnetTested {
			r.TelnetResult = &models.ProtocolTestResult{
				Tested:     true,
				Success:    telnetSuccess,
				ResponseMs: telnetResponseMs,
				Error:      telnetError,
				Details:    make(map[string]interface{}),
			}
			// Flat detail values, mirroring binkp/ifcico read-back.
			if telnetMailerInfo != "" {
				r.TelnetResult.Details["mailer_info"] = telnetMailerInfo
			}
			if telnetSystemName != "" {
				r.TelnetResult.Details["system_name"] = telnetSystemName
			}
			if len(telnetAddresses) > 0 {
				r.TelnetResult.Details["addresses"] = telnetAddresses
			}
			if telnetBanner != "" {
				r.TelnetResult.Details["banner"] = telnetBanner
			}
		}

		// Populate FTP result if tested
		if ftpTested {
			r.FTPResult = &models.ProtocolTestResult{
				Tested:     true,
				Success:    ftpSuccess,
				ResponseMs: ftpResponseMs,
				Error:      ftpError,
				Details:    make(map[string]interface{}),
			}
		}

		// Populate VModem result if tested
		if vmodemTested {
			r.VModemResult = &models.ProtocolTestResult{
				Tested:     true,
				Success:    vmodemSuccess,
				ResponseMs: vmodemResponseMs,
				Error:      vmodemError,
				Details:    make(map[string]interface{}),
			}
			// Flat detail values, mirroring binkp/ifcico read-back.
			if vmodemVariant != "" {
				r.VModemResult.Details["variant"] = vmodemVariant
			}
			r.VModemResult.Details["conformant"] = vmodemConformant
			if vmodemSoftware != "" {
				r.VModemResult.Details["software"] = vmodemSoftware
			}
			if vmodemSystemName != "" {
				r.VModemResult.Details["system_name"] = vmodemSystemName
			}
			if len(vmodemAddresses) > 0 {
				r.VModemResult.Details["addresses"] = vmodemAddresses
			}
			if vmodemSysop != "" {
				r.VModemResult.Details["sysop"] = vmodemSysop
			}
			if vmodemLocation != "" {
				r.VModemResult.Details["location"] = vmodemLocation
			}
			if vmodemDetail != "" {
				r.VModemResult.Details["detail"] = vmodemDetail
			}
			if vmodemCallOutcome != "" {
				r.VModemResult.Details["call_outcome"] = vmodemCallOutcome
			}
			if vmodemBanner != "" {
				r.VModemResult.Details["banner"] = vmodemBanner
			}
		}

		results = append(results, r)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating test results: %w", err)
	}

	return results, nil
}

// GetNodeTestHistory retrieves test history for a specific node.
// An empty domain matches all networks.
func (s *ClickHouseStorage) GetNodeTestHistory(ctx context.Context, zone, net, node int, domain string, limit int) ([]*models.TestResult, error) {
	// Debug logging disabled for performance
	// fmt.Printf("DEBUG GetNodeTestHistory: Querying history for %d:%d/%d (limit=%d)\n", zone, net, node, limit)

	query := `
		SELECT
			test_time, test_date,
			zone, net, node, address,
			hostname, resolved_ipv4, resolved_ipv6, dns_error,
			country, country_code, city, region,
			latitude, longitude, isp, org, asn,
			binkp_tested, binkp_success, binkp_response_ms,
			binkp_system_name, binkp_sysop, binkp_location,
			binkp_version, binkp_addresses, binkp_capabilities, binkp_error,
			ifcico_tested, ifcico_success, ifcico_response_ms,
			ifcico_mailer_info, ifcico_system_name, ifcico_addresses,
			ifcico_response_type, ifcico_error,
			telnet_tested, telnet_success, telnet_response_ms, telnet_error,
		telnet_mailer_info, telnet_system_name, telnet_addresses, telnet_banner,
			ftp_tested, ftp_success, ftp_response_ms, ftp_error,
			vmodem_tested, vmodem_success, vmodem_response_ms, vmodem_error,
			vmodem_variant, vmodem_conformant, vmodem_software, vmodem_system_name,
			vmodem_sysop, vmodem_location, vmodem_addresses,
			vmodem_detail, vmodem_call_outcome, vmodem_banner,
			is_operational, has_connectivity_issues, address_validated,
			tested_hostname, hostname_index, is_aggregated,
			total_hostnames, hostnames_tested, hostnames_operational
		FROM node_test_results
		WHERE zone = ? AND net = ? AND node = ? AND (? = '' OR domain = ?)
		AND NOT modem_tested -- PSTN dial results are not IP tests: see storage.ipTestsOnly
		ORDER BY test_time DESC, hostname_index`

	if limit > 0 {
		query += fmt.Sprintf(" LIMIT %d", limit)
	}

	rows, err := s.conn.Query(ctx, query, zone, net, node, domain, domain)
	if err != nil {
		// Log the error for debugging
		fmt.Printf("DEBUG GetNodeTestHistory ERROR: Failed to query history for %d:%d/%d - %v\n", zone, net, node, err)
		// Return empty result if no history found (not an error for scheduler)
		return []*models.TestResult{}, nil
	}
	defer rows.Close()

	var results []*models.TestResult
	for rows.Next() {
		r := &models.TestResult{}
		var testDate time.Time
		var zone, net, node uint16 // ClickHouse uses UInt16 for these columns
		var dnsError, binkpError, ifcicoError, telnetError, ftpError, vmodemError string
		var binkpTested, binkpSuccess, ifcicoTested, ifcicoSuccess bool
		var telnetTested, telnetSuccess, ftpTested, ftpSuccess bool
		var telnetMailerInfo, telnetSystemName, telnetBanner string
		var telnetAddresses []string
		var vmodemTested, vmodemSuccess bool
		var vmodemConformant bool
		var vmodemVariant, vmodemSoftware, vmodemSystemName string
		var vmodemSysop, vmodemLocation string
		var vmodemAddresses []string
		var vmodemDetail, vmodemCallOutcome, vmodemBanner string
		var binkpResponseMs, ifcicoResponseMs, telnetResponseMs uint32
		var ftpResponseMs, vmodemResponseMs uint32
		var binkpSystemName, binkpSysop, binkpLocation, binkpVersion string
		var binkpAddresses, binkpCapabilities []string
		var ifcicoMailerInfo, ifcicoSystemName, ifcicoResponseType string
		var ifcicoAddresses []string

		err := rows.Scan(
			&r.TestTime, &testDate,
			&zone, &net, &node, &r.Address,
			&r.Hostname, &r.ResolvedIPv4, &r.ResolvedIPv6, &dnsError,
			&r.Country, &r.CountryCode, &r.City, &r.Region,
			&r.Latitude, &r.Longitude, &r.ISP, &r.Org, &r.ASN,
			&binkpTested, &binkpSuccess, &binkpResponseMs,
			&binkpSystemName, &binkpSysop, &binkpLocation,
			&binkpVersion, &binkpAddresses, &binkpCapabilities, &binkpError,
			&ifcicoTested, &ifcicoSuccess, &ifcicoResponseMs,
			&ifcicoMailerInfo, &ifcicoSystemName, &ifcicoAddresses,
			&ifcicoResponseType, &ifcicoError,
			&telnetTested, &telnetSuccess, &telnetResponseMs, &telnetError,
			&telnetMailerInfo, &telnetSystemName, &telnetAddresses, &telnetBanner,
			&ftpTested, &ftpSuccess, &ftpResponseMs, &ftpError,
			&vmodemTested, &vmodemSuccess, &vmodemResponseMs, &vmodemError,
			&vmodemVariant, &vmodemConformant, &vmodemSoftware, &vmodemSystemName,
			&vmodemSysop, &vmodemLocation, &vmodemAddresses,
			&vmodemDetail, &vmodemCallOutcome, &vmodemBanner,
			&r.IsOperational, &r.HasConnectivityIssues, &r.AddressValidated,
			&r.TestedHostname, &r.HostnameIndex, &r.IsAggregated,
			&r.TotalHostnames, &r.HostnamesTested, &r.HostnamesOperational,
		)
		if err != nil {
			// Log error but continue
			continue
		}

		// Convert UInt16 to int
		r.Zone = int(zone)
		r.Net = int(net)
		r.Node = int(node)
		r.TestDate = testDate
		r.DNSError = dnsError

		// Populate BinkP result if tested
		if binkpTested {
			r.BinkPResult = &models.ProtocolTestResult{
				Tested:     true,
				Success:    binkpSuccess,
				ResponseMs: binkpResponseMs,
				Error:      binkpError,
				Details:    make(map[string]interface{}),
			}
			if binkpSystemName != "" {
				r.BinkPResult.Details["system_name"] = binkpSystemName
				r.BinkPResult.Details["sysop"] = binkpSysop
				r.BinkPResult.Details["location"] = binkpLocation
				r.BinkPResult.Details["version"] = binkpVersion
				r.BinkPResult.Details["addresses"] = binkpAddresses
				r.BinkPResult.Details["capabilities"] = binkpCapabilities
			}
		}

		// Populate IFCICO result if tested
		if ifcicoTested {
			r.IfcicoResult = &models.ProtocolTestResult{
				Tested:     true,
				Success:    ifcicoSuccess,
				ResponseMs: ifcicoResponseMs,
				Error:      ifcicoError,
				Details:    make(map[string]interface{}),
			}
			if ifcicoSystemName != "" || ifcicoMailerInfo != "" {
				r.IfcicoResult.Details["system_name"] = ifcicoSystemName
				r.IfcicoResult.Details["mailer_info"] = ifcicoMailerInfo
				r.IfcicoResult.Details["addresses"] = ifcicoAddresses
				r.IfcicoResult.Details["response_type"] = ifcicoResponseType
			}
		}

		// Populate Telnet result if tested
		if telnetTested {
			r.TelnetResult = &models.ProtocolTestResult{
				Tested:     true,
				Success:    telnetSuccess,
				ResponseMs: telnetResponseMs,
				Error:      telnetError,
				Details:    make(map[string]interface{}),
			}
			// Flat detail values, mirroring binkp/ifcico read-back.
			if telnetMailerInfo != "" {
				r.TelnetResult.Details["mailer_info"] = telnetMailerInfo
			}
			if telnetSystemName != "" {
				r.TelnetResult.Details["system_name"] = telnetSystemName
			}
			if len(telnetAddresses) > 0 {
				r.TelnetResult.Details["addresses"] = telnetAddresses
			}
			if telnetBanner != "" {
				r.TelnetResult.Details["banner"] = telnetBanner
			}
		}

		// Populate FTP result if tested
		if ftpTested {
			r.FTPResult = &models.ProtocolTestResult{
				Tested:     true,
				Success:    ftpSuccess,
				ResponseMs: ftpResponseMs,
				Error:      ftpError,
				Details:    make(map[string]interface{}),
			}
		}

		// Populate VModem result if tested
		if vmodemTested {
			r.VModemResult = &models.ProtocolTestResult{
				Tested:     true,
				Success:    vmodemSuccess,
				ResponseMs: vmodemResponseMs,
				Error:      vmodemError,
				Details:    make(map[string]interface{}),
			}
			// Flat detail values, mirroring binkp/ifcico read-back.
			if vmodemVariant != "" {
				r.VModemResult.Details["variant"] = vmodemVariant
			}
			r.VModemResult.Details["conformant"] = vmodemConformant
			if vmodemSoftware != "" {
				r.VModemResult.Details["software"] = vmodemSoftware
			}
			if vmodemSystemName != "" {
				r.VModemResult.Details["system_name"] = vmodemSystemName
			}
			if len(vmodemAddresses) > 0 {
				r.VModemResult.Details["addresses"] = vmodemAddresses
			}
			if vmodemSysop != "" {
				r.VModemResult.Details["sysop"] = vmodemSysop
			}
			if vmodemLocation != "" {
				r.VModemResult.Details["location"] = vmodemLocation
			}
			if vmodemDetail != "" {
				r.VModemResult.Details["detail"] = vmodemDetail
			}
			if vmodemCallOutcome != "" {
				r.VModemResult.Details["call_outcome"] = vmodemCallOutcome
			}
			if vmodemBanner != "" {
				r.VModemResult.Details["banner"] = vmodemBanner
			}
		}

		results = append(results, r)
	}

	if err := rows.Err(); err != nil {
		// Return what we got so far
		return results, nil
	}

	// Debug logging disabled for performance
	// fmt.Printf("DEBUG GetNodeTestHistory: Found %d results for %d:%d/%d\n", len(results), zone, net, node)

	return results, nil
}

// GetRecentAnnouncedAKAs returns, for each node identity with a recent
// successful direct test, the union of addresses announced during BinkP and
// IFCICO handshakes. Used to seed the AKA equivalence index at daemon startup.
func (s *ClickHouseStorage) GetRecentAnnouncedAKAs(ctx context.Context, days int) ([]models.AnnouncedAKARecord, error) {
	query := `
		SELECT
			zone, net, node, domain,
			arrayDistinct(arrayFlatten(groupArray(arrayConcat(
				binkp_addresses, ifcico_addresses,
				binkp_ipv4_addresses, binkp_ipv6_addresses,
				ifcico_ipv4_addresses, ifcico_ipv6_addresses)))) AS announced
		FROM node_test_results
		WHERE test_time >= now() - INTERVAL ? DAY
			AND derived_from_address = ''
			AND is_operational = true
			AND (length(binkp_addresses) > 0 OR length(ifcico_addresses) > 0
				OR length(binkp_ipv4_addresses) > 0 OR length(binkp_ipv6_addresses) > 0
				OR length(ifcico_ipv4_addresses) > 0 OR length(ifcico_ipv6_addresses) > 0)
		GROUP BY zone, net, node, domain
	`

	rows, err := s.conn.Query(ctx, query, days)
	if err != nil {
		return nil, fmt.Errorf("failed to query recent announced AKAs: %w", err)
	}
	defer rows.Close()

	var records []models.AnnouncedAKARecord
	for rows.Next() {
		var rec models.AnnouncedAKARecord
		var zone, net, node uint16
		if err := rows.Scan(&zone, &net, &node, &rec.Domain, &rec.Announced); err != nil {
			return nil, fmt.Errorf("failed to scan announced AKA row: %w", err)
		}
		rec.Zone = int(zone)
		rec.Net = int(net)
		rec.Node = int(node)
		records = append(records, rec)
	}
	return records, rows.Err()
}

// resultToValues converts TestResult to values for batch insert
func (s *ClickHouseStorage) resultToValues(r *models.TestResult) []interface{} {
	domain := r.Domain
	if domain == "" {
		domain = models.DefaultDomain
	}

	// Extract protocol test details
	var binkpTested, binkpSuccess bool
	var binkpResponseMs uint32
	var binkpSystemName, binkpSysop, binkpLocation, binkpVersion, binkpError string
	var binkpAddresses, binkpCapabilities []string

	if r.BinkPResult != nil {
		binkpTested = r.BinkPResult.Tested
		binkpSuccess = r.BinkPResult.Success
		binkpResponseMs = r.BinkPResult.ResponseMs
		binkpError = r.BinkPResult.Error

		// Extract details from map
		// First try to get from IPv6 or IPv4 structured details
		if details, ok := r.BinkPResult.Details["ipv6"].(*models.BinkPTestDetails); ok {
			binkpSystemName = details.SystemName
			binkpSysop = details.Sysop
			binkpLocation = details.Location
			binkpVersion = details.Version
			binkpAddresses = details.Addresses
			binkpCapabilities = details.Capabilities
		} else if details, ok := r.BinkPResult.Details["ipv4"].(*models.BinkPTestDetails); ok {
			binkpSystemName = details.SystemName
			binkpSysop = details.Sysop
			binkpLocation = details.Location
			binkpVersion = details.Version
			binkpAddresses = details.Addresses
			binkpCapabilities = details.Capabilities
		} else {
			// Fall back to flat string extraction for backward compatibility
			if sysName, ok := r.BinkPResult.Details["system_name"].(string); ok {
				binkpSystemName = sysName
			}
			if sysop, ok := r.BinkPResult.Details["sysop"].(string); ok {
				binkpSysop = sysop
			}
			if loc, ok := r.BinkPResult.Details["location"].(string); ok {
				binkpLocation = loc
			}
			if ver, ok := r.BinkPResult.Details["version"].(string); ok {
				binkpVersion = ver
			}
			if addrs, ok := r.BinkPResult.Details["addresses"].([]string); ok {
				binkpAddresses = addrs
			}
			if caps, ok := r.BinkPResult.Details["capabilities"].([]string); ok {
				binkpCapabilities = caps
			}
		}
	}

	// Similar extraction for other protocols
	var ifcicoTested, ifcicoSuccess bool
	var ifcicoResponseMs uint32
	var ifcicoMailerInfo, ifcicoSystemName, ifcicoResponseType, ifcicoError string
	var ifcicoAddresses []string

	if r.IfcicoResult != nil {
		ifcicoTested = r.IfcicoResult.Tested
		ifcicoSuccess = r.IfcicoResult.Success
		ifcicoResponseMs = r.IfcicoResult.ResponseMs
		ifcicoError = r.IfcicoResult.Error

		// First try to get from IPv6 or IPv4 structured details
		if details, ok := r.IfcicoResult.Details["ipv6"].(*models.IfcicoTestDetails); ok {
			ifcicoMailerInfo = details.MailerInfo
			ifcicoSystemName = details.SystemName
			ifcicoAddresses = details.Addresses
			ifcicoResponseType = details.ResponseType
		} else if details, ok := r.IfcicoResult.Details["ipv4"].(*models.IfcicoTestDetails); ok {
			ifcicoMailerInfo = details.MailerInfo
			ifcicoSystemName = details.SystemName
			ifcicoAddresses = details.Addresses
			ifcicoResponseType = details.ResponseType
		} else {
			// Fall back to flat string extraction for backward compatibility
			if mailer, ok := r.IfcicoResult.Details["mailer_info"].(string); ok {
				ifcicoMailerInfo = mailer
			}
			if sysName, ok := r.IfcicoResult.Details["system_name"].(string); ok {
				ifcicoSystemName = sysName
			}
			if addrs, ok := r.IfcicoResult.Details["addresses"].([]string); ok {
				ifcicoAddresses = addrs
			}
			if respType, ok := r.IfcicoResult.Details["response_type"].(string); ok {
				ifcicoResponseType = respType
			}
		}
	}

	// Default values for other protocols
	var telnetTested, telnetSuccess, ftpTested, ftpSuccess, vmodemTested, vmodemSuccess bool
	var telnetResponseMs, ftpResponseMs, vmodemResponseMs uint32
	var telnetError, ftpError, vmodemError string
	var vmodemConformant bool
	var vmodemVariant, vmodemSoftware, vmodemSystemName string
	var vmodemSysop, vmodemLocation string
	var vmodemAddresses []string
	var vmodemDetail, vmodemCallOutcome, vmodemBanner string

	var telnetMailerInfo, telnetSystemName, telnetBanner string
	var telnetAddresses []string
	if r.TelnetResult != nil {
		telnetTested = r.TelnetResult.Tested
		telnetSuccess = r.TelnetResult.Success
		telnetResponseMs = r.TelnetResult.ResponseMs
		telnetError = r.TelnetResult.Error
		if d := r.TelnetResult.TelnetDetails(); d != nil {
			telnetMailerInfo = d.MailerInfo
			telnetSystemName = d.SystemName
			telnetAddresses = d.Addresses
			telnetBanner = d.Banner
		}
	}

	if r.FTPResult != nil {
		ftpTested = r.FTPResult.Tested
		ftpSuccess = r.FTPResult.Success
		ftpResponseMs = r.FTPResult.ResponseMs
		ftpError = r.FTPResult.Error
	}

	if r.VModemResult != nil {
		vmodemTested = r.VModemResult.Tested
		vmodemSuccess = r.VModemResult.Success
		vmodemResponseMs = r.VModemResult.ResponseMs
		vmodemError = r.VModemResult.Error

		// Rich protocol-identification details are stored per IP version
		// (IPv6 preferred, then IPv4), mirroring binkp/ifcico. Details are now
		// recorded for failed probes too, so prefer the family that actually
		// worked and only then fall back to whichever family has a diagnosis —
		// otherwise a failed IPv6 probe would mask a successful IPv4 one.
		if d := r.VModemResult.VModemDetails(); d != nil {
			vmodemVariant, vmodemConformant, vmodemSoftware, vmodemSystemName, vmodemAddresses =
				d.Variant, d.Conformant, d.Software, d.SystemName, d.Addresses
			vmodemSysop, vmodemLocation = d.Sysop, d.Location
			vmodemDetail, vmodemCallOutcome, vmodemBanner = d.Detail, d.CallOutcome, d.Banner
		}
	}

	// Extract IPv4/IPv6 specific results for each protocol
	var binkpIPv4Tested, binkpIPv4Success, binkpIPv6Tested, binkpIPv6Success bool
	var binkpIPv4ResponseMs, binkpIPv6ResponseMs uint32
	var binkpIPv4Address, binkpIPv4Error, binkpIPv6Address, binkpIPv6Error string

	if r.BinkPResult != nil {
		binkpIPv4Tested = r.BinkPResult.IPv4Tested
		binkpIPv4Success = r.BinkPResult.IPv4Success
		binkpIPv4ResponseMs = r.BinkPResult.IPv4ResponseMs
		binkpIPv4Address = r.BinkPResult.IPv4Address
		binkpIPv4Error = r.BinkPResult.IPv4Error

		binkpIPv6Tested = r.BinkPResult.IPv6Tested
		binkpIPv6Success = r.BinkPResult.IPv6Success
		binkpIPv6ResponseMs = r.BinkPResult.IPv6ResponseMs
		binkpIPv6Address = r.BinkPResult.IPv6Address
		binkpIPv6Error = r.BinkPResult.IPv6Error
	}

	var ifcicoIPv4Tested, ifcicoIPv4Success, ifcicoIPv6Tested, ifcicoIPv6Success bool
	var ifcicoIPv4ResponseMs, ifcicoIPv6ResponseMs uint32
	var ifcicoIPv4Address, ifcicoIPv4Error, ifcicoIPv6Address, ifcicoIPv6Error string

	if r.IfcicoResult != nil {
		ifcicoIPv4Tested = r.IfcicoResult.IPv4Tested
		ifcicoIPv4Success = r.IfcicoResult.IPv4Success
		ifcicoIPv4ResponseMs = r.IfcicoResult.IPv4ResponseMs
		ifcicoIPv4Address = r.IfcicoResult.IPv4Address
		ifcicoIPv4Error = r.IfcicoResult.IPv4Error

		ifcicoIPv6Tested = r.IfcicoResult.IPv6Tested
		ifcicoIPv6Success = r.IfcicoResult.IPv6Success
		ifcicoIPv6ResponseMs = r.IfcicoResult.IPv6ResponseMs
		ifcicoIPv6Address = r.IfcicoResult.IPv6Address
		ifcicoIPv6Error = r.IfcicoResult.IPv6Error
	}

	var telnetIPv4Tested, telnetIPv4Success, telnetIPv6Tested, telnetIPv6Success bool
	var telnetIPv4ResponseMs, telnetIPv6ResponseMs uint32
	var telnetIPv4Address, telnetIPv4Error, telnetIPv6Address, telnetIPv6Error string

	if r.TelnetResult != nil {
		telnetIPv4Tested = r.TelnetResult.IPv4Tested
		telnetIPv4Success = r.TelnetResult.IPv4Success
		telnetIPv4ResponseMs = r.TelnetResult.IPv4ResponseMs
		telnetIPv4Address = r.TelnetResult.IPv4Address
		telnetIPv4Error = r.TelnetResult.IPv4Error

		telnetIPv6Tested = r.TelnetResult.IPv6Tested
		telnetIPv6Success = r.TelnetResult.IPv6Success
		telnetIPv6ResponseMs = r.TelnetResult.IPv6ResponseMs
		telnetIPv6Address = r.TelnetResult.IPv6Address
		telnetIPv6Error = r.TelnetResult.IPv6Error
	}

	var ftpIPv4Tested, ftpIPv4Success, ftpIPv6Tested, ftpIPv6Success bool
	var ftpIPv4ResponseMs, ftpIPv6ResponseMs uint32
	var ftpIPv4Address, ftpIPv4Error, ftpIPv6Address, ftpIPv6Error string

	if r.FTPResult != nil {
		ftpIPv4Tested = r.FTPResult.IPv4Tested
		ftpIPv4Success = r.FTPResult.IPv4Success
		ftpIPv4ResponseMs = r.FTPResult.IPv4ResponseMs
		ftpIPv4Address = r.FTPResult.IPv4Address
		ftpIPv4Error = r.FTPResult.IPv4Error

		ftpIPv6Tested = r.FTPResult.IPv6Tested
		ftpIPv6Success = r.FTPResult.IPv6Success
		ftpIPv6ResponseMs = r.FTPResult.IPv6ResponseMs
		ftpIPv6Address = r.FTPResult.IPv6Address
		ftpIPv6Error = r.FTPResult.IPv6Error
	}

	var vmodemIPv4Tested, vmodemIPv4Success, vmodemIPv6Tested, vmodemIPv6Success bool
	var vmodemIPv4ResponseMs, vmodemIPv6ResponseMs uint32
	var vmodemIPv4Address, vmodemIPv4Error, vmodemIPv6Address, vmodemIPv6Error string

	if r.VModemResult != nil {
		vmodemIPv4Tested = r.VModemResult.IPv4Tested
		vmodemIPv4Success = r.VModemResult.IPv4Success
		vmodemIPv4ResponseMs = r.VModemResult.IPv4ResponseMs
		vmodemIPv4Address = r.VModemResult.IPv4Address
		vmodemIPv4Error = r.VModemResult.IPv4Error

		vmodemIPv6Tested = r.VModemResult.IPv6Tested
		vmodemIPv6Success = r.VModemResult.IPv6Success
		vmodemIPv6ResponseMs = r.VModemResult.IPv6ResponseMs
		vmodemIPv6Address = r.VModemResult.IPv6Address
		vmodemIPv6Error = r.VModemResult.IPv6Error
	}

	// Extract FTP anonymous login result (OR of IPv4/IPv6)
	var ftpAnonSuccess *bool
	if r.FTPResult != nil {
		if v, ok := r.FTPResult.Details["ipv6_anon_login"].(bool); ok {
			ftpAnonSuccess = &v
		}
		if v, ok := r.FTPResult.Details["ipv4_anon_login"].(bool); ok {
			if ftpAnonSuccess == nil || v {
				ftpAnonSuccess = &v
			}
		}
	}

	// Extract per-IP-version announced addresses for IPv4/IPv6 AKA mismatch detection
	var binkpIPv4Addrs, binkpIPv6Addrs []string
	if r.BinkPResult != nil {
		if details, ok := r.BinkPResult.Details["ipv6"].(*models.BinkPTestDetails); ok {
			binkpIPv6Addrs = details.Addresses
		}
		if details, ok := r.BinkPResult.Details["ipv4"].(*models.BinkPTestDetails); ok {
			binkpIPv4Addrs = details.Addresses
		}
	}

	var ifcicoIPv4Addrs, ifcicoIPv6Addrs []string
	if r.IfcicoResult != nil {
		if details, ok := r.IfcicoResult.Details["ipv6"].(*models.IfcicoTestDetails); ok {
			ifcicoIPv6Addrs = details.Addresses
		}
		if details, ok := r.IfcicoResult.Details["ipv4"].(*models.IfcicoTestDetails); ok {
			ifcicoIPv4Addrs = details.Addresses
		}
	}

	// Handle legacy compatibility: set defaults if hostname_index not set
	testedHostname := r.TestedHostname
	if testedHostname == "" {
		testedHostname = r.Hostname
	}

	// DNS fallback probe. Arrays must be non-nil: the ClickHouse driver rejects
	// a nil slice for Array(String), the same trap the email-domain-check writer
	// hit.
	fbAttempted := r.DNSFallback != nil
	fbIPv4, fbIPv6, fbProtocols := []string{}, []string{}, []string{}
	var fbSource, fbError string
	var fbAgeHours uint32
	var fbSuccess, fbValidated bool
	if r.DNSFallback != nil {
		fb := r.DNSFallback
		if len(fb.IPv4) > 0 {
			fbIPv4 = fb.IPv4
		}
		if len(fb.IPv6) > 0 {
			fbIPv6 = fb.IPv6
		}
		if len(fb.Protocols) > 0 {
			fbProtocols = fb.Protocols
		}
		fbSource, fbError = fb.Source, fb.Error
		fbAgeHours, fbSuccess, fbValidated = fb.AgeHours, fb.Success, fb.AddressValidated
	}

	return []interface{}{
		// First 52 fields (original)
		r.TestTime, r.TestDate, r.Zone, r.Net, r.Node, r.Address,
		r.Hostname, r.ResolvedIPv4, r.ResolvedIPv6, r.DNSError,
		r.Country, r.CountryCode, r.City, r.Region, r.Latitude, r.Longitude, r.ISP, r.Org, r.ASN,
		binkpTested, binkpSuccess, binkpResponseMs, binkpSystemName,
		binkpSysop, binkpLocation, binkpVersion, binkpAddresses,
		binkpCapabilities, binkpError,
		ifcicoTested, ifcicoSuccess, ifcicoResponseMs, ifcicoMailerInfo,
		ifcicoSystemName, ifcicoAddresses, ifcicoResponseType, ifcicoError,
		telnetTested, telnetSuccess, telnetResponseMs, telnetError,
		telnetMailerInfo, telnetSystemName, telnetAddresses, telnetBanner,
		ftpTested, ftpSuccess, ftpResponseMs, ftpError,
		vmodemTested, vmodemSuccess, vmodemResponseMs, vmodemError,
		vmodemVariant, vmodemConformant, vmodemSoftware, vmodemSystemName,
		vmodemSysop, vmodemLocation, vmodemAddresses,
		vmodemDetail, vmodemCallOutcome, vmodemBanner,
		r.IsOperational, r.HasConnectivityIssues, r.AddressValidated,
		// INO4 flag (FTS-5001 rev 5+, FRL-1038)
		r.IPv4Skipped,
		// IPv4/IPv6 specific fields (54-83)
		binkpIPv4Tested, binkpIPv4Success, binkpIPv4ResponseMs, binkpIPv4Address, binkpIPv4Error,
		binkpIPv6Tested, binkpIPv6Success, binkpIPv6ResponseMs, binkpIPv6Address, binkpIPv6Error,
		ifcicoIPv4Tested, ifcicoIPv4Success, ifcicoIPv4ResponseMs, ifcicoIPv4Address, ifcicoIPv4Error,
		ifcicoIPv6Tested, ifcicoIPv6Success, ifcicoIPv6ResponseMs, ifcicoIPv6Address, ifcicoIPv6Error,
		telnetIPv4Tested, telnetIPv4Success, telnetIPv4ResponseMs, telnetIPv4Address, telnetIPv4Error,
		telnetIPv6Tested, telnetIPv6Success, telnetIPv6ResponseMs, telnetIPv6Address, telnetIPv6Error,
		ftpIPv4Tested, ftpIPv4Success, ftpIPv4ResponseMs, ftpIPv4Address, ftpIPv4Error,
		ftpIPv6Tested, ftpIPv6Success, ftpIPv6ResponseMs, ftpIPv6Address, ftpIPv6Error,
		vmodemIPv4Tested, vmodemIPv4Success, vmodemIPv4ResponseMs, vmodemIPv4Address, vmodemIPv4Error,
		vmodemIPv6Tested, vmodemIPv6Success, vmodemIPv6ResponseMs, vmodemIPv6Address, vmodemIPv6Error,
		// New per-hostname testing fields (85-90)
		testedHostname, r.HostnameIndex, r.IsAggregated,
		r.TotalHostnames, r.HostnamesTested, r.HostnamesOperational,
		// Per-IP-version AKA addresses and validation flags
		binkpIPv4Addrs, binkpIPv6Addrs, ifcicoIPv4Addrs, ifcicoIPv6Addrs,
		r.AddressValidatedIPv4, r.AddressValidatedIPv6,
		// FTP anonymous login result
		ftpAnonSuccess,
		// Multi-network identity and AKA-derivation provenance
		domain, r.DerivedFromAddress,
		// DNS failure detail and fallback probe
		r.DNSErrorKind, fbAttempted, fbIPv4, fbIPv6,
		fbSource, fbAgeHours, fbSuccess, fbProtocols, fbValidated, fbError,
	}
}

// GetLastKnownIPs returns the most recent addresses a hostname resolved to.
//
// Scoped to (zone, net, node, domain, hostname). The hostname matters because a
// node with several names has a separate address history per name, and probing
// name A's failure with name B's address would measure the wrong thing. The
// domain matters because zone numbers are reused across FTN networks, so
// 21:1/100@fsxnet and 21:1/100@fidonet are different nodes that would otherwise
// share a history - the same reason models.Node.Key() carries the domain while
// Address() deliberately does not.
//
// zone/net/node are passed rather than the formatted address so the query can
// use the table's ORDER BY (test_date, zone, net, node); the test_date bound
// derived from maxAge lets ClickHouse prune whole monthly partitions, which
// matters because this runs synchronously in the test cycle for every node
// whose DNS just failed.
func (s *ClickHouseStorage) GetLastKnownIPs(ctx context.Context, zone, net, node int, domain, hostname string, maxAge time.Duration) (*LastKnownIPs, error) {
	if hostname == "" {
		return nil, nil
	}
	if maxAge <= 0 {
		maxAge = 30 * 24 * time.Hour
	}
	if domain == "" {
		domain = models.DefaultDomain
	}

	since := time.Now().Add(-maxAge)

	query := `
		SELECT resolved_ipv4, resolved_ipv6, test_time
		FROM node_test_results
		WHERE test_date >= ?
		  AND zone = ? AND net = ? AND node = ?
		  AND domain = ?
		  AND hostname = ?
		  AND dns_error = ''
		  AND (length(resolved_ipv4) > 0 OR length(resolved_ipv6) > 0)
		  AND test_time >= ?
		ORDER BY test_time DESC
		LIMIT 1
	`

	var (
		ipv4     []string
		ipv6     []string
		observed time.Time
	)
	row := s.conn.QueryRow(ctx, query, since, zone, net, node, domain, hostname, since)
	if err := row.Scan(&ipv4, &ipv6, &observed); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		// The driver reports an empty result set this way for QueryRow.
		if strings.Contains(err.Error(), "no rows in result set") {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to query last known IPs for %d:%d/%d@%s (%s): %w", zone, net, node, domain, hostname, err)
	}

	if len(ipv4) == 0 && len(ipv6) == 0 {
		return nil, nil
	}

	return &LastKnownIPs{IPv4: ipv4, IPv6: ipv6, ObservedAt: observed}, nil
}
