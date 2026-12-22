package parser

import (
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nodelistdb/internal/database"
	"github.com/nodelistdb/internal/flags"
	"github.com/xx25/go-nodelist"
)

// NodelistFormat represents different historical nodelist formats
type NodelistFormat int

const (
	Format1986 NodelistFormat = iota // flags with a colon after them: XP:, MO:, WK:
	Format1990                       // XA, MO, basic flags
	Format2000                       // Internet flags introduced
	Format2020                       // Modern complex flags
	Format1984                       // before the comma format (early.go)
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
	ModernFlagMap  map[string]flags.ParserFlagInfo

	// Reusable maps to reduce allocations (performance optimization)
	nodeTracker map[string][]int // key: "zone:net/node", value: slice of indices
}

// New creates a new parser instance with default configuration.
func New(verbose bool) *Parser {
	return &Parser{
		verbose:       verbose,
		ModernFlagMap: flags.GetParserFlagMap(),

		// Initialize reusable maps with reasonable starting capacity
		nodeTracker: make(map[string][]int, 1000),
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

	if p.verbose {
		fmt.Printf("Parsing file: %s\n", filepath.Base(filePath))
	}

	// Estimate node count for slice pre-allocation
	estimatedNodes := p.estimateNodeCount(filePath)

	// The zone and net of entries before the first Zone line: the lists of
	// 1986 are zone 1's, and a later list without a Zone line is a part of
	// zone 2's.
	zone := 1
	if year := p.extractYearFromPath(filePath); year >= 1987 {
		zone = 2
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
	nodes, points, nodelistDate, dayNumber, fileCRC, err := p.parseFileContent(reader, filePath, zone, estimatedNodes)
	if err != nil {
		return nil, err
	}

	// No entry at all: it may be a list from before the format this reads
	if len(nodes) == 0 && len(points) == 0 {
		early, err := p.parseEarlyList(filePath)
		if err != nil {
			return nil, err
		}
		if early != nil {
			p.DetectedFormat = Format1984
			nodes, fileCRC = early.nodes, early.crc
			nodelistDate, dayNumber = early.date, early.date.YearDay()
		}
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

// parseFileContent reads a nodelist and turns its entries into nodes. The
// form of the file, its header and the zone, region and net an entry stands
// in are the shared reader's business; what is stored of an entry is ours.
func (p *Parser) parseFileContent(reader io.Reader, filePath string, zone, estimatedNodes int) ([]database.Node, []database.Point, time.Time, int, uint16, error) {
	// Pre-allocate nodes slice with estimated capacity for better performance
	nodes := make([]database.Node, 0, estimatedNodes)
	list := nodelist.NewReader(reader, zone, zone, nodelist.ReaderOptions{Year: yearlessHeaderYear})
	dated, first := false, true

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

	for list.Next() {
		entry := list.Entry()
		line := strings.TrimSpace(entry.Raw)

		if header := list.Header(); p.verbose && !dated && !header.Date.IsZero() {
			dated = true
			fmt.Printf("  Header parsing successful: %s (Day %d, CRC %d)\n",
				header.Date.Format("2006-01-02"), header.Day, header.CRC)
		}

		// Detect format on the first data line
		if first {
			first = false
			p.DetectedFormat = detectFormat(line, line)
			if p.verbose {
				fmt.Printf("Detected format: %v\n", p.DetectedFormat)
			}
		}

		// Inline point line: attach to the immediately preceding node
		if p.CollectPoints {
			if fields := strings.Split(line, ","); strings.EqualFold(strings.TrimSpace(fields[0]), "Point") {
				if len(nodes) == 0 {
					if p.verbose {
						fmt.Printf("Warning: Point line %d in %s before any node line, skipped\n", entry.Line, filepath.Base(filePath))
					}
					continue
				}
				point, perr := p.parsePointFields(fields)
				if perr != nil {
					if p.verbose {
						fmt.Printf("Warning: Failed to parse point line %d in %s: %v\n", entry.Line, filepath.Base(filePath), perr)
					}
					continue
				}
				boss := &nodes[len(nodes)-1]
				point.Zone = boss.Zone
				point.Net = boss.Net
				point.Node = boss.Node
				point.RawLine = entry.Raw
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

		if entry.Err != nil {
			if p.verbose {
				fmt.Printf("Warning: Failed to parse line %d in %s: %v\n", entry.Line, filepath.Base(filePath), entry.Err)
			}
			continue // Skip malformed lines
		}

		node := p.nodeOf(entry, list.Header())
		p.trackDuplicates(&node, &nodes, &duplicateStats, entry.Line, filePath)
		nodes = append(nodes, node)
	}

	if err := list.Err(); err != nil {
		return nil, nil, time.Time{}, 0, 0, NewFileError(filePath, "read", "error reading file", err)
	}

	header := list.Header()
	return nodes, points, header.Date, header.Day, header.CRC, nil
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
