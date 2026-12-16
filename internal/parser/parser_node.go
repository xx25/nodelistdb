package parser

import (
	"strings"

	"github.com/nodelistdb/internal/database"
	"github.com/xx25/go-nodelist"
)

// nodeOf builds the node stored for an entry of a nodelist. The header is
// what the list has said about itself up to that entry.
func (p *Parser) nodeOf(entry nodelist.Entry, header nodelist.Header) database.Node {
	flags, internetConfig := p.parseFlagsWithConfig(entry.Flags)

	nodeType := entry.Keyword
	if nodeType == "" {
		nodeType = "Node"
	}

	return database.Node{
		Zone:           entry.Zone,
		Net:            entry.Net,
		Node:           entry.Node,
		NodelistDate:   header.Date,
		DayNumber:      header.Day,
		SystemName:     entry.Name,
		Location:       entry.Location,
		SysopName:      entry.Sysop,
		Phone:          entry.Phone,
		NodeType:       nodeType,
		Region:         entry.Region,
		MaxSpeed:       entry.Speed,
		IsCM:           p.hasFlagNamed(flags, "CM"),
		IsMO:           p.hasFlagNamed(flags, "MO"),
		HasInet:        len(internetConfig) > 0 && string(internetConfig) != "null",
		Flags:          flags,
		ModemFlags:     p.modemFlags(entry.Flags),
		InternetConfig: internetConfig,
		RawLine:        strings.TrimSpace(entry.Raw),
	}
}
