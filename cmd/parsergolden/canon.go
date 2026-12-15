package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/nodelistdb/internal/database"
)

// A row is hashed and printed by walking its columns in a fixed order. The
// walk is written out by hand rather than taken from the struct by reflection,
// so that adding a column to database.Node does not silently change every
// hash: the field counts below fail loudly instead, and whoever adds the
// column decides whether the golden should see it.
type sink interface {
	str(name, v string)
	num(name string, v int)
	flag(name string, v bool)
	list(name string, v []string)
}

const (
	nodeFieldCount  = 23 // fields of database.Node covered by visitNode
	pointFieldCount = 25 // fields of database.Point covered by visitPoint
)

// checkCoverage reports a struct that has grown past what the golden hashes.
func checkCoverage() error {
	if n := reflect.TypeOf(database.Node{}).NumField(); n != nodeFieldCount {
		return fmt.Errorf("database.Node has %d fields, the golden covers %d: extend visitNode", n, nodeFieldCount)
	}
	if n := reflect.TypeOf(database.Point{}).NumField(); n != pointFieldCount {
		return fmt.Errorf("database.Point has %d fields, the golden covers %d: extend visitPoint", n, pointFieldCount)
	}
	return nil
}

func day(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format("2006-01-02")
}

func visitNode(n *database.Node, s sink) {
	region := ""
	if n.Region != nil {
		region = strconv.Itoa(*n.Region)
	}
	s.num("zone", n.Zone)
	s.num("net", n.Net)
	s.num("node", n.Node)
	s.str("domain", n.Domain)
	s.str("date", day(n.NodelistDate))
	s.num("day", n.DayNumber)
	s.str("system_name", n.SystemName)
	s.str("location", n.Location)
	s.str("sysop_name", n.SysopName)
	s.str("phone", n.Phone)
	s.str("node_type", n.NodeType)
	s.str("region", region)
	s.num("max_speed", int(n.MaxSpeed))
	s.flag("is_cm", n.IsCM)
	s.flag("is_mo", n.IsMO)
	s.flag("has_inet", n.HasInet)
	s.list("flags", n.Flags)
	s.list("modem_flags", n.ModemFlags)
	s.str("internet_config", string(n.InternetConfig))
	s.num("conflict_sequence", n.ConflictSequence)
	s.flag("has_conflict", n.HasConflict)
	s.str("fts_id", n.FtsId)
	s.str("raw_line", n.RawLine)
}

func visitPoint(p *database.Point, s sink) {
	s.num("zone", p.Zone)
	s.num("net", p.Net)
	s.num("node", p.Node)
	s.num("point", p.PointNum)
	s.str("domain", p.Domain)
	s.str("date", day(p.PointlistDate))
	s.num("day", p.DayNumber)
	s.str("list_source", p.ListSource)
	s.num("source_priority", int(p.SourcePriority))
	s.str("source_format", p.SourceFormat)
	s.str("system_name", p.SystemName)
	s.str("location", p.Location)
	s.str("sysop_name", p.SysopName)
	s.str("phone", p.Phone)
	s.num("max_speed", int(p.MaxSpeed))
	s.flag("is_cm", p.IsCM)
	s.flag("is_mo", p.IsMO)
	s.flag("has_inet", p.HasInet)
	s.list("flags", p.Flags)
	s.list("modem_flags", p.ModemFlags)
	s.str("internet_config", string(p.InternetConfig))
	s.num("conflict_sequence", p.ConflictSequence)
	s.flag("has_conflict", p.HasConflict)
	s.str("fts_id", p.FtsId)
	s.str("raw_line", p.RawLine)
}

// rowHasher hashes rows byte for byte. Every value is length-prefixed, so no
// two different rows serialise alike, and strings go in as the bytes they are:
// nodelist text is in whatever code page its author used, and a JSON encoder
// would fold every byte that is not UTF-8 into the same replacement character.
type rowHasher struct {
	h    hash.Hash
	rows int
	buf  []byte
}

func newRowHasher() *rowHasher { return &rowHasher{h: sha256.New()} }

func (r *rowHasher) num(_ string, v int) { r.buf = binary.AppendVarint(r.buf, int64(v)) }

func (r *rowHasher) str(_ string, v string) {
	r.buf = binary.AppendVarint(r.buf, int64(len(v)))
	r.buf = append(r.buf, v...)
}

func (r *rowHasher) flag(_ string, v bool) {
	if v {
		r.buf = append(r.buf, 1)
	} else {
		r.buf = append(r.buf, 0)
	}
}

func (r *rowHasher) list(_ string, v []string) {
	r.buf = binary.AppendVarint(r.buf, int64(len(v)))
	for _, s := range v {
		r.str("", s)
	}
}

// endRow closes the row the visitor has just walked.
func (r *rowHasher) endRow() {
	r.rows++
	r.h.Write(r.buf)
	r.buf = r.buf[:0]
}

// sum is empty for no rows, so a manifest shows "nothing emitted" at a glance.
func (r *rowHasher) sum() string {
	if r.rows == 0 {
		return ""
	}
	return hex.EncodeToString(r.h.Sum(nil))
}

// rowPrinter renders a row on one line for `detail`. Strings are Go-quoted, so
// bytes outside UTF-8 stay visible and two renderings diff byte-exactly.
type rowPrinter struct {
	b strings.Builder
}

func (p *rowPrinter) name(name string) {
	p.b.WriteByte(' ')
	p.b.WriteString(name)
	p.b.WriteByte('=')
}

func (p *rowPrinter) str(name, v string)       { p.name(name); p.b.WriteString(strconv.Quote(v)) }
func (p *rowPrinter) num(name string, v int)   { p.name(name); p.b.WriteString(strconv.Itoa(v)) }
func (p *rowPrinter) flag(name string, v bool) { p.name(name); p.b.WriteString(strconv.FormatBool(v)) }

func (p *rowPrinter) list(name string, v []string) {
	p.name(name)
	p.b.WriteByte('[')
	for i, s := range v {
		if i > 0 {
			p.b.WriteByte(',')
		}
		p.b.WriteString(strconv.Quote(s))
	}
	p.b.WriteByte(']')
}

// line returns the finished row, labelled with its kind, and starts the next.
func (p *rowPrinter) line(kind string) string {
	s := kind + p.b.String()
	p.b.Reset()
	return s
}
