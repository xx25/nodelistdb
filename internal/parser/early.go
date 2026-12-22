package parser

import (
	"bytes"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nodelistdb/internal/database"
	"github.com/xx25/go-nodelist"
)

// The FidoNet lists from before the comma-separated format of FTS-5000, in
// the four layouts that survive:
//
//	fidolist   Nov 1984 - Jan 1985  "FIDOLIST", written for people:
//	           *34. Board  City, ST Some Sysop     (555)-555-0134 5p - 8a WE
//	columns    Feb 1985             NODELIST.nnn as Fido itself read it:
//	           034     25  1200    Board           1-555-555-0134    City.......ST
//	dialled    May 1985             the same after its owner's NODELIST.EXE,
//	           which put the name of a state in place of the area code:
//	           0034  35 1200 Board                       STATE555-0134 City.......ST
//	printout   June 1986            a listing printed from the comma format
//
// ParseFileWithCRC comes here only with a file the ordinary reader found no
// entry in, so no list it can read is read differently.
//
// These are a handful of known files, not a format others will write. So the
// reader takes nothing it does not recognise, and no list but those in
// earlyLists, with every node they have. The importer would otherwise store
// part of a list, and its date would then count as imported.

// earlyLists are the lists known, by date, and how many nodes each has.
var earlyLists = map[string]int{
	"1984-11-09": 105, "1984-11-23": 115, "1984-12-07": 132, "1984-12-28": 143, "1985-01-04": 148, // fidolist
	"1985-02-08": 174,  // columns
	"1985-05-16": 266,  // dialled
	"1986-06-13": 1003, // printout
}

// maxEarlySize is more than any of these lists comes near.
const maxEarlySize = 1 << 20

// earlyList is what is read of an early list.
type earlyList struct {
	date  time.Time
	crc   uint16
	nodes []database.Node
}

// parseEarlyList reads the file if it is one of the early lists. It returns
// nil if it is not, and an error if it is one but damaged or misnamed.
func (p *Parser) parseEarlyList(filePath string) (*earlyList, error) {
	if p.domain != "" && p.domain != database.DefaultDomain {
		return nil, nil
	}
	lines, endMark, err := p.readEarlyLines(filePath)
	if err != nil {
		return nil, err
	}

	var list *earlyList
	switch first := firstText(lines); {
	case hasLine(lines, fidolistTitle):
		list, err = p.readFidolist(filePath, lines)
	case hasLine(lines, columnsDate):
		list, err = p.readColumns(filePath, lines)
	case strings.HasPrefix(first, "Fido BBS listing as of "):
		list, err = p.readPrintout(filePath, lines)
	case dialledEntry.MatchString(first):
		list, err = p.readDialled(filePath, lines, endMark)
	default:
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	date := list.date.Format(time.DateOnly)
	if list.date.IsZero() {
		return nil, earlyError(filePath, "the list gives no date")
	}
	if want, known := earlyLists[date]; !known {
		return nil, earlyError(filePath, "no list of %s is known; it has %d nodes, to be checked and added to earlyLists", date, len(list.nodes))
	} else if len(list.nodes) != want {
		return nil, earlyError(filePath, "%d nodes, and the list of %s has %d: this copy is damaged", len(list.nodes), date, want)
	}
	// A wrong name is a wrong date in the archive, whatever the list says.
	if name, ok := nodelist.ReadFileName(filepath.Base(filePath)); ok && name.Day != list.date.YearDay() {
		return nil, earlyError(filePath, "the list is of day %d (%s), its name says day %d",
			list.date.YearDay(), date, name.Day)
	}

	stats := struct {
		totalDuplicates int
		conflictGroups  int
	}{}
	nodes := make([]database.Node, 0, len(list.nodes))
	for i := range list.nodes {
		node := list.nodes[i]
		node.NodelistDate, node.DayNumber = list.date, list.date.YearDay()
		p.trackDuplicates(&node, &nodes, &stats, 0, filePath)
		nodes = append(nodes, node)
	}
	list.nodes = nodes
	return list, nil
}

// readEarlyLines returns the lines of a file up to a ^Z, and whether it has
// one. A file too large to be an early list gives no lines.
func (p *Parser) readEarlyLines(filePath string) (lines []string, endMark bool, err error) {
	reader, closeFunc, err := p.openFileReader(filePath)
	if err != nil {
		return nil, false, err
	}
	defer closeFunc()
	data, err := io.ReadAll(io.LimitReader(reader, maxEarlySize+1))
	if err != nil {
		return nil, false, NewFileError(filePath, "read", "error reading file", err)
	}
	if len(data) > maxEarlySize {
		return nil, false, nil
	}
	data, _, endMark = bytes.Cut(data, []byte{0x1a})
	lines = strings.Split(sanitizeUTF8(string(data)), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(strings.TrimLeft(lines[i], "\f"), "\r\f \t")
	}
	return lines, endMark, nil
}

// readFidolist reads the list written for people.
func (p *Parser) readFidolist(filePath string, lines []string) (*earlyList, error) {
	const lastLine = "Please send updates, corrections, additions to Fido #51."
	list := &earlyList{}
	began, legend, ended := false, false, false
	removed := false // the entry read last is of a node taken out of the net
	for i, line := range lines {
		text := strings.TrimSpace(line)
		entry := fidolistEntry.FindStringSubmatch(line)
		switch {
		case text == "":
		case ended:
			return nil, NewParseError(filePath, i+1, "text after the end of the list")
		case text == lastLine:
			ended = true
		case began && fidolistLegend.MatchString(text):
			legend = true
		case entry != nil && !legend:
			began = true
			number, board, phone, note := atoi(entry[1]), entry[2], entry[3], entry[4]
			if removed = phone == "-REMOVED-"; removed {
				continue
			}
			name, location, sysop, ok := splitBoard(board)
			if !ok {
				return nil, NewParseError(filePath, i+1, fmt.Sprintf("no state or country in %q", board))
			}
			node := p.netlessNode(number, phone, text)
			node.SystemName, node.Location, node.SysopName = name, location, sysop
			// "All are 24 hrs 300/1200 baud except as noted", and none is.
			node.MaxSpeed = 1200
			// The hours stay in the line. Later lists have flags for them,
			// but this one does not write any; RE is a code of its legend.
			if fidolistRestricted.MatchString(note) {
				node.Flags, node.InternetConfig = p.parseFlagsWithConfig("RE")
			}
			if node.NodeType == "Node" && strings.HasPrefix(strings.ToLower(note), "down temp") {
				node.NodeType = "Hold"
			}
			list.nodes = append(list.nodes, node)
		case !began:
			if m := fidolistDate.FindStringSubmatch(text); m != nil {
				date, err := time.Parse("02 Jan 06", m[1])
				if err != nil {
					return nil, NewParseErrorWithCause(filePath, i+1, "unreadable date", err)
				}
				list.date = date
			}
		case !legend && strings.HasPrefix(line, fidolistIndent):
			// What did not fit the line before: a second number, more hours,
			// or the rest of the sysop's name.
			if removed {
				continue
			}
			node := &list.nodes[len(list.nodes)-1]
			node.RawLine += "\n" + text
			if rest := sysopContinued[node.Node]; rest != "" && strings.HasPrefix(text, rest) {
				node.SysopName += "_" + underscored(rest)
			}
		default:
			return nil, NewParseError(filePath, i+1, fmt.Sprintf("not a line of this list: %q", text))
		}
	}
	if !ended {
		return nil, earlyError(filePath, "the list breaks off after %d entries: its closing line is missing", len(list.nodes))
	}
	return list, nil
}

var (
	// "*34. Board City, ST Some Sysop   (555)-555-0134 5p - 8a WE"; node 1
	// has no full stop, and one line begins with two.
	fidolistEntry = regexp.MustCompile(`^\s*(?:\.\.)?\s*(?:\*\*|[*#])?\s*(\d{1,3})(?:\.\s*|\s+)(\S.*?)\s*` +
		`(\(\d{3}\)-\d{3}-\d{4}|011\d+-\d+-\d+|-DOWN-|-REMOVED-|-UNPUBLISHED-)\s*(.*)$`)
	fidolistTitle      = regexp.MustCompile(`^\s*List of Fido Based Bulletin Board Systems$`)
	fidolistDate       = regexp.MustCompile(`^Updated (\d\d [A-Z][a-z]{2} \d\d) by Fido 51$`)
	fidolistLegend     = regexp.MustCompile(`^[*#]+ ?INDICATES `)
	fidolistRestricted = regexp.MustCompile(`(?:^|[ ,])RE(?:$|[ ,])`)
	// The state is the one landmark between a board's name and its sysop.
	fidolistPlace = regexp.MustCompile(`^(?:(.*?)[\s,]+)?(A[KLRZ]|C[AOT]|D[CE]|FL|GA|HI|I[ADLN]|K[SY]|LA|M[ADEINOST]|` +
		`N[CDEHJMVY]|O[HKR]|PA|RI|S[CD]|T[NX]|UT|V[AT]|W[AIVY]|ONT|INDONESIA|England|Sweden)\s+(\S.*)$`)
	fidolistSeeAlso = regexp.MustCompile(`\s*\([^()]*\)$`)
)

// fidolistIndent is less than any continuation line is indented by, and more
// than any entry.
const fidolistIndent = "                    "

// spacedNames are the boards whose name is written with a space. All others
// have none, by which the name is told from the city.
var spacedNames = []string{"Batie's Backyard", "World Control", "Don Quixote"}

// sysopContinued are the sysops whose name goes on in the next line, by node.
var sysopContinued = map[int]string{340: "Bob Linehan", 349: "Svensson", 351: "Kaemmerer"}

// splitBoard takes "Board City, ST Some Sysop" apart, and writes the parts
// as later lists do.
func splitBoard(text string) (name, location, sysop string, ok bool) {
	name, rest, _ := strings.Cut(text, " ")
	for _, spaced := range spacedNames {
		if after, found := strings.CutPrefix(text, spaced+" "); found {
			name, rest = spaced, after
		}
	}
	m := fidolistPlace.FindStringSubmatch(strings.TrimSpace(rest))
	if m == nil {
		return "", "", "", false
	}
	location = m[2]
	if m[1] != "" {
		location = underscored(m[1]) + "_" + m[2]
	}
	return underscored(name), location, underscored(fidolistSeeAlso.ReplaceAllString(m[3], "")), true
}

// readColumns reads NODELIST.nnn as Fido read it. Fido passed over a line
// with a semicolon before the number, so its node could not be called.
func (p *Parser) readColumns(filePath string, lines []string) (*earlyList, error) {
	const lastLine = ";Please direct all changes to this nodelist to Fido 51"
	list := &earlyList{}
	ended := false
	for i, line := range lines {
		m := columnsEntry.FindStringSubmatch(line)
		switch {
		case line == "":
		case ended:
			return nil, NewParseError(filePath, i+1, "text after the end of the list")
		case line == lastLine:
			ended = true
		case m != nil:
			node := p.netlessNode(atoi(m[2]), m[5], line)
			node.SystemName, node.Location = m[4], undotted(m[6])
			node.MaxSpeed = uint32(atoi(m[3]))
			if m[1] != "" && node.NodeType == "Node" {
				node.NodeType = "Hold"
			}
			list.nodes = append(list.nodes, node)
		case line[0] == ';':
			if m := columnsDate.FindStringSubmatch(line); m != nil {
				date, err := time.Parse("02 Jan 06", m[1])
				if err != nil {
					return nil, NewParseErrorWithCause(filePath, i+1, "unreadable date", err)
				}
				list.date = date
			}
		default:
			return nil, NewParseError(filePath, i+1, fmt.Sprintf("not a line of this list: %q", line))
		}
	}
	if !ended {
		return nil, earlyError(filePath, "the list breaks off after %d entries: its closing line is missing", len(list.nodes))
	}
	return list, nil
}

var (
	columnsEntry = regexp.MustCompile(`^(;?)(\d{3})\s+\d+\s+(\d+)\s+(\S+)\s+` +
		`(1-\d{3}-\d{3}-\d{4}|011-[\d-]+|-Unpublished-|-DOWN-)\s+(\S+)$`)
	columnsDate = regexp.MustCompile(`^;Node list updated (\d\d [A-Z][a-z]{2} \d\d) by Fido 51$`)
)

// dialledDate is the date of the one list known in its layout. The list does
// not say it: the file is of that day, and FidoNews 2-17 of 10 June 1985
// speaks of "the new node list (136)".
var dialledDate = time.Date(1985, time.May, 16, 0, 0, 0, 0, time.UTC)

// readDialled reads the list its owner had made ready for dialling. Where
// the name of a state stands for the area code, the code is restored for the
// nodes dialledAreaCodes has; the others keep the local number alone. The
// second column, what a call cost the owner, says nothing about the node.
func (p *Parser) readDialled(filePath string, lines []string, endMark bool) (*earlyList, error) {
	// The date has to come from the name, and there is only one it can be:
	// the area codes were found for this list and no other.
	name, ok := nodelist.ReadFileName(filepath.Base(filePath))
	if year := p.extractYearFromPath(filePath); !ok || !name.Date(year).Equal(dialledDate) {
		return nil, earlyError(filePath, "a list in this layout is known of 16 May 1985 only: it has to be named 1985/nodelist.136")
	}
	list := &earlyList{date: dialledDate}
	for i, line := range lines {
		if line == "" {
			continue
		}
		m := dialledEntry.FindStringSubmatch(line)
		if m == nil {
			return nil, NewParseError(filePath, i+1, fmt.Sprintf("not a line of this list: %q", line))
		}
		number, phone := atoi(m[1]), m[4]
		if local := dialledLocal.FindStringSubmatch(phone); local != nil {
			phone = local[1]
			if code := dialledAreaCodes[number]; code != "" {
				phone = "1-" + code + "-" + phone
			}
		}
		node := p.netlessNode(number, phone, line)
		node.SystemName, node.Location = m[3], undotted(m[5])
		node.MaxSpeed = uint32(atoi(m[2]))
		list.nodes = append(list.nodes, node)
	}
	if !endMark {
		return nil, earlyError(filePath, "the list breaks off after %d entries: its end mark is missing", len(list.nodes))
	}
	return list, nil
}

var (
	dialledEntry = regexp.MustCompile(`^(\d{4})\s+\d+\s+(\d+)\s+(\S+)\s+` +
		`([A-Z]+\d{3}-\d{4}|011-[\d-]+|!_Unpublished_Number)\s+(\S+)$`)
	dialledLocal = regexp.MustCompile(`^[A-Z]+(\d{3}-\d{4})$`)
)

// readPrintout reads the printed listing. It has regions and nets, and each
// field in a column of its own. An index of the regions and nets closes it,
// by which it is known to be whole.
func (p *Parser) readPrintout(filePath string, lines []string) (*earlyList, error) {
	list := &earlyList{}
	net := 1
	var region *int
	groups := map[string]bool{} // the regions and nets listed, "HOST 102"
	const entries, notes, index = 0, 1, 2
	part := entries
	for i, line := range lines {
		text := strings.TrimSpace(line)
		switch {
		case text == "" || strings.HasPrefix(line, "Type ") || strings.HasPrefix(line, "===="):
			continue
		case strings.HasPrefix(line, "Fido BBS listing as of "):
			// at the head of every page
			date, _, ok := nodelist.HeaderDate(line, 0)
			m := printoutCRC.FindStringSubmatch(line)
			if !ok || m == nil || (!list.date.IsZero() && !date.Equal(list.date)) {
				return nil, NewParseError(filePath, i+1, fmt.Sprintf("unexpected page heading %q", line))
			}
			crc, err := strconv.ParseUint(m[1], 10, 16)
			if err != nil {
				return nil, NewParseErrorWithCause(filePath, i+1, "unreadable checksum", err)
			}
			if !list.date.IsZero() && list.crc != uint16(crc) {
				return nil, NewParseError(filePath, i+1, fmt.Sprintf("another checksum than on the page before: %q", line))
			}
			list.date, list.crc = date, uint16(crc)
			continue
		case strings.HasPrefix(line, "Fido network index as of "):
			part = index
			continue
		case part == entries && strings.HasPrefix(line, "The following nodes have been excommunicated"):
			part = notes
			continue
		case part == notes, strings.HasPrefix(line, "-- "):
			continue
		}

		e, ok := readPrintoutLine(line)
		if !ok {
			return nil, NewParseError(filePath, i+1, fmt.Sprintf("not a line of this list: %q", line))
		}
		group := e.kind + " " + strconv.Itoa(e.number)
		if part == index {
			if !groups[group] {
				return nil, NewParseError(filePath, i+1, fmt.Sprintf("%s is in the index and not in the list", group))
			}
			delete(groups, group)
			continue
		}

		phone, nodeType := earlyPhone(e.phone)
		number := e.number
		switch e.kind {
		case "REGION":
			net, number, region, nodeType = e.number, 0, &e.number, "Region"
			groups[group] = true
		case "HOST":
			net, number, nodeType = e.number, 0, "Host"
			groups[group] = true
		}
		node := p.earlyNode(net, number, nodeType, phone, text)
		node.SystemName, node.Location, node.SysopName = e.name, e.location, e.sysop
		node.MaxSpeed = e.speed
		if region != nil {
			r := *region
			node.Region = &r
		}
		field := printoutFlags(e.flags)
		node.Flags, node.InternetConfig = p.parseFlagsWithConfig(field)
		node.ModemFlags = p.modemFlags(field)
		node.IsCM, node.IsMO = p.hasFlagNamed(node.Flags, "CM"), p.hasFlagNamed(node.Flags, "MO")
		list.nodes = append(list.nodes, node)
	}
	if part != index || len(groups) != 0 {
		return nil, earlyError(filePath, "the list breaks off after %d entries: its index lacks %d of the regions and nets listed",
			len(list.nodes), len(groups))
	}
	return list, nil
}

var printoutCRC = regexp.MustCompile(` -- Day number \d+ : (\d+) -- Page \d+$`)

// printoutLine is a line of the printout, its fields written as the comma
// format writes them.
type printoutLine struct {
	kind                  string // REGION, HOST or empty
	number                int
	name, location, sysop string
	phone                 string
	speed                 uint32
	flags                 string // as printed
}

// readPrintoutLine cuts a line at the columns its page heading names:
//
//	Type       Node Board's Name         Phone Number         City                      Sysop's Name         Baud Flags
func readPrintoutLine(line string) (printoutLine, bool) {
	const node, name, phone, city, sysop, baud = 11, 16, 37, 58, 84, 105
	if len(line) <= baud {
		return printoutLine{}, false
	}
	// Every field begins at its column, after a space. In a line that has lost
	// or gained a character they do not.
	for _, column := range []int{name, phone, city, sysop} {
		if line[column-1] != ' ' || line[column] == ' ' {
			return printoutLine{}, false
		}
	}
	if line[node-1] != ' ' || line[baud-1] != ' ' {
		return printoutLine{}, false
	}
	number, err := strconv.Atoi(strings.TrimSpace(line[node:name]))
	speed, flags, _ := strings.Cut(strings.TrimSpace(line[baud:]), " ")
	bps, speedErr := strconv.ParseUint(speed, 10, 32)
	kind := strings.TrimSpace(line[:node])
	if err != nil || speedErr != nil || (kind != "" && kind != "REGION" && kind != "HOST") {
		return printoutLine{}, false
	}
	return printoutLine{
		kind: kind, number: number,
		name: underscored(line[name:phone]), phone: strings.TrimSpace(line[phone:city]),
		location: underscored(line[city:sysop]), sysop: underscored(line[sysop:baud]),
		speed: uint32(bps), flags: strings.TrimSpace(flags),
	}, true
}

// printoutFlags gives back the flags field a printed one was made from. The
// printout has a space for the comma between two flags, and one for the
// underscore in a remark ("24_hrs"). A flag of the list's legend, "WK:5p-8a"
// or RE, stands alone; other words belong together, and so does everything
// in brackets.
func printoutFlags(printed string) string {
	var flags []string
	alone := true
	for word := range strings.FieldsSeq(printed) {
		last := len(flags) - 1
		if last >= 0 && strings.Count(flags[last], "(") > strings.Count(flags[last], ")") {
			flags[last] += "_" + word
			continue
		}
		code := printoutCode.MatchString(word)
		if alone || code {
			flags = append(flags, word)
		} else {
			flags[last] += "_" + word
		}
		alone = code
	}
	return strings.Join(flags, ",")
}

var printoutCode = regexp.MustCompile(`^(?:[A-Z]{2}:.*|RE)$`)

// netlessNode is a node of a list from before 12 June 1985, when FidoNet began
// to use net numbers. Until then a node had one number, and for the
// change-over every node was put in net 1 (FidoNews 2-10 and 2-17). So such a
// list is all 1:1/n: net 1 by that rule, zone 1 like the other lists that know
// no zones.
func (p *Parser) netlessNode(number int, printedPhone, line string) database.Node {
	phone, nodeType := earlyPhone(printedPhone)
	return p.earlyNode(1, number, nodeType, phone, line)
}

func (p *Parser) earlyNode(net, number int, nodeType, phone, line string) database.Node {
	domain := p.domain
	if domain == "" {
		domain = database.DefaultDomain
	}
	return database.Node{
		Zone: 1, Net: net, Node: number, Domain: domain,
		NodeType: nodeType, Phone: phone, Flags: []string{}, RawLine: strings.TrimSpace(line),
	}
}

// earlyPhone writes a phone number as the lists since 1986 do, country code
// first, and says what kind of node a word in its place makes.
func earlyPhone(printed string) (phone, nodeType string) {
	switch strings.ToLower(printed) {
	case "-unpublished-", "!_unpublished_number":
		return "-Unpublished-", "Pvt"
	case "-down-":
		return "", "Down"
	}
	if strings.HasPrefix(printed, "(") {
		return "1-" + strings.NewReplacer("(", "", ")", "").Replace(printed), "Node"
	}
	// 011 is what a caller in North America dials before a country code.
	if abroad, ok := strings.CutPrefix(printed, "011"); ok {
		return strings.TrimLeft(abroad, "0-"), "Node"
	}
	return printed, "Node"
}

func earlyError(filePath, format string, args ...any) error {
	return NewFileError(filePath, "early", fmt.Sprintf(format, args...), nil)
}

// firstText returns the first line that is not empty.
func firstText(lines []string) string {
	for _, line := range lines {
		if line != "" {
			return line
		}
	}
	return ""
}

// hasLine reports whether one of the first lines matches.
func hasLine(lines []string, pattern *regexp.Regexp) bool {
	return slices.ContainsFunc(lines[:min(10, len(lines))], pattern.MatchString)
}

// underscored writes a text the way a nodelist does, without spaces.
func underscored(text string) string {
	return strings.Join(strings.Fields(text), "_")
}

// undotted turns "San_Francisco..CA" into "San_Francisco_CA".
func undotted(city string) string {
	if first := strings.IndexByte(city, '.'); first >= 0 {
		if state := strings.TrimLeft(city[first:], "."); state != "" && !strings.Contains(state, ".") {
			return city[:first] + "_" + state
		}
	}
	return city
}

// atoi reads digits a pattern has matched.
func atoi(digits string) int {
	n, _ := strconv.Atoi(digits)
	return n
}
