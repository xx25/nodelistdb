// Package main defines the common sink abstraction for test result persistence.
package main

import "strings"

// resultsWriter is a sink for completed test records (CSV file, SQL database,
// NodelistDB API). Disabled sinks are simply never constructed; a resultSinks
// slice only ever holds live writers.
type resultsWriter interface {
	Name() string
	WriteRecord(rec *TestRecord) error
	Close() error
}

// resultSinks fans one test record out to every configured sink.
type resultSinks []resultsWriter

// writeAll writes rec to every sink, logging failures instead of propagating
// them so one sink's outage never costs the others the record.
func (s resultSinks) writeAll(rec *TestRecord, log *TestLogger) {
	for _, w := range s {
		if err := w.WriteRecord(rec); err != nil {
			log.Error("Failed to write %s record: %v", w.Name(), err)
		}
	}
}

// perNodeSink is a sink keyed by node rather than by call. The CSV and SQL
// logs record calls, so one call is one row; the NodelistDB server records a
// result per node, so every node that lists the number needs one.
type perNodeSink interface {
	RecordsPerNode()
}

// writeForNodes writes rec, which names the node the call was made for, to
// every sink, and then a copy for each other node sharing the number (a
// net's /0 entry listing its host's line, say) to the per-node sinks.
func (s resultSinks) writeForNodes(rec *TestRecord, target *NodeTarget, log *TestLogger) {
	s.writeAll(rec, log)
	if target == nil || len(target.SharedWith) == 0 {
		return
	}
	var perNode resultSinks
	for _, w := range s {
		if _, ok := w.(perNodeSink); ok {
			perNode = append(perNode, w)
		}
	}
	if len(perNode) == 0 {
		return
	}
	for _, other := range target.SharedWith {
		cp := *rec
		cp.NodeAddress = other.Address()
		cp.NodeSystemName = strings.ReplaceAll(other.SystemName, "_", " ")
		cp.NodeLocation = strings.ReplaceAll(other.Location, "_", " ")
		cp.NodeSysop = strings.ReplaceAll(other.SysopName, "_", " ")
		perNode.writeAll(&cp, log)
	}
}
