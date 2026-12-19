// modem-test is a CLI tool for testing modem communication.
// It can test AT commands, dial phone numbers, and perform EMSI handshakes.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/nodelistdb/internal/testing/timeavail"
	"github.com/nodelistdb/internal/version"
	"github.com/xx25/go-emsi"
	"github.com/xx25/go-modem"
)

// CLI flags
var (
	configPath  = flag.String("config", "", "Path to YAML config file")
	phone       = flag.String("phone", "", "Phone number(s) to dial (comma-separated or ranges like 901-910)")
	device      = flag.String("device", "", "Serial device (overrides config)")
	debug       = flag.Bool("debug", false, "Enable debug output (overrides config)")
	csvFile     = flag.String("csv", "", "Output results to CSV file")
	logFile     = flag.String("log", "", "Output log to file (in addition to stderr)")
	interactive = flag.Bool("interactive", false, "Interactive AT command mode")
	batch       = flag.Bool("batch", false, "") // Hidden flag for backward compatibility
	prefix      = flag.String("prefix", "", "Phone prefix to fetch PSTN nodes from API (e.g., \"+7\")")
	cmOnly      = flag.Bool("cm-only", false, "Only test CM (24/7) nodes (prefix mode only)")
	retryCount  = flag.Int("retry", 3, "Number of retries for BUSY/NO ANSWER (default: 3)")
	pauseStr    = flag.String("pause", "", "Pause between calls, retries, and CDR lookups (default: 60s)")
	nodeAddr    = flag.String("node", "", "Single node address to test (format: zone:net/node, e.g., 2:5001/100)")
	allNodes    = flag.Bool("all", false, "Test all PSTN nodes (use with -except to exclude prefixes)")
	exceptPfx   = flag.String("except", "", "Comma-separated prefixes to exclude from -all mode (e.g., \"+7,+1\")")
	forceRetest = flag.Bool("force", false, "Force re-testing of recently successful nodes")
	skipDays    = flag.Int("skip-days", 7, "Skip nodes tested successfully within N days (0 to disable)")
	showVersion = flag.Bool("version", false, "Show version information and exit")
	markDead    = flag.String("mark-dead", "", "Mark a node's PSTN number as dead (format: zone:net/node)")
	unmarkDead  = flag.String("unmark-dead", "", "Unmark a node's PSTN number as dead (format: zone:net/node)")
	deadReason  = flag.String("reason", "", "Reason for -mark-dead / -mark-voice")
	markVoice   = flag.String("mark-voice", "", "Mark a node's PSTN number as a voice line, never to be called (format: zone:net/node)")
	markPhone   = flag.String("mark-phone", "", "Phone number the -mark-voice mark is bound to (default: the node's current number)")
)

func main() {
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: %s [options]\n\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "Modem test tool for FidoNet node connectivity testing.\n\n")
		fmt.Fprintf(os.Stderr, "Test Modes (mutually exclusive):\n")
		fmt.Fprintf(os.Stderr, "  -node      Test a specific FidoNet node by address\n")
		fmt.Fprintf(os.Stderr, "  -phone     Test arbitrary phone number(s)\n")
		fmt.Fprintf(os.Stderr, "  -prefix    Test all nodes matching a phone prefix\n")
		fmt.Fprintf(os.Stderr, "  -all       Test ALL PSTN nodes (with optional exceptions)\n")
		fmt.Fprintf(os.Stderr, "\nOptions:\n")
		flag.PrintDefaults()
		fmt.Fprintf(os.Stderr, "\nExamples:\n")
		fmt.Fprintf(os.Stderr, "  # Test a specific node by address\n")
		fmt.Fprintf(os.Stderr, "  %s -node 2:5001/100\n\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "  # Test a node with phone override\n")
		fmt.Fprintf(os.Stderr, "  %s -node 2:5001/100 -phone 79001234567\n\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "  # Test multiple phones\n")
		fmt.Fprintf(os.Stderr, "  %s -phone 917,918,919\n\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "  # Test phone range (901 through 910)\n")
		fmt.Fprintf(os.Stderr, "  %s -phone 901-910\n\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "  # Test all Russian nodes (prefix +7), CM only\n")
		fmt.Fprintf(os.Stderr, "  %s -prefix +7 -cm-only\n\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "  # Test all nodes EXCEPT Russian and US\n")
		fmt.Fprintf(os.Stderr, "  %s -all -except +7,+1\n\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "  # Interactive AT command mode\n")
		fmt.Fprintf(os.Stderr, "  %s -interactive\n\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "  # Custom pause between calls (default: 60s)\n")
		fmt.Fprintf(os.Stderr, "  %s -prefix +7 -pause 30s\n\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "  # Force re-test all nodes (ignore recent success)\n")
		fmt.Fprintf(os.Stderr, "  %s -prefix +7 -force\n\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "  # Custom skip window (skip nodes tested in last 14 days)\n")
		fmt.Fprintf(os.Stderr, "  %s -prefix +7 -skip-days 14\n\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "  # Mark a node's phone as dead (requires nodelistdb config)\n")
		fmt.Fprintf(os.Stderr, "  %s -mark-dead 2:5001/100 -reason \"number disconnected\"\n\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "  # Mark a node's phone as a voice line: a person answers, never call it\n")
		fmt.Fprintf(os.Stderr, "  # (also adds the number to the local do-not-call list)\n")
		fmt.Fprintf(os.Stderr, "  %s -mark-voice 2:5001/100 -reason \"answered by a person\"\n\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "  # Clear a dead or voice mark on the server (the local do-not-call list is\n")
		fmt.Fprintf(os.Stderr, "  # a plain file and is only ever edited by hand)\n")
		fmt.Fprintf(os.Stderr, "  %s -unmark-dead 2:5001/100\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "\nVoice answers:\n")
		fmt.Fprintf(os.Stderr, "  With modem.failure_report_command set (e.g. ATI11), a failed dial is followed\n")
		fmt.Fprintf(os.Stderr, "  by the modem's last-call report. If it shows that a person answered (see\n")
		fmt.Fprintf(os.Stderr, "  modem.voice_answer_patterns), or the modem returns VOICE, the number is not\n")
		fmt.Fprintf(os.Stderr, "  retried, is appended to test.do_not_call_file (default: do-not-call.txt next\n")
		fmt.Fprintf(os.Stderr, "  to the config file) and is marked as a voice line on the NodelistDB server.\n")
		fmt.Fprintf(os.Stderr, "  Numbers in that file are never dialled, in any mode.\n")
	}

	flag.Parse()

	// Handle version flag
	if *showVersion {
		fmt.Printf("modem-test %s\n", version.GetFullVersionInfo())
		os.Exit(0)
	}

	// Handle mark-dead / mark-voice / unmark-dead (no modem needed, exits immediately)
	if *markDead != "" || *markVoice != "" || *unmarkDead != "" {
		if *markDead != "" && *markVoice != "" {
			fmt.Fprintf(os.Stderr, "ERROR: only one of -mark-dead, -mark-voice can be specified\n")
			os.Exit(1)
		}
		markAddr, kind := *markDead, pstnMarkKindDead
		if *markVoice != "" {
			markAddr, kind = *markVoice, pstnMarkKindVoice
		}
		handlePSTNDeadCommand(markAddr, *unmarkDead, *deadReason, kind, *markPhone, *configPath)
		return
	}

	// Validate mutually exclusive mode flags
	modeCount := 0
	if *interactive {
		modeCount++
	}
	if *nodeAddr != "" {
		modeCount++
	}
	if *phone != "" && *nodeAddr == "" { // phone alone = phone mode; phone with node = override
		modeCount++
	}
	if *prefix != "" {
		modeCount++
	}
	if *allNodes {
		modeCount++
	}
	if modeCount > 1 {
		fmt.Fprintf(os.Stderr, "ERROR: only one of -interactive, -node, -phone, -prefix, -all can be specified\n")
		flag.Usage()
		os.Exit(1)
	}

	// Validate -node with -phone (single phone only for override)
	if *nodeAddr != "" && *phone != "" && strings.Contains(*phone, ",") {
		fmt.Fprintf(os.Stderr, "ERROR: -phone override with -node must be a single number, not a list\n")
		os.Exit(1)
	}

	// Validate -except only with -all
	if *exceptPfx != "" && !*allNodes {
		fmt.Fprintf(os.Stderr, "ERROR: -except can only be used with -all\n")
		os.Exit(1)
	}

	// Load or create config
	var cfg *Config
	var err error
	configFile := "(defaults)"

	if *configPath != "" {
		// Explicit config path specified
		cfg, err = LoadConfig(*configPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: Failed to load config: %v\n", err)
			os.Exit(1)
		}
		configFile = *configPath
	} else if discovered := DiscoverConfigFile(); discovered != "" {
		// Auto-discovered config file
		cfg, err = LoadConfig(discovered)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: Failed to load config %s: %v\n", discovered, err)
			os.Exit(1)
		}
		configFile = discovered
	} else {
		cfg = DefaultConfig()
	}

	// Apply CLI overrides (config-file fields only)
	cfg.ApplyCLIOverrides(*device, *phone, *debug, *csvFile)

	// Set CLI-only test parameters
	cfg.Test.RetryCount = *retryCount
	if *pauseStr != "" {
		pauseDur, err := time.ParseDuration(*pauseStr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: invalid -pause value %q: %v\n", *pauseStr, err)
			os.Exit(1)
		}
		cfg.Test.Pause = Duration(pauseDur)
	}

	// Acquire PID file to prevent multiple instances
	pidPath := cfg.PidFile
	if pidPath == "" {
		pidPath = defaultPidFile
	}
	pidCleanup, err := AcquirePidFile(pidPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
		os.Exit(1)
	}
	defer pidCleanup()

	// Create logger
	log := NewTestLogger(cfg.Logging)

	// Set up log file if specified
	if *logFile != "" {
		f, err := os.OpenFile(*logFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: Failed to open log file: %v\n", err)
			os.Exit(1)
		}
		defer f.Close()
		// Write to both stderr (with colors) and file (without colors)
		log.SetOutput(io.MultiWriter(os.Stderr, NewStripANSIWriter(f)))
		fmt.Fprintf(log.GetOutput(), "Logging to: %s\n", *logFile)
	}

	// Initialize CDR service for VoIP quality metrics (optional)
	cdrService, err := NewCDRService(cfg.CDR)
	if err != nil {
		log.Warn("CDR service unavailable: %v", err)
		cdrService = &CDRService{} // Use disabled service
	} else if cdrService.IsEnabled() {
		log.Info("AudioCodes CDR service enabled for VoIP quality metrics")
		defer cdrService.Close()
	}

	// Initialize Asterisk CDR service for call routing info (optional)
	asteriskCDRService, err := NewAsteriskCDRService(cfg.AsteriskCDR)
	if err != nil {
		log.Warn("Asterisk CDR service unavailable: %v", err)
		asteriskCDRService = &AsteriskCDRService{} // Use disabled service
	} else if asteriskCDRService.IsEnabled() {
		log.Info("Asterisk CDR service enabled for call routing info")
		defer asteriskCDRService.Close()
	}

	// Initialize database/API results writers (all optional). A writer that
	// is disabled by config or failed to initialize is simply absent from the
	// sinks slice; the CSV writer joins it in the batch runners.
	var sinks resultSinks
	if w, err := NewPostgresResultsWriter(cfg.PostgresResults); err != nil {
		log.Warn("PostgreSQL results writer unavailable: %v", err)
	} else if w != nil {
		log.Info("PostgreSQL results writer enabled: table=%s", w.TableName())
		defer w.Close()
		sinks = append(sinks, w)
	}
	if w, err := NewMySQLResultsWriter(cfg.MySQLResults); err != nil {
		log.Warn("MySQL results writer unavailable: %v", err)
	} else if w != nil {
		log.Info("MySQL results writer enabled: table=%s", w.TableName())
		defer w.Close()
		sinks = append(sinks, w)
	}
	if w, err := NewSQLiteResultsWriter(cfg.SQLiteResults); err != nil {
		log.Warn("SQLite results writer unavailable: %v", err)
	} else if w != nil {
		log.Info("SQLite results writer enabled: %s table=%s", cfg.SQLiteResults.Path, w.TableName())
		defer w.Close()
		sinks = append(sinks, w)
	}
	if w, err := NewNodelistDBWriter(cfg.NodelistDB, cfg.EMSI.OurAddress); err != nil {
		log.Warn("NodelistDB results writer unavailable: %v", err)
	} else if w != nil {
		log.Info("NodelistDB results writer enabled: %s", cfg.NodelistDB.URL)
		defer w.Close()
		sinks = append(sinks, w)
	}

	// Variables for node testing modes
	var nodeLookup map[string]*NodeTarget
	var filteredNodes []NodeTarget

	// Determine effective prefix (CLI or config)
	pfx := *prefix
	if pfx == "" {
		pfx = cfg.Test.Prefix
	}

	// Validate -cm-only usage
	if *cmOnly && pfx == "" && !*allNodes {
		fmt.Fprintf(log.GetOutput(), "WARNING: -cm-only has no effect without -prefix or -all\n")
	}

	// Handle different test modes
	if *nodeAddr != "" {
		// Mode 1: Single node test
		if cfg.NodelistDB.URL == "" {
			fmt.Fprintf(log.GetOutput(), "ERROR: nodelistdb.url is required for -node mode\n")
			os.Exit(1)
		}
		zone, net, node, err := ParseNodeAddress(*nodeAddr)
		if err != nil {
			fmt.Fprintf(log.GetOutput(), "ERROR: Invalid node address %q: %v\n", *nodeAddr, err)
			os.Exit(1)
		}
		log.Info("Fetching node %d:%d/%d from %s...", zone, net, node, cfg.NodelistDB.URL)
		target, err := FetchNodeByAddress(cfg.NodelistDB.URL, zone, net, node, 30*time.Second)
		if err != nil {
			fmt.Fprintf(log.GetOutput(), "ERROR: Failed to fetch node: %v\n", err)
			os.Exit(1)
		}
		// Phone override takes precedence
		if *phone != "" {
			target.Phone = *phone
		}
		if target.Phone == "" || target.Phone == "-Unpublished-" {
			fmt.Fprintf(log.GetOutput(), "ERROR: Node %s has no phone number. Use -phone to specify one.\n", *nodeAddr)
			os.Exit(1)
		}
		// Strip leading + from phone for modem dialing
		target.Phone = strings.TrimPrefix(target.Phone, "+")
		filteredNodes = []NodeTarget{*target}
		nodeLookup = BuildNodeLookupByPhone(filteredNodes)
		cfg.Test.Phones = []string{target.Phone}
		*batch = true

	} else if pfx != "" {
		// Mode 3: Prefix test
		if cfg.NodelistDB.URL == "" {
			fmt.Fprintf(log.GetOutput(), "ERROR: nodelistdb.url is required when using -prefix\n")
			os.Exit(1)
		}
		log.Info("Fetching PSTN nodes from %s...", cfg.NodelistDB.URL)
		allNodesList, totalCount, err := FetchPSTNNodesWithCount(cfg.NodelistDB.URL, 30*time.Second, log)
		if err != nil {
			fmt.Fprintf(log.GetOutput(), "ERROR: Failed to fetch PSTN nodes: %v\n", err)
			os.Exit(1)
		}
		log.Info("Fetched %d PSTN nodes total", len(allNodesList))
		if len(allNodesList) < totalCount {
			log.Warn("Result truncated: fetched %d of %d nodes", len(allNodesList), totalCount)
		}
		filtered := FilterByPrefix(allNodesList, pfx)
		log.Info("Filtered to %d nodes matching prefix %q", len(filtered), pfx)
		if *cmOnly {
			filtered = filterCMOnly(filtered, log)
		}
		if len(filtered) == 0 {
			fmt.Fprintf(log.GetOutput(), "ERROR: No PSTN nodes found matching prefix %q\n", pfx)
			os.Exit(1)
		}
		stripPhonePlus(filtered)
		cfg.Test.Phones = UniquePhones(filtered)
		nodeLookup = BuildNodeLookupByPhone(filtered)
		filteredNodes = filtered
		*batch = true

	} else if *allNodes {
		// Mode 4: All nodes with exceptions
		if cfg.NodelistDB.URL == "" {
			fmt.Fprintf(log.GetOutput(), "ERROR: nodelistdb.url is required for -all mode\n")
			os.Exit(1)
		}
		log.Info("Fetching all PSTN nodes from %s...", cfg.NodelistDB.URL)
		allNodesList, totalCount, err := FetchPSTNNodesWithCount(cfg.NodelistDB.URL, 30*time.Second, log)
		if err != nil {
			fmt.Fprintf(log.GetOutput(), "ERROR: Failed to fetch PSTN nodes: %v\n", err)
			os.Exit(1)
		}
		log.Info("Fetched %d PSTN nodes total", len(allNodesList))
		if len(allNodesList) < totalCount {
			log.Warn("Result truncated: fetched %d of %d nodes", len(allNodesList), totalCount)
		}
		filtered := allNodesList
		if *exceptPfx != "" {
			exceptPrefixes := strings.Split(*exceptPfx, ",")
			filtered = FilterExceptPrefixes(filtered, exceptPrefixes)
			log.Info("After excluding prefixes %v: %d nodes", exceptPrefixes, len(filtered))
		}
		if *cmOnly {
			filtered = filterCMOnly(filtered, log)
		}
		if len(filtered) == 0 {
			fmt.Fprintf(log.GetOutput(), "ERROR: No PSTN nodes found after applying filters\n")
			os.Exit(1)
		}
		stripPhonePlus(filtered)
		cfg.Test.Phones = UniquePhones(filtered)
		nodeLookup = BuildNodeLookupByPhone(filtered)
		filteredNodes = filtered
		*batch = true
	}
	// Mode 2: Phone list mode - phones already set from config/CLI

	// A node run dials its nodes only: were the filters below to leave none,
	// GetPhones would fall back to a configured test.phone, which has no hours.
	if len(filteredNodes) > 0 {
		cfg.Test.Phone = ""
	}

	// Clamp -skip-days to valid range
	if *skipDays > 90 {
		*skipDays = 90
	}

	// Skip recently-tested nodes (unless -force or -skip-days 0)
	beforeCount := len(cfg.GetPhones())
	if !*forceRetest && *skipDays > 0 && beforeCount > 0 && cfg.NodelistDB.URL != "" {
		recentPhones, err := FetchRecentSuccessPhones(cfg.NodelistDB.URL, *skipDays, 30*time.Second)
		if err != nil {
			log.Warn("Could not fetch recent test results, testing all nodes: %v", err)
		} else if len(recentPhones) > 0 {
			if len(filteredNodes) > 0 {
				// Modes 1/3/4: filter node list, then rebuild phones and lookup
				var kept []NodeTarget
				for _, n := range filteredNodes {
					if !recentPhones[strings.TrimPrefix(n.Phone, "+")] {
						kept = append(kept, n)
					}
				}
				filteredNodes = kept
				cfg.Test.Phones = UniquePhones(filteredNodes)
				nodeLookup = BuildNodeLookupByPhone(filteredNodes)
			} else {
				// Mode 2: filter phone list directly
				var kept []string
				for _, p := range cfg.GetPhones() {
					if !recentPhones[strings.TrimPrefix(p, "+")] {
						kept = append(kept, p)
					}
				}
				cfg.Test.Phones = kept
			}
			skipped := beforeCount - len(cfg.GetPhones())
			if skipped > 0 {
				log.Info("Skipped %d phone(s) tested successfully in last %d day(s) (use -force to override)", skipped, *skipDays)
			}
			if len(cfg.GetPhones()) == 0 {
				log.Info("All nodes were recently tested, nothing to do")
				return
			}
		}
	}

	// Load the do-not-call list before anything can dial, and drop listed
	// numbers from the run up front. This is only the tidy half: the dial
	// paths check the list again before every attempt, which also covers
	// numbers added while the run is in progress.
	var guard *callGuard
	if *batch || len(cfg.GetPhones()) > 0 {
		dnc, err := LoadDoNotCallList(cfg.DoNotCallPath())
		if err != nil {
			fmt.Fprintf(log.GetOutput(), "ERROR: %v (refusing to dial without it)\n", err)
			os.Exit(1)
		}
		log.Info("Do-not-call list: %s (%d number(s))", dnc.Path(), dnc.Len())
		guard = &callGuard{list: dnc, apiURL: cfg.NodelistDB.URL, apiKey: cfg.NodelistDB.APIKey}

		if len(filteredNodes) > 0 {
			filteredNodes = dropDoNotCallNodes(filteredNodes, guard, log)
			cfg.Test.Phones = UniquePhones(filteredNodes)
			nodeLookup = BuildNodeLookupByPhone(filteredNodes)
		} else {
			cfg.Test.Phones = dropDoNotCallPhones(cfg.GetPhones(), guard, log)
		}
		// GetPhones falls back to the single test.phone when the list is
		// empty; it has been filtered into Phones above (or does not apply
		// to a node run), so it must not come back.
		cfg.Test.Phone = ""
		if len(cfg.GetPhones()) == 0 && !*interactive {
			log.Info("Every number is on the do-not-call list, nothing to do")
			return
		}
	}

	// Update phones after mode handling
	phones := cfg.GetPhones()

	// Initialize operator cache for failover mode (multi-operator scenarios)
	var operatorCache *OperatorCache
	if cfg.HasMultipleOperators() && cfg.Test.OperatorCache.Enabled {
		var err error
		operatorCache, err = NewOperatorCache(cfg.Test.OperatorCache, log)
		if err != nil {
			log.Warn("Operator cache unavailable: %v", err)
			// Continue without cache - failover will still work, just without caching
		} else if operatorCache != nil {
			defer operatorCache.Close()
		}
	}

	// Dialing means an EMSI handshake, which announces our FTN address to the
	// answering mailer. There is deliberately no default (see
	// EMSIConfig.OurAddress): a compiled-in address is a real node, and every
	// call would introduce us as them. Interactive and info modes never
	// handshake, so they still run without one.
	if (*batch || len(phones) > 0) && strings.TrimSpace(cfg.EMSI.OurAddress) == "" {
		fmt.Fprintf(log.GetOutput(), "ERROR: emsi.our_address is required for test runs; set it in the config file (%s)\n", configFile)
		os.Exit(1)
	}

	// Check for multi-modem mode
	if cfg.IsMultiModem() && (*batch || len(phones) > 0) {
		log.Info("Multi-modem mode detected with %d modem(s)", len(cfg.GetModemConfigs()))
		runBatchModeMulti(cfg, log, configFile, cdrService, asteriskCDRService, operatorCache, sinks, guard, nodeLookup, filteredNodes)
		return
	}

	// Single modem mode - create modem configuration
	modemCfg := modem.Config{
		Device:   cfg.Modem.Device,
		BaudRate: cfg.Modem.BaudRate,
		// Explicit: go-modem defaults unset FlowControl to FlowHardware
		// (RTS/CTS), but this rig always ran without flow control — the
		// pre-migration modem code never enabled CTS/RTS.
		FlowControl:      modem.FlowNone,
		InitCommands:     cfg.Modem.InitCommands,
		DialPrefix:       cfg.Modem.DialPrefix,
		HangupMethod:     cfg.Modem.HangupMethod,
		Debug:            cfg.Logging.Debug,
		WireTrace:        cfg.Logging.ShowHex,
		DebugWriter:      log.GetOutput(),
		DialTimeout:      cfg.Modem.DialTimeout.Duration(),
		CarrierTimeout:   cfg.Modem.CarrierTimeout.Duration(),
		ATCommandTimeout: cfg.Modem.ATCommandTimeout.Duration(),
		ReadTimeout:      cfg.Modem.ReadTimeout.Duration(),
		// DTR hangup timing
		DTRHoldTime:      cfg.Modem.DTRHoldTime.Duration(),
		DTRWaitInterval:  cfg.Modem.DTRWaitInterval.Duration(),
		DTRMaxWaitTime:   cfg.Modem.DTRMaxWaitTime.Duration(),
		DTRStabilizeTime: cfg.Modem.DTRStabilizeTime.Duration(),
	}

	// Set line stats command from post-disconnect commands
	if len(cfg.Modem.PostDisconnectCommands) > 0 {
		modemCfg.LineStatsCommand = cfg.Modem.PostDisconnectCommands[0]
	}

	// Create modem
	m, err := modem.New(modemCfg)
	if err != nil {
		fmt.Fprintf(log.GetOutput(), "ERROR: Failed to create modem: %v\n", err)
		os.Exit(1)
	}

	// Setup signal handler for cleanup
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigChan
		fmt.Fprintln(log.GetOutput(), "\nReceived interrupt, cleaning up...")
		if m.InDataMode() {
			fmt.Fprintln(log.GetOutput(), "Hanging up...")
			if err := m.Hangup(); err != nil {
				fmt.Fprintf(log.GetOutput(), "Hangup error: %v\n", err)
			}
		}
		m.Close()
		os.Exit(0)
	}()

	// Open modem
	log.Init("Opening %s...", cfg.Modem.Device)
	if err := m.Open(); err != nil {
		log.Fail("Failed to open modem: %v", err)
		os.Exit(1)
	}
	defer m.Close()

	log.OK("Modem opened and initialized successfully")

	// Route to appropriate mode
	if *interactive {
		runInteractiveMode(m, log)
	} else if *batch || len(phones) > 0 {
		runBatchMode(m, cfg, log, configFile, cdrService, asteriskCDRService, sinks, guard, nodeLookup, filteredNodes)
	} else {
		// Default: show modem info
		runInfoMode(m, log)
	}
}

// filterCMOnly filters nodes to only include CM (24/7) nodes
func filterCMOnly(nodes []NodeTarget, log *TestLogger) []NodeTarget {
	var cmNodes []NodeTarget
	for _, n := range nodes {
		if n.IsCM {
			cmNodes = append(cmNodes, n)
		}
	}
	log.Info("CM-only filter: %d of %d nodes are CM (24/7)", len(cmNodes), len(nodes))
	return cmNodes
}

// stripPhonePlus removes leading + from all phone numbers for modem dialing
func stripPhonePlus(nodes []NodeTarget) {
	for i := range nodes {
		nodes[i].Phone = strings.TrimPrefix(nodes[i].Phone, "+")
	}
}

func runInfoMode(m *modem.Modem, log *TestLogger) {
	out := log.GetOutput()
	fmt.Fprintln(out, "\n--- Modem Info ---")
	info, err := m.GetInfo()
	if err != nil {
		log.Fail("Failed to get modem info: %v", err)
	} else {
		if info.Manufacturer != "" {
			fmt.Fprintf(out, "Manufacturer: %s\n", info.Manufacturer)
		}
		if info.Model != "" {
			fmt.Fprintf(out, "Model: %s\n", info.Model)
		}
		if info.Firmware != "" {
			fmt.Fprintf(out, "Firmware: %s\n", info.Firmware)
		}
		fmt.Fprintf(out, "Raw response:\n%s\n", info.RawResponse)
	}

	// Get modem status
	status, err := m.GetStatus()
	if err != nil {
		log.Fail("Failed to get modem status: %v", err)
	} else {
		fmt.Fprintln(out, "\n--- Modem Status ---")
		fmt.Fprintf(out, "DCD (Carrier): %v\n", status.DCD)
		fmt.Fprintf(out, "DSR (Ready):   %v\n", status.DSR)
		fmt.Fprintf(out, "CTS (Clear):   %v\n", status.CTS)
		fmt.Fprintf(out, "RI (Ring):     %v\n", status.RI)
	}

	fmt.Fprintln(out, "\nUse -interactive for AT command mode or -batch -phone <number> for batch testing.")
}

func runInteractiveMode(m *modem.Modem, log *TestLogger) {
	out := log.GetOutput()
	fmt.Fprintln(out, "\n=== Interactive AT Command Mode ===")
	fmt.Fprintln(out, "Enter AT commands (type 'quit' to exit)")

	reader := bufio.NewReader(os.Stdin)
	for {
		fmt.Fprint(os.Stderr, "> ")
		input, err := reader.ReadString('\n')
		if err != nil {
			break
		}

		cmd := strings.TrimSpace(input)
		if cmd == "" {
			continue
		}
		if strings.ToLower(cmd) == "quit" || strings.ToLower(cmd) == "exit" {
			break
		}

		log.TXString(cmd + "\r")
		response, err := m.SendAT(cmd, 10*time.Second)
		if err != nil {
			log.Fail("Error: %v", err)
		} else {
			log.RXString(response)
			fmt.Fprintf(out, "%s\n", response)
		}
	}
}

// persistenceWriters groups the CDR services and result sinks for persistResult.
type persistenceWriters struct {
	cdrService         *CDRService
	asteriskCDRService *AsteriskCDRService
	sinks              resultSinks
	log                *TestLogger
	modemName          string // recorded as the modem used: single-modem mode has no friendly name
}

// persistResult performs CDR lookups and writes the result to CSV/databases.
//
// target is the node the number was dialled for, nil when the number did not
// come from the nodelist; the result is also written for the nodes sharing it.
func persistResult(pw *persistenceWriters, testNum int, phone, nodeAddress, nodeSystemName, nodeLocation, nodeSysop string, target *NodeTarget, result *testResult) {
	// Lookup CDR data for VoIP quality metrics (AudioCodes)
	if cdrData := lookupAudioCodesCDR(context.Background(), pw.cdrService, pw.log, phone, time.Now()); cdrData != nil {
		result.cdrData = cdrData
		pw.log.Info("CDR: MOS=%s jitter=%dms delay=%dms loss=%d codec=%s term=%s",
			cdrData.LocalMOSString(), cdrData.RTPJitter,
			cdrData.RTPDelay, cdrData.PacketLoss, cdrData.Codec, cdrData.TermReason)
	}

	// Lookup Asterisk CDR for call routing info
	if asteriskCDR := lookupAsteriskCDR(context.Background(), pw.asteriskCDRService, pw.log, phone, time.Now(), ""); asteriskCDR != nil {
		result.asteriskCDR = asteriskCDR
		pw.log.Info("Asterisk: disposition=%s peer=%s duration=%ds cause=%s src=%s early_media=%t",
			asteriskCDR.Disposition, asteriskCDR.Peer, asteriskCDR.Duration,
			asteriskCDR.HangupCauseString(), asteriskCDR.HangupSource, asteriskCDR.EarlyMedia)
	}

	// Write to CSV and databases if enabled
	if len(pw.sinks) > 0 {
		rec := RecordFromTestResult(
			testNum,
			phone,
			"", // No operator name in single-modem mode
			"", // No operator prefix
			nodeAddress,
			nodeSystemName,
			nodeLocation,
			nodeSysop,
			result.success,
			result.dialTime,
			result.connectSpeed,
			result.connectString,
			result.emsiTime,
			result.emsiError,
			result.emsiInfo,
			result.lineStats,
			result.cdrData,
			result.asteriskCDR,
		)
		rec.ModemName = pw.modemName
		rec.DialError = result.dialError
		rec.VoiceAnswered = result.voiceAnswered
		rec.FailureDetail = result.failureDetail
		pw.sinks.writeForNodes(rec, target, pw.log)
	}
}

func runBatchMode(m *modem.Modem, cfg *Config, log *TestLogger, configFile string, cdrService *CDRService, asteriskCDRService *AsteriskCDRService, sinks resultSinks, guard *callGuard, nodeLookup map[string]*NodeTarget, filteredNodes []NodeTarget) {
	phones := cfg.GetPhones()
	testCount := len(phones)
	if len(filteredNodes) > 0 {
		// Scheduler emits one job per node, not per unique phone
		testCount = len(filteredNodes)
	}
	pause := cfg.GetPause()

	// Setup context for cancellation
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	var cancelled atomic.Bool
	go func() {
		<-sigChan
		fmt.Fprintln(log.GetOutput(), "\nReceived interrupt, stopping...")
		cancelled.Store(true)
		cancel()
	}()

	// Print session header
	log.PrintHeader(configFile, cfg.Modem.Device, phones, testCount)

	// Initialize CSV writer if configured
	if cfg.Test.CSVFile != "" {
		csvWriter, err := NewCSVWriter(cfg.Test.CSVFile)
		if err != nil {
			log.Error("Failed to open CSV file: %v", err)
		} else {
			defer csvWriter.Close()
			log.Info("Writing results to: %s", cfg.Test.CSVFile)
			if csvWriter.LegacyLayout() {
				log.Warn("CSV file has the older header: voice_answered and failure_detail are not written to it (start a new file to get them)")
			}
			sinks = append(sinks, csvWriter)
		}
	}

	// Persistence writers for CDR lookups and result writing
	pw := &persistenceWriters{
		cdrService:         cdrService,
		asteriskCDRService: asteriskCDRService,
		sinks:              sinks,
		log:                log,
		modemName:          cfg.Modem.Device,
	}

	// Stats
	var success, failed int
	var totalDialTime, totalEmsiTime time.Duration
	results := make([]string, 0, testCount)
	sessionStart := time.Now()

	// Per-phone statistics
	phoneStats := make(map[string]*PhoneStats)
	for _, phone := range phones {
		phoneStats[phone] = &PhoneStats{Phone: phone}
	}

	// Deferred node tracking for re-scheduling when call windows close
	var deferredNodes []NodeTarget

	// Use ScheduleNodes for time-aware job ordering (handles CM, availability windows)
	var schedChan <-chan phoneJob
	if len(filteredNodes) > 0 {
		schedChan = ScheduleNodes(ctx, filteredNodes, cfg.GetOperatorsForPhone, log)
	}

	for i := 1; ; i++ {
		// Check for cancellation
		if cancelled.Load() {
			log.Info("Test loop cancelled")
			break
		}

		var currentPhone string
		var currentNodeAddress, currentNodeSystemName, currentNodeLocation, currentNodeSysop string
		var currentAvail *timeavail.NodeAvailability
		var currentNodeTarget *NodeTarget

		if schedChan != nil {
			// Schedule mode: consume pre-scheduled, time-aware jobs
			job, ok := <-schedChan
			if !ok {
				// All scheduled nodes processed
				break
			}
			currentPhone = job.phone
			currentNodeAddress = job.nodeAddress
			currentNodeSystemName = job.nodeSystemName
			currentNodeLocation = job.nodeLocation
			currentNodeSysop = job.nodeSysop
			currentAvail = job.nodeAvailability
			currentNodeTarget = job.nodeTarget

			log.PrintTestHeader(i, testCount)

			// Log node info
			if job.nodeAddress != "" {
				log.Info("Node: %s %s (sysop: %s)", job.nodeAddress, job.nodeSystemName, job.nodeSysop)
			}
		} else {
			// Simple phone list mode
			if i > len(phones) {
				break
			}
			currentPhone = phones[i-1]
			log.PrintTestHeader(i, testCount)

			// Look up node info from nodeLookup if available
			if nodeLookup != nil {
				if target, ok := nodeLookup[currentPhone]; ok {
					currentNodeAddress = target.Address()
					currentNodeSystemName = strings.ReplaceAll(target.SystemName, "_", " ")
					currentNodeLocation = strings.ReplaceAll(target.Location, "_", " ")
					currentNodeSysop = strings.ReplaceAll(target.SysopName, "_", " ")
					log.Info("Node: %s %s (sysop: %s)", currentNodeAddress, currentNodeSystemName, currentNodeSysop)
				}
			}
		}

		// Dial phone directly (no operator prefix)
		result := runSingleTest(ctx, m, cfg, log, cdrService, asteriskCDRService, guard, i, currentPhone, currentPhone, currentAvail)

		// Handle deferred nodes (call window closed)
		if result.windowClosed {
			// Use nodeTarget from scheduled job if available, fall back to nodeLookup
			if currentNodeTarget != nil {
				deferredNodes = append(deferredNodes, *currentNodeTarget)
			} else if nodeLookup != nil {
				if target, ok := nodeLookup[currentPhone]; ok {
					deferredNodes = append(deferredNodes, *target)
				}
			}
			continue // Don't count, don't write records, don't pause
		}

		// Not dialled (do-not-call list) or stopped before a result: reported,
		// but neither a failure nor a result to store.
		if result.doNotCall || result.cancelled {
			results = append(results, result.message)
			continue
		}
		if result.voiceAnswered {
			guard.recordVoiceAnswer(log, currentPhone, currentNodeAddress, result.failureDetail)
		}

		results = append(results, result.message)

		// CDR lookups and persistence (CSV, databases)
		target := currentNodeTarget
		if target == nil && nodeLookup != nil {
			target = nodeLookup[currentPhone]
		}
		persistResult(pw, i, currentPhone, currentNodeAddress, currentNodeSystemName, currentNodeLocation, currentNodeSysop, target, &result)

		// Update per-phone stats
		stats := phoneStats[currentPhone]
		stats.Total++

		if result.success {
			success++
			stats.Success++
			totalDialTime += result.dialTime
			totalEmsiTime += result.emsiTime
			stats.TotalDialTime += result.dialTime
			stats.TotalEmsiTime += result.emsiTime
		} else {
			failed++
			stats.Failed++
		}

		// Wait pause between tests (except after last one)
		if i < testCount {
			log.Info("Waiting %v before next test...", pause)
			select {
			case <-time.After(pause):
			case <-ctx.Done():
				log.Info("Pause cancelled")
			}
		}
	}

	// Re-schedule deferred nodes (call windows that closed during processing)
	for !cancelled.Load() && len(deferredNodes) > 0 {
		pending := deferredNodes
		deferredNodes = nil

		log.Info("%d node(s) deferred due to closed call windows, re-scheduling...", len(pending))
		schedChan = ScheduleNodes(ctx, pending, cfg.GetOperatorsForPhone, log)

		for i := 1; ; i++ {
			if cancelled.Load() {
				break
			}

			job, ok := <-schedChan
			if !ok {
				break
			}

			currentPhone := job.phone
			log.PrintTestHeader(i, len(pending))
			if job.nodeAddress != "" {
				log.Info("Node: %s %s (sysop: %s)", job.nodeAddress, job.nodeSystemName, job.nodeSysop)
			}

			result := runSingleTest(ctx, m, cfg, log, cdrService, asteriskCDRService, guard, i, currentPhone, currentPhone, job.nodeAvailability)

			if result.windowClosed {
				if job.nodeTarget != nil {
					deferredNodes = append(deferredNodes, *job.nodeTarget)
				} else if nodeLookup != nil {
					if target, ok := nodeLookup[currentPhone]; ok {
						deferredNodes = append(deferredNodes, *target)
					}
				}
				continue
			}

			if result.doNotCall || result.cancelled {
				results = append(results, result.message)
				continue
			}
			if result.voiceAnswered {
				guard.recordVoiceAnswer(log, currentPhone, job.nodeAddress, result.failureDetail)
			}

			results = append(results, result.message)

			// CDR lookups and persistence (CSV, databases)
			persistResult(pw, i, currentPhone, job.nodeAddress, job.nodeSystemName, job.nodeLocation, job.nodeSysop, job.nodeTarget, &result)

			if result.success {
				success++
				if stats, ok := phoneStats[currentPhone]; ok {
					stats.Success++
					stats.TotalDialTime += result.dialTime
					stats.TotalEmsiTime += result.emsiTime
				}
				totalDialTime += result.dialTime
				totalEmsiTime += result.emsiTime
			} else {
				failed++
				if stats, ok := phoneStats[currentPhone]; ok {
					stats.Failed++
				}
			}

			if pause > 0 {
				select {
				case <-time.After(pause):
				case <-ctx.Done():
					cancelled.Store(true)
				}
			}
		}
	}

	// Calculate averages
	var avgDialTime, avgEmsiTime time.Duration
	if success > 0 {
		avgDialTime = totalDialTime / time.Duration(success)
		avgEmsiTime = totalEmsiTime / time.Duration(success)
	}

	// Print summary with per-phone stats
	log.PrintSummaryWithPhoneStats(testCount, success, failed, time.Since(sessionStart), avgDialTime, avgEmsiTime, results, phoneStats)
}

type testResult struct {
	success       bool
	message       string
	dialTime      time.Duration
	emsiTime      time.Duration
	connectSpeed  int
	connectString string
	emsiError     error
	emsiInfo      *EMSIDetails
	lineStats     *LineStats
	cdrData       *CDRData         // VoIP quality metrics from AudioCodes CDR
	asteriskCDR   *AsteriskCDRData // Call routing info from Asterisk CDR
	windowClosed  bool             // true = stopped because call window closed, should retry later
	voiceAnswered bool             // true = a person answered; the number must never be dialled again
	failureDetail string           // why a failed dial failed, from the modem's failure report
	dialError     string           // the dial outcome as reported, e.g. "NO CARRIER [remote SIP call ended]"
	doNotCall     bool             // true = not dialled: the number is on the do-not-call list
	cancelled     bool             // true = the run was stopped before a result: not a result for the node
}

func runSingleTest(ctx context.Context, m *modem.Modem, cfg *Config, log *TestLogger, cdrService *CDRService, asteriskCDRService *AsteriskCDRService, guard *callGuard, testNum int, phoneNumber string, originalPhone string, nodeAvailability *timeavail.NodeAvailability) testResult {
	// Determine retry settings
	retryCount := cfg.GetRetryCount()
	pause := cfg.GetPause()
	retryDelay := pause
	cdrLookupDelay := cfg.GetCDRDelay()

	var result *modem.DialResult
	var err error
	retryAttempts := 0
	var lastRetryReason string
	var report failureReport // modem's account of the last failed dial

	// Dial with retry on BUSY or CDR-detected failures
	for {
		// The do-not-call list is checked before every attempt, against the
		// node's number (phoneNumber may carry a dial prefix).
		if entry, blocked := guard.blocked(originalPhone); blocked {
			return doNotCallResult(log, fmt.Sprintf("Test %d [%s]", testNum, phoneNumber), originalPhone, entry)
		}

		// Check for cancellation before retry wait
		if retryAttempts > 0 {
			log.Info("Retry %d/%d (%s), waiting %v...", retryAttempts, retryCount, lastRetryReason, retryDelay)
			select {
			case <-time.After(retryDelay):
			case <-ctx.Done():
				log.Info("Cancelled during retry wait")
				return testResult{
					cancelled: true,
					message:   fmt.Sprintf("Test %d [%s]: CANCELLED", testNum, phoneNumber),
				}
			}
		}

		// Check for cancellation before dialing
		select {
		case <-ctx.Done():
			log.Info("Cancelled before dial")
			return testResult{
				cancelled: true,
				message:   fmt.Sprintf("Test %d [%s]: CANCELLED", testNum, phoneNumber),
			}
		default:
		}

		// Pre-dial availability check: stop if call window closed during retries
		if nodeAvailability != nil && !nodeAvailability.IsCallableNow(time.Now().UTC()) {
			log.Warn("Call window closed during retries for %s, deferring", phoneNumber)
			return testResult{
				windowClosed: true,
				message:      fmt.Sprintf("Test %d [%s]: DEFERRED - call window closed", testNum, phoneNumber),
			}
		}

		log.Dial("%s -> ATDT%s", phoneNumber, phoneNumber)
		result, err = m.DialNumber(phoneNumber)
		callTime := time.Now()

		if err != nil {
			msg := fmt.Sprintf("Test %d [%s]: DIAL ERROR - %v", testNum, phoneNumber, err)
			log.Fail("%s", msg)

			// A dial error is a fault of our own modem, not a result for this
			// node: bring the modem back and dial again instead of recording
			// a failure the node did not have.
			// Not when the number may have rung already.
			recovered := recoverModem(ctx, m, log.Info)
			if mayHaveRung(result) {
				report = failureReport{}
				if recovered {
					report = collectFailureReport(m, &cfg.Modem, result.Error, log)
				}
				return testResult{
					message:       msg,
					dialTime:      result.DialTime,
					dialError:     "DIAL ERROR - " + err.Error(),
					voiceAnswered: report.voiceAnswered,
					failureDetail: report.detail,
				}
			}
			if recovered {
				continue
			}
			return testResult{
				windowClosed: true,
				message:      msg,
			}
		}

		// Ask the modem why the dial failed before any retry decision: a
		// person answering reads as a plain NO ANSWER in the dial result, and
		// neither BUSY nor CDR retry logic may call that number again.
		report = failureReport{}
		if !result.Success {
			report = collectFailureReport(m, &cfg.Modem, result.Error, log)
			if report.voiceAnswered {
				log.Error("*** VOICE ANSWERED: a person picked up at %s. Not retrying; this number must not be called again.", originalPhone)
				break
			}
		}

		// Determine if we should retry
		shouldRetry := false
		retryReason := ""

		// Check 1: Modem returned BUSY
		if !result.Success && result.Error == "BUSY" {
			shouldRetry = true
			retryReason = "BUSY (modem)"
		}

		// Check 2: CDR-based retry for failed dials only (not connected calls).
		// For successful connections, CDR is looked up after the call ends (post-EMSI).
		if !shouldRetry && !result.Success && asteriskCDRService != nil && asteriskCDRService.IsEnabled() {
			// Wait for CDR to be written
			log.Info("Waiting %v for CDR to be written...", cdrLookupDelay)
			select {
			case <-time.After(cdrLookupDelay):
			case <-ctx.Done():
				log.Info("Cancelled during CDR lookup delay")
				// Don't fail, just skip CDR check
			}

			if asteriskCDR := lookupAsteriskCDR(ctx, asteriskCDRService, log, originalPhone, callTime, " (not retrying)"); asteriskCDR != nil {
				if reason := asteriskCDR.RetryReason(); reason != "" {
					shouldRetry = true
					retryReason = reason
					log.Info("Asterisk CDR indicates retry: %s", reason)
				}
				// Log CDR info for diagnostics
				log.Info("Asterisk CDR: disposition=%s peer=%s duration=%ds billsec=%d cause=%s src=%s early_media=%t",
					asteriskCDR.Disposition, asteriskCDR.Peer, asteriskCDR.Duration, asteriskCDR.BillSec,
					asteriskCDR.HangupCauseString(), asteriskCDR.HangupSource, asteriskCDR.EarlyMedia)
			}
		}

		// Should we retry?
		if shouldRetry && retryCount > 0 && retryAttempts < retryCount {
			log.Fail("DIAL FAILED - %s (%.1fs)", retryReason, result.DialTime.Seconds())
			retryAttempts++
			lastRetryReason = retryReason

			// IMPORTANT: If modem is in data mode (connected), hang up before retrying
			// This can happen when CDR says NO ANSWER but modem got CONNECT
			if m.InDataMode() {
				log.Info("Modem in data mode, hanging up before retry...")
				if err := m.Hangup(); err != nil {
					log.Warn("Hangup before retry failed: %v, resetting...", err)
					_ = m.Reset()
				}
			}

			// Wait for CDR to be written before diagnostic lookups
			log.Info("Waiting %v for CDR to be written...", cdrLookupDelay)
			select {
			case <-time.After(cdrLookupDelay):
			case <-ctx.Done():
				// Cancelled, skip CDR lookups
				continue
			}

			// AudioCodes CDR lookup for additional diagnostics
			if cdrData := lookupAudioCodesCDR(ctx, cdrService, log, originalPhone, callTime); cdrData != nil {
				log.Info("AudioCodes CDR: term=%s codec=%s MOS=%s jitter=%dms",
					cdrData.TermReason, cdrData.Codec,
					cdrData.LocalMOSString(), cdrData.RTPJitter)
			}

			// Asterisk CDR lookup for call routing diagnostics
			if asteriskCDR := lookupAsteriskCDR(ctx, asteriskCDRService, log, originalPhone, callTime, ""); asteriskCDR != nil {
				log.Info("Asterisk CDR: disposition=%s peer=%s duration=%ds billsec=%d cause=%s src=%s early_media=%t",
					asteriskCDR.Disposition, asteriskCDR.Peer, asteriskCDR.Duration, asteriskCDR.BillSec,
					asteriskCDR.HangupCauseString(), asteriskCDR.HangupSource, asteriskCDR.EarlyMedia)
			}

			continue
		}

		// Not retrying
		break
	}

	if !result.Success {
		retryInfo := ""
		if retryAttempts > 0 {
			retryInfo = fmt.Sprintf(" [after %d retries]", retryAttempts)
		}
		failure := dialFailureText(result.Error, report)
		msg := fmt.Sprintf("Test %d [%s]: DIAL FAILED - %s (%.1fs)%s", testNum, phoneNumber, failure, result.DialTime.Seconds(), retryInfo)
		log.Fail("%s", msg)
		return testResult{
			success:       false,
			message:       msg,
			dialTime:      result.DialTime,
			dialError:     failure,
			voiceAnswered: report.voiceAnswered,
			failureDetail: report.detail,
		}
	}

	// Log connection with full CONNECT string and parsed speeds
	if result.ConnectString != "" {
		log.OK("%s (%.1fs)", result.ConnectString, result.DialTime.Seconds())
	} else {
		log.OK("Connected at %d bps (%.1fs)", result.ConnectSpeed, result.DialTime.Seconds())
	}
	// Show parsed line speed if TX/RX available
	if result.ConnectSpeedTX > 0 || result.ConnectSpeedRX > 0 {
		log.Info("Line speed: %d bps (TX:%d RX:%d)", result.ConnectSpeed, result.ConnectSpeedTX, result.ConnectSpeedRX)
	}

	// Log RS232 status after connect
	if status, err := m.GetStatus(); err == nil {
		log.RS232(status.DCD, status.DSR, status.CTS, status.RI)
	}

	// EMSI handshake
	log.EMSI("Starting handshake...")
	conn := m.GetConn()
	emsiCfg := emsi.DefaultConfig()
	emsiCfg.Protocols = offeredProtocols(cfg.EMSI.Protocols)
	if cfg.EMSI.InitialStrategy != "" {
		emsiCfg.InitialStrategy = cfg.EMSI.InitialStrategy
	}
	stampEMSIIdentity(emsiCfg)
	session := emsi.NewSessionWithInfoAndConfig(
		conn,
		cfg.EMSI.OurAddress,
		cfg.EMSI.SystemName,
		cfg.EMSI.Sysop,
		cfg.EMSI.Location,
		emsiCfg,
	)
	session.SetTimeout(cfg.EMSI.Timeout.Duration())
	session.SetDebug(cfg.Logging.Debug)
	if cfg.Logging.Debug {
		session.SetDebugFunc(func(format string, args ...interface{}) {
			log.EMSI(format, args...)
		})
	}

	emsiStart := time.Now()
	// We placed the call, so run the FSC-0056 calling side: EMSI_REQ from the
	// answering mailer is met with EMSI_INQ before our EMSI_DAT.
	emsiErr := checkNotEcho(session.HandshakeCaller(), session.GetRemoteInfo(), cfg.EMSI.OurAddress)
	emsiTime := time.Since(emsiStart)

	var testRes testResult
	testRes.dialTime = result.DialTime
	testRes.connectSpeed = result.ConnectSpeed
	testRes.connectString = result.ConnectString

	// Get completion info
	completionReason := session.GetCompletionReason()
	timing := session.GetHandshakeTiming()

	if emsiErr != nil {
		msg := fmt.Sprintf("Test %d [%s]: CONNECT %d, EMSI FAILED - %v", testNum, phoneNumber, result.ConnectSpeed, emsiErr)
		log.Fail("EMSI handshake failed: %v (%.1fs) [%s]", emsiErr, emsiTime.Seconds(), completionReason)
		testRes.success = false
		testRes.message = msg
		testRes.emsiError = emsiErr
	} else {
		info := session.GetRemoteInfo()
		sysName := ""
		if info != nil {
			sysName = info.SystemName
			// Store EMSI details for CSV
			testRes.emsiInfo = &EMSIDetails{
				SystemName:    info.SystemName,
				Location:      info.Location,
				Sysop:         info.Sysop,
				Addresses:     info.Addresses,
				MailerName:    info.MailerName,
				MailerVersion: info.MailerVersion,
				Protocols:     info.Protocols,
				Capabilities:  info.Capabilities,
			}
			// Print detailed EMSI info
			log.PrintEMSIDetails(testRes.emsiInfo)
		}
		msg := fmt.Sprintf("Test %d [%s]: OK - CONNECT %d, EMSI %.1fs, %s", testNum, phoneNumber, result.ConnectSpeed, emsiTime.Seconds(), sysName)
		// Show timing breakdown: initial phase vs DAT exchange
		log.OK("EMSI complete (%.1fs) [%s] init=%.1fs dat=%.1fs",
			emsiTime.Seconds(), completionReason,
			timing.InitialPhase.Seconds(), timing.DATExchange.Seconds())
		testRes.success = true
		testRes.message = msg
		testRes.emsiTime = emsiTime
	}

	// Hangup
	log.Hangup("Disconnecting...")
	if err := m.Hangup(); err != nil {
		log.Fail("Hangup error: %v, resetting...", err)
		_ = m.Reset()
	} else {
		// Verify hangup actually worked - modem should not be in data mode
		if m.InDataMode() {
			log.Warn("Modem still in data mode after hangup, resetting...")
			_ = m.Reset()
		} else {
			// Log RS232 status after hangup
			if status, err := m.GetStatus(); err == nil {
				log.RS232(status.DCD, status.DSR, status.CTS, status.RI)
			}
		}
	}

	// Get line stats if not in data mode and DCD is low
	canGetStats := !m.InDataMode() && len(cfg.Modem.PostDisconnectCommands) > 0
	if canGetStats {
		// Verify DCD is actually low (modem disconnected)
		if status, err := m.GetStatus(); err == nil && status.DCD {
			log.Warn("Skipping stats collection - modem still connected (DCD high)")
			canGetStats = false
		}
	}

	if canGetStats {
		// Drain any pending modem output (e.g., NO CARRIER) before sending commands
		// Wait up to 2 seconds, but stop early after 200ms of silence
		m.DrainPendingResponse(2 * time.Second)

		// Wait for modem to compute statistics (USR modems need ~2s after hangup)
		if delay := cfg.Modem.PostDisconnectDelay.Duration(); delay > 0 {
			time.Sleep(delay)
		}

		// Run all post-disconnect commands
		for _, cmd := range cfg.Modem.PostDisconnectCommands {
			response, err := m.SendAT(cmd, cfg.Modem.ATCommandTimeout.Duration())
			if err == nil {
				log.PrintLineStatsWithProfile(response, cfg.Modem.StatsProfile)
				// Parse and store stats for CSV (use first successful response)
				if testRes.lineStats == nil && cfg.Modem.StatsProfile != "" && cfg.Modem.StatsProfile != "raw" {
					testRes.lineStats = ParseStats(response, cfg.Modem.StatsProfile)
				}
			}
		}
	}

	return testRes
}
