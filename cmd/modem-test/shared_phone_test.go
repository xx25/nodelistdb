package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// sharedLine is the common case: a net's Host entry (2:9999/0) lists the
// same line as its own node (2:9999/10).
func sharedLine() []NodeTarget {
	return []NodeTarget{
		{Phone: "70000000001", Zone: 2, Net: 9999, Node: 0, SystemName: "Example_Net", Flags: []string{"CM"}},
		{Phone: "70000000001", Zone: 2, Net: 9999, Node: 10, SystemName: "Example_BBS", Flags: []string{"CM"}},
		{Phone: "79001234567", Zone: 2, Net: 5001, Node: 100, Flags: []string{"CM"}},
	}
}

func TestGroupByPhoneDialsSharedNumberOnce(t *testing.T) {
	got := groupByPhone(sharedLine())
	if len(got) != 2 {
		t.Fatalf("got %d targets, want 2 (one per number)", len(got))
	}
	if got[0].Address() != "2:9999/10" {
		t.Errorf("dialled for %s, want the ordinary node 2:9999/10 rather than the /0 entry", got[0].Address())
	}
	if len(got[0].SharedWith) != 1 || got[0].SharedWith[0].Address() != "2:9999/0" {
		t.Errorf("SharedWith = %+v, want [2:9999/0]", got[0].SharedWith)
	}
	if len(got[1].SharedWith) != 0 {
		t.Errorf("a number listed once has SharedWith %+v", got[1].SharedWith)
	}

	// Deferred targets are rescheduled already grouped; regrouping must keep
	// the members and not duplicate them.
	again := groupByPhone(append(got, sharedLine()...))
	if len(again) != 2 || len(again[0].SharedWith) != 1 {
		t.Fatalf("regrouping changed the groups: %+v", again)
	}
}

func TestGroupByPhoneKeepsCoordinatorOnlyNumber(t *testing.T) {
	got := groupByPhone([]NodeTarget{{Phone: "71112223344", Zone: 2, Net: 5020, Node: 0}})
	if len(got) != 1 || got[0].Address() != "2:5020/0" {
		t.Fatalf("a number only a /0 entry lists must still be dialled: %+v", got)
	}
}

func TestScheduleNodesEmitsOneJobPerNumber(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var jobs []phoneJob
	for job := range ScheduleNodes(ctx, sharedLine(), nil, NewTestLogger(LoggingConfig{})) {
		jobs = append(jobs, job)
	}
	if len(jobs) != 2 {
		t.Fatalf("emitted %d jobs, want 2: a shared number must not be dialled twice", len(jobs))
	}
	if jobs[0].nodeTarget == nil || len(jobs[0].nodeTarget.SharedWith) != 1 {
		t.Fatalf("job lost the nodes sharing its number: %+v", jobs[0].nodeTarget)
	}
}

type memSink struct {
	recs []TestRecord
}

func (m *memSink) Name() string                      { return "mem" }
func (m *memSink) WriteRecord(rec *TestRecord) error { m.recs = append(m.recs, *rec); return nil }
func (m *memSink) Close() error                      { return nil }

type memNodeSink struct{ memSink }

func (m *memNodeSink) RecordsPerNode() {}

func TestWriteForNodesCopiesResultToSharingNodesOnly(t *testing.T) {
	calls, nodes := &memSink{}, &memNodeSink{}
	sinks := resultSinks{calls, nodes}
	target := groupByPhone(sharedLine())[0]

	rec := &TestRecord{Phone: target.Phone, NodeAddress: target.Address(), DialError: "NO CARRIER", DialTime: 34 * time.Second}
	sinks.writeForNodes(rec, &target, NewTestLogger(LoggingConfig{}))

	if len(calls.recs) != 1 {
		t.Errorf("call log got %d rows for one call, want 1", len(calls.recs))
	}
	if len(nodes.recs) != 2 {
		t.Fatalf("per-node sink got %d rows, want one per node listing the number (2)", len(nodes.recs))
	}
	if nodes.recs[1].NodeAddress != "2:9999/0" || nodes.recs[1].NodeSystemName != "Example Net" {
		t.Errorf("copy for the sharing node = %q %q", nodes.recs[1].NodeAddress, nodes.recs[1].NodeSystemName)
	}
	if nodes.recs[1].DialError != "NO CARRIER" || nodes.recs[1].DialTime != 34*time.Second {
		t.Errorf("copy lost the call's outcome: %+v", nodes.recs[1])
	}
}

func TestRecordErrorPrefersDialOutcome(t *testing.T) {
	if got := recordError(&TestRecord{DialError: "NO CARRIER [remote SIP call ended]"}); got != "NO CARRIER [remote SIP call ended]" {
		t.Errorf("recordError = %q", got)
	}
	if got := recordError(&TestRecord{EMSIError: "timeout waiting for EMSI_DAT"}); got != "timeout waiting for EMSI_DAT" {
		t.Errorf("recordError = %q", got)
	}
}

func TestDeadMarkOnOneNodeSkipsTheWholeNumber(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(apiResponse{Nodes: []apiNode{
			{Zone: 2, Net: 9999, Node: 0, Phone: "7-000-000-0001"},
			{Zone: 2, Net: 9999, Node: 10, Phone: "7-000-000-0001", IsPSTNDead: true, PSTNDeadKind: "voice"},
			{Zone: 2, Net: 5001, Node: 100, Phone: "7-900-123-4567"},
		}})
	}))
	defer srv.Close()

	nodes, fetched, err := FetchPSTNNodesWithCount(srv.URL, 5*time.Second, NewTestLogger(LoggingConfig{}))
	if err != nil {
		t.Fatal(err)
	}
	if fetched != 3 {
		t.Errorf("fetched count = %d, want 3", fetched)
	}
	if len(nodes) != 1 || nodes[0].Address() != "2:5001/100" {
		t.Fatalf("a voice line marked under 2:9999/10 was left callable under 2:9999/0: %+v", nodes)
	}
}

func TestFailoverStopsWhenCancelled(t *testing.T) {
	// A cancelled attempt is not a failure of the first operator: the next
	// operator must not be tried, and the result must come back flagged so
	// the collector drops it instead of recording it against the node.
	runner := newMockCallRunner(testResult{cancelled: true, message: "CANCELLED"}, successResult("unreachable"))
	result := runFailover(context.Background(), "79001234567", testOperators, newMockOperatorCache(), runner)

	if !result.LastResult.cancelled {
		t.Error("cancellation was not carried back to the caller")
	}
	if calls := runner.getCalls(); len(calls) != 1 {
		t.Errorf("dialled %d times after cancellation, want 1", len(calls))
	}

	// Cancelled before the first operator was even tried.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result = runFailover(ctx, "79001234567", testOperators, newMockOperatorCache(), newMockCallRunner())
	if !result.LastResult.cancelled {
		t.Error("pre-dial cancellation came back as an ordinary failure")
	}
}
