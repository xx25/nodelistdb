package main

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"runtime/pprof"
	"sort"
	"strings"
	"sync"

	"github.com/nodelistdb/internal/parser"
)

// What the importer would do with a file.
const (
	dispImport           = "import"
	dispEmpty            = "empty"             // nodelist: parsed, no nodes ("No nodes found in file")
	dispSkipDate         = "skip:date-taken"   // an earlier file of the run already holds this date
	dispError            = "error"             // the parser returned an error
	dispQuarantineSource = "quarantine:source" // pointlist: series not derivable from the filename
	dispQuarantineDetect = "quarantine:detect" // pointlist: format not detectable
	dispRefuseNoDate     = "refuse:no-date"    // pointlist: no issue date
	dispRefuseNoPoints   = "refuse:no-points"  // pointlist: zero points without -force
	dispIgnored          = "ignored"           // cmd/parser does not pick the file up
	manifestVersion      = 1
	defaultCharsets      = "r45=cp866,r46=cp866,r50=cp866" // POINTLIST.md: the cyrillic regions
	defaultPointCharset  = "cp437"
)

// settings are the choices a manifest was made under. Two manifests made
// under different settings do not compare.
type settings struct {
	Manifest int               `json:"manifest"`
	Charsets map[string]string `json:"pointlist_charsets"`
	Only     string            `json:"only,omitempty"`
}

// row is one archive file in the manifest.
type row struct {
	Path        string `json:"path"`
	Kind        string `json:"kind"`
	Network     string `json:"network,omitempty"`
	Disposition string `json:"disposition"`
	FirstHolder string `json:"first_holder,omitempty"` // skip:date-taken: the file that took the date
	Error       string `json:"error,omitempty"`        // error class: open, gzip, read, detect, parse
	ErrorText   string `json:"error_text,omitempty"`

	Date string `json:"date,omitempty"`
	Day  int    `json:"day,omitempty"`
	// Nodelists: the date the first node row carries, "none" when it has
	// none. Rows are stamped with the header date as it stood when their line
	// was read, so a file without a header yields undated rows even though
	// the file's own date is then taken from its name; and it is this date,
	// not the file's, that the importer's "already imported" check asks about.
	NodeDate string `json:"first_node_date,omitempty"`
	CRC      int    `json:"declared_crc,omitempty"` // as the parser reads it from the header
	Format   string `json:"format,omitempty"`

	// Nodelists: data lines are counted here, apart from the parser, so that
	// lines the parser drops without a word still leave a trace.
	DataLines int    `json:"data_lines,omitempty"`
	Dropped   int    `json:"dropped_lines,omitempty"` // data lines that became neither node nor point
	PreZone   int    `json:"nodes_before_first_zone,omitempty"`
	Nodes     int    `json:"nodes,omitempty"`
	NodeHash  string `json:"node_hash,omitempty"`

	Points    int    `json:"points,omitempty"`
	PointHash string `json:"point_hash,omitempty"`

	// Pointlists.
	Source        string   `json:"source,omitempty"`
	SourceBy      string   `json:"source_by,omitempty"` // filename | directory
	DirSource     string   `json:"dir_source,omitempty"`
	Priority      int      `json:"source_priority,omitempty"`
	Charset       string   `json:"charset,omitempty"`
	Year          int      `json:"year,omitempty"`
	Bosses        int      `json:"bosses,omitempty"`
	SkippedLines  int      `json:"skipped_lines,omitempty"`
	SkippedBosses int      `json:"skipped_bosses,omitempty"`
	Warnings      []string `json:"warnings,omitempty"`
}

func formatName(f parser.NodelistFormat) string {
	switch f {
	case parser.Format1984:
		return "1984"
	case parser.Format1986:
		return "1986"
	case parser.Format1990:
		return "1990"
	case parser.Format2000:
		return "2000"
	case parser.Format2020:
		return "2020"
	}
	return fmt.Sprintf("format-%d", int(f))
}

// errorClass names what failed: the parser's own operation tag where it gives
// one, "parse" otherwise.
func errorClass(err error) string {
	var fe *parser.FileError
	if errors.As(err, &fe) {
		return fe.Op
	}
	return "parse"
}

// countDataLines counts the lines of a nodelist that are neither blank nor
// comment, reading the file the way the parser does (gzip by extension, stop
// at Ctrl-Z, lines up to 1 MiB). It shares no code with the parser on
// purpose: it is the denominator the parser's output is measured against.
func countDataLines(path string) (int, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer file.Close()

	var reader io.Reader = file
	if strings.HasSuffix(strings.ToLower(path), ".gz") {
		gz, err := gzip.NewReader(file)
		if err != nil {
			return 0, err
		}
		defer gz.Close()
		reader = io.LimitReader(gz, parser.MaxDecompressedSize)
	}

	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	lines := 0
	for scanner.Scan() {
		raw := scanner.Text()
		if strings.Contains(raw, "\x1a") {
			break
		}
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, ";") {
			continue
		}
		lines++
	}
	return lines, scanner.Err()
}

// newNodelistParser sets a nodelist parser up as cmd/parser does.
func newNodelistParser() *parser.Parser {
	p := parser.NewAdvanced(false)
	p.CollectPoints = true
	return p
}

// parseNodelist runs one nodelist through the parser as cmd/parser does: the
// network's name stamped on, inline points collected. The nightly sync starts
// one process per file, so a parser fresh for the file (shared == nil) is
// what it sees. A bulk import walks a directory with one parser, and so does
// each worker of the concurrent path; passing the parser the previous file
// went through reproduces that, and the rows must come out the same.
func parseNodelist(f archiveFile, shared *parser.Parser) (*parser.ParseResult, parser.NodelistFormat, error) {
	p := shared
	if p == nil {
		p = newNodelistParser()
	}
	p.SetDomain(f.Network)
	result, err := p.ParseFileWithCRC(f.Path)
	return result, p.DetectedFormat, err
}

func goldenNodelist(f archiveFile, shared *parser.Parser) row {
	r := row{Path: f.Path, Kind: f.Kind, Network: f.Network}

	result, format, err := parseNodelist(f, shared)
	if err != nil {
		r.Disposition = dispError
		r.Error = errorClass(err)
		r.ErrorText = err.Error()
		return r
	}

	r.Date = day(result.NodelistDate)
	r.Day = result.DayNumber
	r.CRC = int(result.FileCRC)

	if lines, err := countDataLines(f.Path); err == nil {
		r.DataLines = lines
		r.Dropped = lines - len(result.Nodes) - len(result.Points)
		if lines > 0 {
			r.Format = formatName(format)
		}
	}

	nodes := newRowHasher()
	sawZone := false
	for i := range result.Nodes {
		n := &result.Nodes[i]
		if n.NodeType == "Zone" {
			sawZone = true
		}
		if !sawZone {
			r.PreZone++
		}
		visitNode(n, nodes)
		nodes.endRow()
	}
	r.Nodes = len(result.Nodes)
	r.NodeHash = nodes.sum()

	points := newRowHasher()
	for i := range result.Points {
		visitPoint(&result.Points[i], points)
		points.endRow()
	}
	r.Points = len(result.Points)
	r.PointHash = points.sum()

	r.Disposition = dispImport
	if len(result.Nodes) == 0 {
		r.Disposition = dispEmpty
		return r
	}
	r.NodeDate = "none"
	if first := result.Nodes[0].NodelistDate; !first.IsZero() {
		r.NodeDate = day(first)
	}
	return r
}

// pointlistParser sets a pointlist parser up as cmd/parser's
// importPointlistFile does. The series comes from the filename family; a file
// whose name gives none is parsed under its directory's name, which is how the
// weekly sync imports (it passes -list-source), and says so in source_by.
func pointlistParser(f archiveFile, charsets map[string]string, r *row) (*parser.PointlistParser, bool) {
	source, priority, derived := parser.DerivePointlistSource(f.Path)
	r.DirSource = f.DirSource
	r.SourceBy = "filename"
	if !derived {
		if f.DirSource == "" {
			return nil, false
		}
		source, priority = f.DirSource, parser.SourcePriorityRegional
		r.SourceBy = "directory"
	}
	charset := charsets[source]
	if charset == "" {
		charset = defaultPointCharset
	}
	r.Source, r.Priority, r.Charset, r.Year = source, int(priority), charset, f.DirYear

	pp := parser.NewPointlistParser(false)
	pp.SetDomain(f.Network)
	pp.ListSource = source
	pp.SourcePriority = priority
	pp.Format = parser.PointlistFormatAuto
	pp.Year = f.DirYear
	pp.DefaultZone = 2
	pp.Charset = charset
	return pp, true
}

func goldenPointlist(f archiveFile, charsets map[string]string) row {
	r := row{Path: f.Path, Kind: f.Kind, Network: f.Network}

	pp, ok := pointlistParser(f, charsets, &r)
	if !ok {
		r.Disposition = dispQuarantineSource
		return r
	}

	result, err := pp.ParseFile(f.Path)
	if err != nil {
		r.Error = errorClass(err)
		r.ErrorText = err.Error()
		r.Disposition = dispError
		if r.Error == "detect" {
			r.Disposition = dispQuarantineDetect
		}
		return r
	}

	r.Date = day(result.PointlistDate)
	r.Day = result.DayNumber
	r.Format = result.SourceFormat
	r.Bosses = result.BossCount
	r.SkippedLines = result.SkippedLines
	r.SkippedBosses = result.SkippedBosses
	r.Warnings = result.Warnings

	points := newRowHasher()
	for i := range result.Points {
		visitPoint(&result.Points[i], points)
		points.endRow()
	}
	r.Points = len(result.Points)
	r.PointHash = points.sum()

	// The order of these checks is importPointlistFile's; the date gate sits
	// between them and is applied afterwards, in walk order.
	switch {
	case result.PointlistDate.IsZero():
		r.Disposition = dispRefuseNoDate
	case len(result.Points) == 0:
		r.Disposition = dispRefuseNoPoints
	default:
		r.Disposition = dispImport
	}
	return r
}

// applyDateGates replays the importer's "already imported" checks: a nodelist
// is skipped when its (network, date) is taken (IsNodelistProcessed), a
// pointlist when its (network, series, date) is (IsPointlistImported). Which
// file gets there first is a property of the archive and of the dates the
// parser reads, so it belongs in the golden.
//
// Nodelists are taken in walk order. Pointlists were not imported in that
// order: the bulk import took every region's boss-family lists first and the
// fakenet and combined lists afterwards, as gap-fillers for dates no boss list
// covers (POINTLIST.md, "Importing"). The archive no longer has the
// directories that told the two apart, so the format the parser detected
// stands in for them.
//
// Two things the importer also does are left out because they depend on what
// the database holds, not on the parser: the pointlist shrink check, and the
// inline points of a nodelist, which have a gate of their own.
func applyDateGates(rows []row) {
	taken := make(map[string]string)
	claim := func(r *row, key string) {
		if first, ok := taken[key]; ok {
			r.Disposition = dispSkipDate
			r.FirstHolder = first
			return
		}
		if r.Disposition == dispImport {
			taken[key] = r.Path
		}
	}

	for i := range rows {
		r := &rows[i]
		if r.Kind != kindNodelist || r.Disposition != dispImport {
			continue
		}
		// The importer only asks when the first node carries a real date.
		if r.NodeDate == "none" || r.NodeDate < "1901" {
			continue
		}
		claim(r, "n|"+r.Network+"|"+r.NodeDate)
	}

	gapFiller := func(r *row) bool {
		return r.Format == parser.PointlistFormatPoint || r.Format == parser.PointlistFormatFakenet
	}
	for _, fillers := range []bool{false, true} {
		for i := range rows {
			r := &rows[i]
			// The gate is asked before the zero-points check.
			if r.Kind != kindPointlist || (r.Disposition != dispImport && r.Disposition != dispRefuseNoPoints) {
				continue
			}
			if gapFiller(r) != fillers {
				continue
			}
			claim(r, "p|"+r.Network+"|"+r.Source+"|"+r.Date)
		}
	}
}

func parseCharsets(spec string) (map[string]string, error) {
	charsets := make(map[string]string)
	for _, pair := range strings.Split(spec, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		source, charset, ok := strings.Cut(pair, "=")
		if !ok || source == "" || charset == "" {
			return nil, fmt.Errorf("-charsets: %q is not source=charset", pair)
		}
		charsets[source] = charset
	}
	return charsets, nil
}

// openArchive moves into the archive root and lists it.
func openArchive(root, only string) ([]archiveFile, error) {
	if root == "" {
		return nil, errors.New("-root is required")
	}
	if err := os.Chdir(root); err != nil {
		return nil, err
	}
	files, err := walkArchive()
	if err != nil {
		return nil, err
	}
	if only == "" {
		return files, nil
	}
	re, err := regexp.Compile(only)
	if err != nil {
		return nil, fmt.Errorf("-only: %w", err)
	}
	kept := files[:0]
	for _, f := range files {
		if re.MatchString(f.Path) {
			kept = append(kept, f)
		}
	}
	return kept, nil
}

func cmdRun(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	root := fs.String("root", "", "archive root")
	out := fs.String("out", "", "manifest file (default: standard output)")
	workers := fs.Int("workers", 3, "files parsed at once")
	only := fs.String("only", "", "restrict to paths matching this regular expression")
	reuse := fs.Bool("reuse", false, "give each worker one nodelist parser for all its files, as a bulk import does; the manifest must equal a run without it")
	charsetSpec := fs.String("charsets", defaultCharsets, "pointlist charset per series, source=charset,...; others are "+defaultPointCharset)
	cpuProfile := fs.String("cpuprofile", "", "write a CPU profile here")
	_ = fs.Parse(args) // ExitOnError: it does not return on failure

	if *cpuProfile != "" {
		file, err := os.Create(*cpuProfile)
		if err != nil {
			return err
		}
		defer file.Close()
		if err := pprof.StartCPUProfile(file); err != nil {
			return err
		}
		defer pprof.StopCPUProfile()
	}

	if err := checkCoverage(); err != nil {
		return err
	}
	charsets, err := parseCharsets(*charsetSpec)
	if err != nil {
		return err
	}
	// A batch job over files that are parsed whole and dropped: trade memory
	// for fewer collections.
	debug.SetGCPercent(400)

	// Resolve the output before leaving the working directory, and do not
	// touch it yet: the manifest is written beside it and moved into place
	// only when it is whole, so a mistyped -root cannot empty a baseline.
	outPath := ""
	if *out != "" {
		abs, err := filepath.Abs(*out)
		if err != nil {
			return err
		}
		outPath = abs
	}

	files, err := openArchive(*root, *only)
	if err != nil {
		return err
	}

	var sink io.Writer = os.Stdout
	var tmp *os.File
	if outPath != "" {
		tmp, err = os.CreateTemp(filepath.Dir(outPath), filepath.Base(outPath)+".*.tmp")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name()) // a no-op once it has been renamed
		sink = tmp
	}

	rows := make([]row, len(files))
	jobs := make(chan int)
	var wg sync.WaitGroup
	var done sync.Mutex
	finished := 0
	for w := 0; w < max(*workers, 1); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var shared *parser.Parser
			if *reuse {
				shared = newNodelistParser()
			}
			for i := range jobs {
				f := files[i]
				switch f.Kind {
				case kindNodelist:
					rows[i] = goldenNodelist(f, shared)
				case kindPointlist:
					rows[i] = goldenPointlist(f, charsets)
				default:
					rows[i] = row{Path: f.Path, Kind: f.Kind, Network: f.Network, Disposition: dispIgnored}
				}
				done.Lock()
				finished++
				if finished%1000 == 0 {
					fmt.Fprintf(os.Stderr, "  %d/%d files\n", finished, len(files))
				}
				done.Unlock()
			}
		}()
	}
	for i := range files {
		jobs <- i
	}
	close(jobs)
	wg.Wait()

	applyDateGates(rows)

	w := bufio.NewWriter(sink)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(settings{Manifest: manifestVersion, Charsets: charsets, Only: *only}); err != nil {
		return err
	}
	for i := range rows {
		if err := enc.Encode(&rows[i]); err != nil {
			return err
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if tmp != nil {
		if err := tmp.Close(); err != nil {
			return err
		}
		if err := os.Rename(tmp.Name(), outPath); err != nil {
			return err
		}
	}

	summarise(os.Stderr, rows)
	return nil
}

// summarise prints file counts by kind and disposition.
func summarise(w io.Writer, rows []row) {
	counts := make(map[string]int)
	nodes, points := 0, 0
	for i := range rows {
		counts[rows[i].Kind+" "+rows[i].Disposition]++
		if rows[i].Disposition == dispImport {
			nodes += rows[i].Nodes
			points += rows[i].Points
		}
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Fprintf(w, "%d files\n", len(rows))
	for _, k := range keys {
		fmt.Fprintf(w, "  %-32s %d\n", k, counts[k])
	}
	fmt.Fprintf(w, "rows in imported files: %d nodes, %d points\n", nodes, points)
}

func cmdList(args []string) error {
	fs := flag.NewFlagSet("list", flag.ExitOnError)
	root := fs.String("root", "", "archive root")
	kind := fs.String("kind", "", "only files of this kind: nodelist, pointlist, ignored")
	only := fs.String("only", "", "restrict to paths matching this regular expression")
	_ = fs.Parse(args) // ExitOnError: it does not return on failure

	files, err := openArchive(*root, *only)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(os.Stdout)
	for _, f := range files {
		if *kind != "" && f.Kind != *kind {
			continue
		}
		if *kind != "" {
			fmt.Fprintln(w, f.Path)
		} else {
			fmt.Fprintf(w, "%s\t%s\t%s\n", f.Kind, f.Network, f.Path)
		}
	}
	return w.Flush()
}

func cmdDetail(args []string) error {
	fs := flag.NewFlagSet("detail", flag.ExitOnError)
	root := fs.String("root", "", "archive root")
	charsetSpec := fs.String("charsets", defaultCharsets, "pointlist charset per series")
	_ = fs.Parse(args) // ExitOnError: it does not return on failure
	if fs.NArg() != 1 {
		return errors.New("detail takes one path, relative to the root")
	}
	if err := checkCoverage(); err != nil {
		return err
	}
	charsets, err := parseCharsets(*charsetSpec)
	if err != nil {
		return err
	}
	files, err := openArchive(*root, "")
	if err != nil {
		return err
	}

	want := fs.Arg(0)
	for _, f := range files {
		if f.Path != want {
			continue
		}
		w := bufio.NewWriter(os.Stdout)
		defer w.Flush()
		var printer rowPrinter
		switch f.Kind {
		case kindNodelist:
			result, _, err := parseNodelist(f, nil)
			if err != nil {
				return err
			}
			for i := range result.Nodes {
				visitNode(&result.Nodes[i], &printer)
				fmt.Fprintln(w, printer.line("node"))
			}
			for i := range result.Points {
				visitPoint(&result.Points[i], &printer)
				fmt.Fprintln(w, printer.line("point"))
			}
		case kindPointlist:
			var r row
			pp, ok := pointlistParser(f, charsets, &r)
			if !ok {
				return fmt.Errorf("%s: series not derivable", f.Path)
			}
			result, err := pp.ParseFile(f.Path)
			if err != nil {
				return err
			}
			for i := range result.Points {
				visitPoint(&result.Points[i], &printer)
				fmt.Fprintln(w, printer.line("point"))
			}
		default:
			return fmt.Errorf("%s: not a file the importer reads", f.Path)
		}
		return nil
	}
	return fmt.Errorf("%s: not in the archive", want)
}
