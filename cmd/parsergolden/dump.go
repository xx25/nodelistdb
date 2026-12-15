package main

import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"flag"
	"os"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/nodelistdb/internal/database"
)

// The dump is this parser's reading of a nodelist in a form that owes nothing
// to this repository's types, so that a comparer outside the module can set it
// beside another FTS-5000 parser's reading of the same file. One JSON object
// per line:
//
//	{"t":"file", ...}   one per input path: did it parse, header date, day, CRC,
//	                    and "v", the version of this form
//	{"t":"e", ...}      one per node entry, in file order
//	{"t":"end"}         closes the file
//
// Nothing here interprets: internet flags are reported as the parser stored
// them (protocol entries, default hosts, e-mail entries), not resolved into
// dial targets. Putting two readings on the same footing is the comparer's
// job, where the rules are visible in one place.

// dumpVersion is raised whenever a field of the dump is added, renamed or
// given another meaning. The comparer refuses a version it was not written
// for, and any field it does not know: it keeps its own copy of these
// structs, and a field it silently ignored would read as "no difference".
const dumpVersion = 1

type dumpFile struct {
	T     string `json:"t"`
	V     int    `json:"v"`
	Path  string `json:"path"`
	OK    bool   `json:"ok"`
	Err   string `json:"err,omitempty"`
	Date  string `json:"date,omitempty"`
	Day   int    `json:"day,omitempty"`
	CRC   int    `json:"crc,omitempty"`
	Count int    `json:"count"`
}

type dumpEndpoint struct {
	Proto string `json:"p"`
	Host  string `json:"h,omitempty"`
	Port  int    `json:"port,omitempty"`
	Src   string `json:"src"` // "inline": the flag carried a host; "bare": it did not
}

type dumpEntry struct {
	T      string         `json:"t"`
	Zone   int            `json:"z"`
	Net    int            `json:"n"`
	Node   int            `json:"f"`
	Kw     string         `json:"kw"`
	Name   string         `json:"name"`
	Loc    string         `json:"loc"`
	Sysop  string         `json:"sysop"`
	Phone  string         `json:"phone"`
	Speed  uint32         `json:"speed"`
	Region *int           `json:"region"`
	Date   string         `json:"date,omitempty"` // the date this row carries
	CM     bool           `json:"cm"`
	MO     bool           `json:"mo"`
	Seq    int            `json:"seq"` // the parser's own duplicate counter
	Flags  []string       `json:"flags"`
	Modem  []string       `json:"modem"`
	Eps    []dumpEndpoint `json:"eps,omitempty"`
	INA    []string       `json:"ina,omitempty"`
	IEM    []string       `json:"iem,omitempty"`
	Email  []string       `json:"email,omitempty"` // "FLAG" or "FLAG:address"
	Info   []string       `json:"info,omitempty"`
	Raw    string         `json:"raw,omitempty"`
	RawHex string         `json:"rawx,omitempty"` // the raw line when it is not UTF-8
}

func dumpNode(n *database.Node) dumpEntry {
	e := dumpEntry{
		T: "e", Zone: n.Zone, Net: n.Net, Node: n.Node, Kw: n.NodeType,
		Name: n.SystemName, Loc: n.Location, Sysop: n.SysopName, Phone: n.Phone,
		Speed: n.MaxSpeed, Region: n.Region, Date: day(n.NodelistDate),
		CM: n.IsCM, MO: n.IsMO, Seq: n.ConflictSequence,
		Flags: n.Flags, Modem: n.ModemFlags,
	}
	if utf8.ValidString(n.RawLine) {
		e.Raw = n.RawLine
	} else {
		e.RawHex = hex.EncodeToString([]byte(n.RawLine))
	}
	if len(n.InternetConfig) == 0 {
		return e
	}

	var cfg database.InternetConfiguration
	if err := json.Unmarshal(n.InternetConfig, &cfg); err != nil {
		e.Info = []string{"unreadable internet_config: " + err.Error()}
		return e
	}
	protocols := make([]string, 0, len(cfg.Protocols))
	for name := range cfg.Protocols {
		protocols = append(protocols, name)
	}
	sort.Strings(protocols)
	for _, name := range protocols {
		for _, d := range cfg.Protocols[name] {
			src := "bare"
			if d.Address != "" {
				src = "inline"
			}
			e.Eps = append(e.Eps, dumpEndpoint{Proto: name, Host: d.Address, Port: d.Port, Src: src})
		}
	}
	e.INA = cfg.Defaults["INA"]
	e.IEM = cfg.Defaults["IEM"]
	emails := make([]string, 0, len(cfg.EmailProtocols))
	for name := range cfg.EmailProtocols {
		emails = append(emails, name)
	}
	sort.Strings(emails)
	for _, name := range emails {
		for _, d := range cfg.EmailProtocols[name] {
			if d.Email == "" {
				e.Email = append(e.Email, name)
			} else {
				e.Email = append(e.Email, name+":"+d.Email)
			}
		}
	}
	e.Info = cfg.InfoFlags
	return e
}

func cmdDump(args []string) error {
	fs := flag.NewFlagSet("dump", flag.ExitOnError)
	root := fs.String("root", "", "archive root; the paths on standard input are relative to it")
	_ = fs.Parse(args) // ExitOnError: it does not return on failure
	if *root != "" {
		if err := os.Chdir(*root); err != nil {
			return err
		}
	}

	w := bufio.NewWriterSize(os.Stdout, 1<<20)
	defer w.Flush()
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)

	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		path := strings.TrimSpace(scanner.Text())
		if path == "" {
			continue
		}
		network, _, _ := strings.Cut(path, "/")
		if yearDirRe.MatchString(network) {
			network = database.DefaultDomain
		}
		result, _, err := parseNodelist(archiveFile{Path: path, Kind: kindNodelist, Network: network}, nil)
		if err != nil {
			if e := enc.Encode(dumpFile{T: "file", V: dumpVersion, Path: path, Err: errorClass(err) + ": " + err.Error()}); e != nil {
				return e
			}
		} else {
			head := dumpFile{T: "file", V: dumpVersion, Path: path, OK: true, Date: day(result.NodelistDate),
				Day: result.DayNumber, CRC: int(result.FileCRC), Count: len(result.Nodes)}
			if e := enc.Encode(head); e != nil {
				return e
			}
			for i := range result.Nodes {
				if e := enc.Encode(dumpNode(&result.Nodes[i])); e != nil {
					return e
				}
			}
		}
		if e := enc.Encode(struct {
			T string `json:"t"`
		}{"end"}); e != nil {
			return e
		}
		// One file at a time reaches the reader: it is working through the
		// same list in step.
		if e := w.Flush(); e != nil {
			return e
		}
	}
	return scanner.Err()
}
