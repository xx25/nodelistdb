package parser

import (
	"bufio"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nodelistdb/internal/database"
	"github.com/nodelistdb/internal/flags"
)

// NodelistFormat represents different historical nodelist formats
type NodelistFormat int

const (
	Format1986 NodelistFormat = iota // XP:, MO:, etc.
	Format1990                       // XA, MO, basic flags
	Format2000                       // Internet flags introduced
	Format2020                       // Modern complex flags
)

// ParseResult contains the parsed nodes and metadata
type ParseResult struct {
	Nodes         []database.Node
	Points        []database.Point // inline "Point," lines (only with CollectPoints)
	FilePath      string
	NodelistDate  time.Time
	DayNumber     int
	FileCRC       uint16
	ProcessedDate time.Time
}

// NodelistPointSource is the list_source stamped on points extracted from
// inline nodelist "Point," lines. Priority 0 (net-level): the nodelist itself
// is the most authoritative source for its own points.
const NodelistPointSource = "nodelist"

// Context tracks the current parsing context (zone, net, region)
type Context struct {
	CurrentZone   int
	CurrentNet    int
	CurrentRegion *int
}

// Parser handles FTN nodelist file parsing with all advanced features
type Parser struct {
	// Configuration
	verbose bool
	domain  string // FTN network the parsed nodes belong to (default: fidonet)

	// CollectPoints emits inline "Point," lines (used by some FTN networks'
	// nodelists) into ParseResult.Points instead of dropping them. Off by
	// default so non-import callers see no behaviour change.
	CollectPoints bool

	// Format detection
	DetectedFormat NodelistFormat
	LegacyFlagMap  map[string]string
	ModernFlagMap  map[string]flags.ParserFlagInfo

	// Header parsing patterns
	HeaderPattern *regexp.Regexp
	LinePattern   *regexp.Regexp

	// Context tracking
	Context Context

	// Reusable maps to reduce allocations (performance optimization)
	nodeTracker map[string][]int // key: "zone:net/node", value: slice of indices
}

// New creates a new parser instance with default configuration.
func New(verbose bool) *Parser {
	return &Parser{
		verbose: verbose,
		Context: Context{
			CurrentZone: 1, // Default to Zone 1
			CurrentNet:  1,
		},
		HeaderPattern: regexp.MustCompile(`^;[AST]\s+(.+)$`),
		LinePattern:   regexp.MustCompile(`^([^,]*),([^,]+),(.+)$`),
		LegacyFlagMap: map[string]string{
			"XP:": "XA", // Extended addressing
			"MO:": "MO", // Mail Only
			"LO:": "LO", // Local Only
			"CM:": "CM", // Continuous Mail
		},
		ModernFlagMap: flags.GetParserFlagMap(),

		// Initialize reusable maps with reasonable starting capacity
		nodeTracker: make(map[string][]int, 1000),

		// Pre-compile commonly used regex patterns
	}
}

// NewAdvanced creates a new parser (kept for backward compatibility).
func NewAdvanced(verbose bool) *Parser {
	return New(verbose)
}

// SetDomain sets the FTN network name stamped on every parsed node.
// An empty value falls back to the default network (fidonet).
func (p *Parser) SetDomain(domain string) {
	p.domain = domain
}

// clearReusableMaps resets all reusable maps for the next parsing operation.
// This prevents memory allocations by reusing existing map capacity.
func (p *Parser) clearReusableMaps() {
	// Clear nodeTracker map but keep capacity
	for k := range p.nodeTracker {
		delete(p.nodeTracker, k)
	}
}

// estimateNodeCount estimates the number of nodes in a file for slice pre-allocation.
// This reduces memory reallocations during parsing by providing a reasonable capacity estimate.
func (p *Parser) estimateNodeCount(filePath string) int {
	// Get file info for size-based estimation
	fileInfo, err := os.Stat(filePath)
	if err != nil {
		// Default estimate for unknown files
		return 1000
	}

	fileSize := fileInfo.Size()

	// Handle compressed files (rough estimation)
	if strings.HasSuffix(strings.ToLower(filePath), ".gz") {
		// Assume ~3:1 compression ratio for text
		fileSize *= 3
	}

	// Estimate based on average line length
	// Typical nodelist line is ~80-120 characters
	// Account for header lines and comments (~10% overhead)
	avgLineLength := int64(100)
	estimatedLines := fileSize / avgLineLength

	// Approximately 90% of lines are actual node entries
	estimatedNodes := int(float64(estimatedLines) * 0.9)

	// Reasonable bounds
	if estimatedNodes < 100 {
		estimatedNodes = 100
	} else if estimatedNodes > 100000 {
		estimatedNodes = 100000
	}

	if p.verbose {
		fmt.Printf("  Estimated %d nodes (file size: %d bytes)\n", estimatedNodes, fileInfo.Size())
	}

	return estimatedNodes
}

// ParseFile parses a single nodelist file and returns nodes.
// This is a convenience wrapper around ParseFileWithCRC that discards CRC information.
func (p *Parser) ParseFile(filePath string) ([]database.Node, error) {
	result, err := p.ParseFileWithCRC(filePath)
	if err != nil {
		return nil, err
	}
	return result.Nodes, nil
}

// ParseFileWithCRC parses a single nodelist file and returns nodes with file CRC.
// This is the main parsing entry point that handles the entire file parsing workflow.
func (p *Parser) ParseFileWithCRC(filePath string) (*ParseResult, error) {
	// Clear reusable maps at start of parsing to reuse capacity
	p.clearReusableMaps()

	// Reset context to defaults for clean parsing state between files
	// This prevents state leakage where zone/net/region from a previous file
	// could affect parsing of subsequent files
	p.Context = Context{
		CurrentZone: 1,
		CurrentNet:  1,
		// CurrentRegion intentionally nil
	}

	if p.verbose {
		fmt.Printf("Parsing file: %s\n", filepath.Base(filePath))
	}

	// Estimate node count for slice pre-allocation
	estimatedNodes := p.estimateNodeCount(filePath)

	// Extract year from path to determine default zone
	year := p.extractYearFromPath(filePath)
	if year >= 1987 {
		// For 1987+ nodelists, default to zone 2 if no explicit zone is found
		p.Context.CurrentZone = 2
		p.Context.CurrentNet = 2
		if p.verbose {
			fmt.Printf("  Year %d detected: defaulting to Zone 2 for nodelists without explicit zone declaration\n", year)
		}
	}

	// Open file and create reader (with gzip support)
	reader, closeFunc, err := p.openFileReader(filePath)
	if err != nil {
		return nil, err
	}
	defer closeFunc()

	// Parse the file content
	nodes, points, nodelistDate, dayNumber, fileCRC, err := p.parseFileContent(reader, filePath, estimatedNodes)
	if err != nil {
		return nil, err
	}

	// Fallback: extract date from filename if not found in header
	if nodelistDate.IsZero() {
		nodelistDate, dayNumber, _ = p.extractDateFromFile(filePath)
	}

	// Stamp the network this nodelist belongs to on every node
	domain := p.domain
	if domain == "" {
		domain = database.DefaultDomain
	}
	for i := range nodes {
		nodes[i].Domain = domain
	}

	// Stamp identity on inline points: the nodelist itself is their source
	for i := range points {
		pt := &points[i]
		pt.Domain = domain
		pt.PointlistDate = nodelistDate
		pt.DayNumber = dayNumber
		pt.ListSource = NodelistPointSource
		pt.SourcePriority = SourcePriorityNet
		pt.SourceFormat = NodelistPointSource
		pt.ComputeFtsId()
	}

	if p.verbose {
		p.printParseResults(filePath, len(nodes), nodelistDate, dayNumber)
		if len(points) > 0 {
			fmt.Printf("  Collected %d inline point line(s)\n", len(points))
		}
	}

	return &ParseResult{
		Nodes:         nodes,
		Points:        points,
		FilePath:      filePath,
		NodelistDate:  nodelistDate,
		DayNumber:     dayNumber,
		FileCRC:       fileCRC,
		ProcessedDate: time.Now(),
	}, nil
}

// MaxDecompressedSize is the maximum size of decompressed data to prevent gzip bombs.
// 500MB should be sufficient for any legitimate FidoNet nodelist file.
const MaxDecompressedSize = 500 * 1024 * 1024

// openFileReader opens a file and returns a reader that handles both regular and gzipped files.
// For gzipped files, decompression is limited to MaxDecompressedSize to prevent gzip bombs.
func (p *Parser) openFileReader(filePath string) (io.Reader, func(), error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, nil, NewFileError(filePath, "open", "failed to open file", err)
	}

	// Create reader that handles both regular and gzipped files
	var reader io.Reader = file
	closeFunc := func() { file.Close() }

	if strings.HasSuffix(strings.ToLower(filePath), ".gz") {
		gzipReader, err := gzip.NewReader(file)
		if err != nil {
			file.Close()
			return nil, nil, NewFileError(filePath, "gzip", "failed to create gzip reader", err)
		}
		// Wrap with LimitReader to prevent gzip bombs (small compressed files
		// that decompress to enormous sizes, causing memory exhaustion)
		reader = io.LimitReader(gzipReader, MaxDecompressedSize)
		closeFunc = func() {
			gzipReader.Close()
			file.Close()
		}
	}

	return reader, closeFunc, nil
}

// headerCRC reads the CRC a nodelist declares about itself in a header
// comment line.
//
// FTS-5000 puts it on the first line of the file, as the decimal number
// after the last colon (";A FidoNet Nodelist for Friday, October 3, 1986 --
// Day number 276 : 20179"), and keepers add text of their own before it, so
// the number is found from the right. Only the first line is read that way:
// later comments have colons of their own.
// A comment that spells it out as "CRC-20179" or "CRC20179" is read wherever
// it stands. The value is reported, not checked against the file.
func headerCRC(line string, first bool) (uint16, bool) {
	if first {
		if colon := strings.LastIndexByte(line, ':'); colon >= 0 {
			if n, err := strconv.ParseUint(strings.TrimSpace(line[colon+1:]), 10, 16); err == nil {
				return uint16(n), true
			}
		}
	}
	if i := strings.Index(line, "CRC"); i >= 0 {
		digits, _, _ := strings.Cut(strings.TrimPrefix(line[i+3:], "-"), " ")
		if n, err := strconv.ParseUint(digits, 10, 16); err == nil {
			return uint16(n), true
		}
	}
	return 0, false
}

// parseFileContent reads and parses the content of a nodelist file.
func (p *Parser) parseFileContent(reader io.Reader, filePath string, estimatedNodes int) ([]database.Node, []database.Point, time.Time, int, uint16, error) {
	// Pre-allocate nodes slice with estimated capacity for better performance
	nodes := make([]database.Node, 0, estimatedNodes)
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024) // Allow lines up to 1 MiB
	lineNum := 0
	var nodelistDate time.Time
	var dayNumber int
	var fileCRC uint16
	var firstNodeLine string
	headerParsed := false

	// Inline point collection (CollectPoints): a "Point," line belongs to the
	// node line immediately preceding it (FTS-5000 keyword vocabulary).
	var points []database.Point
	var pointDupTracker map[string][]int
	if p.CollectPoints {
		pointDupTracker = make(map[string][]int)
	}

	// Track duplicates within this file
	duplicateStats := struct {
		totalDuplicates int
		conflictGroups  int
	}{}

	for scanner.Scan() {
		lineNum++
		rawLine := scanner.Text()
		line := strings.TrimSpace(rawLine)

		// Check for EOF markers (^Z, Ctrl+Z)
		if strings.Contains(rawLine, "\x1a") || strings.Contains(rawLine, "\u001a") {
			break
		}

		// Skip empty lines
		if line == "" {
			continue
		}

		// Parse header comments
		if strings.HasPrefix(line, ";A") || strings.HasPrefix(line, ";S") {
			if crc, ok := headerCRC(line, lineNum == 1); ok {
				fileCRC = crc
			}
			if !headerParsed {
				date, dayNum, err := p.extractDateFromLine(line)
				if err == nil {
					nodelistDate = date
					dayNumber = dayNum
					headerParsed = true
					if p.verbose {
						fmt.Printf("  Header parsing successful: %s (Day %d, CRC %d)\n",
							nodelistDate.Format("2006-01-02"), dayNumber, fileCRC)
					}
				}
			}
			continue
		}

		// Skip other comment lines
		if strings.HasPrefix(line, ";") {
			continue
		}

		// Detect format on first node line
		if firstNodeLine == "" && !strings.HasPrefix(line, ";") {
			firstNodeLine = line
			p.DetectedFormat = detectFormat(line, firstNodeLine)
			if p.verbose {
				fmt.Printf("Detected format: %v\n", p.DetectedFormat)
			}
		}

		// Inline point line: attach to the immediately preceding node
		if p.CollectPoints {
			if fields := strings.Split(line, ","); strings.EqualFold(strings.TrimSpace(fields[0]), "Point") {
				if len(nodes) == 0 {
					if p.verbose {
						fmt.Printf("Warning: Point line %d in %s before any node line, skipped\n", lineNum, filepath.Base(filePath))
					}
					continue
				}
				point, perr := p.parsePointFields(fields)
				if perr != nil {
					if p.verbose {
						fmt.Printf("Warning: Failed to parse point line %d in %s: %v\n", lineNum, filepath.Base(filePath), perr)
					}
					continue
				}
				boss := &nodes[len(nodes)-1]
				point.Zone = boss.Zone
				point.Net = boss.Net
				point.Node = boss.Node
				point.RawLine = rawLine
				key := fmt.Sprintf("%d:%d/%d.%d", point.Zone, point.Net, point.Node, point.PointNum)
				if existing, ok := pointDupTracker[key]; ok {
					point.ConflictSequence = len(existing)
					point.HasConflict = true
					for _, idx := range existing {
						points[idx].HasConflict = true
					}
					pointDupTracker[key] = append(existing, len(points))
				} else {
					pointDupTracker[key] = []int{len(points)}
				}
				points = append(points, *point)
				continue
			}
		}

		// Parse node line
		node, err := p.parseLine(line, nodelistDate, dayNumber, filePath)
		if err != nil {
			if p.verbose {
				fmt.Printf("Warning: Failed to parse line %d in %s: %v\n", lineNum, filepath.Base(filePath), err)
			}
			continue // Skip malformed lines
		}

		if node != nil {
			p.trackDuplicates(node, &nodes, &duplicateStats, lineNum, filePath)
			nodes = append(nodes, *node)
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, nil, time.Time{}, 0, 0, NewFileError(filePath, "read", "error reading file", err)
	}

	return nodes, points, nodelistDate, dayNumber, fileCRC, nil
}

// trackDuplicates checks for and tracks duplicate node entries within a file.
func (p *Parser) trackDuplicates(node *database.Node, nodes *[]database.Node, stats *struct {
	totalDuplicates int
	conflictGroups  int
}, lineNum int, filePath string) {
	nodeKey := fmt.Sprintf("%d:%d/%d", node.Zone, node.Net, node.Node)

	if existingIndices, exists := p.nodeTracker[nodeKey]; exists {
		// This is a duplicate - handle conflict tracking
		if p.verbose {
			fmt.Printf("  DUPLICATE DETECTED: Node %s appears multiple times in %s (line %d)\n",
				nodeKey, filePath, lineNum)
			fmt.Printf("    Previous occurrences at indices: %v\n", existingIndices)
			fmt.Printf("    System Name: '%s', Location: '%s'\n", node.SystemName, node.Location)
		}

		// Set conflict sequence for this duplicate
		node.ConflictSequence = len(existingIndices)
		node.HasConflict = true

		// Mark all previous occurrences as having conflicts
		for _, idx := range existingIndices {
			(*nodes)[idx].HasConflict = true
		}

		stats.totalDuplicates++
		if len(existingIndices) == 1 {
			// First duplicate for this node
			stats.conflictGroups++
		}

		// Add current index to tracker
		p.nodeTracker[nodeKey] = append(existingIndices, len(*nodes))
	} else {
		// First occurrence - add to tracker
		p.nodeTracker[nodeKey] = []int{len(*nodes)}
	}
}

// printParseResults prints a summary of the parsing results.
func (p *Parser) printParseResults(filePath string, nodeCount int, nodelistDate time.Time, dayNumber int) {
	fmt.Printf("Parsed %d nodes from %s (Format: %v)\n", nodeCount, filepath.Base(filePath), p.DetectedFormat)
	fmt.Printf("  File: %s\n", filePath)
	fmt.Printf("  Date: %s (Day %d)\n", nodelistDate.Format("2006-01-02"), dayNumber)

	// Count conflicts
	conflictCount := 0
	duplicateGroups := make(map[string]bool)
	for key, indices := range p.nodeTracker {
		if len(indices) > 1 {
			duplicateGroups[key] = true
			conflictCount += len(indices) - 1
		}
	}

	if conflictCount > 0 {
		fmt.Printf("  ⚠️  DUPLICATES FOUND: %d duplicate entries across %d nodes\n",
			conflictCount, len(duplicateGroups))
		fmt.Printf("     These duplicates have been preserved with conflict tracking\n")
	} else {
		fmt.Printf("  ✓ No duplicate node addresses found in this file\n")
	}
}
