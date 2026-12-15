package storage

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fillPlaceholders puts the arguments into a statement in place of its
// question marks, in order, as the driver would.
func fillPlaceholders(t *testing.T, query string, args ...any) string {
	t.Helper()
	if n := strings.Count(query, "?"); n != len(args) {
		t.Fatalf("statement has %d placeholders, %d arguments given", n, len(args))
	}
	for _, arg := range args {
		lit := fmt.Sprint(arg)
		if s, ok := arg.(string); ok {
			lit = "'" + s + "'"
		}
		query = strings.Replace(query, "?", lit, 1)
	}
	return query
}

// The statistics of a year are one row per flag, whatever the number of
// nodelists the year has and however often it is recomputed, and they say
// what the year's nodelists say taken together. Run through a real engine,
// as the reachability statistics are: the statement has been wrong in ways
// its text did not show.
func TestFlagStatisticsOfAYear(t *testing.T) {
	bin, err := exec.LookPath("clickhouse")
	if err != nil {
		t.Skip("clickhouse binary not found; the statement is not exercised here")
	}

	const ddl = `CREATE TABLE nodes (
	domain LowCardinality(String), zone Int32, net Int32, node Int32, conflict_sequence Int32,
	nodelist_date Date, day_number Int32, system_name String, location String,
	sysop_name String, phone String, node_type LowCardinality(String), region Nullable(Int32),
	max_speed UInt32, is_cm Bool, is_mo Bool, has_inet Bool,
	flags Array(String), modem_flags Array(String), internet_config JSON, raw_line String
) ENGINE = Memory;
CREATE TABLE flag_statistics (
	flag String, year UInt16, nodelist_date Date, domain LowCardinality(String) DEFAULT 'fidonet',
	unique_nodes UInt32, first_zone Int32, first_net Int32, first_node Int32,
	first_nodelist_date Date, first_day_number Int32, first_system_name String,
	first_location String, first_sysop_name String, first_phone String, first_node_type String,
	first_region Nullable(Int32), first_max_speed UInt32, first_is_cm Bool, first_is_mo Bool,
	first_has_inet Bool, first_raw_line String, total_nodes_in_year UInt32 DEFAULT 0
) ENGINE = ReplacingMergeTree(nodelist_date) PARTITION BY year ORDER BY (flag, year, nodelist_date, domain);
-- The rows of a later run replace the earlier ones when the table merges,
-- which a reader must not depend on.
SYSTEM STOP MERGES flag_statistics;`

	// node builds one stored node. Only what the statement reads is varied.
	node := func(domain, date string, n int, flags, modem, config string) string {
		return fmt.Sprintf("('%s',2,5020,%d,0,'%s',1,'System_%d','Loc','Sysop','-Unpublished-','Node',50,9600,true,false,%t,%s,%s,'%s','line of %d on %s')",
			domain, n, date, n, config != "{}", flags, modem, config, n, date)
	}
	const (
		none  = `{}`
		binkp = `{"protocols":{"IBN":[{"port":24554}]},"defaults":{"INA":["host.example.org"]}}`
		// IP and INO4 are not three letters; the address is three capitals
		// and no flag.
		bareIP = `{"protocols":{"IP":[{"address":"ABC"}]},"info_flags":["INO4"]}`
		// as protocols were once stored, one object and not a list of them
		oldForm = `{"protocols":{"IBN":{"address":"host.example.org","port":24554}},"defaults":{"INA":"host.example.org"}}`
		email   = `{"email_protocols":{"IMI":[{}]},"defaults":{"IEM":["sysop@example.org"]}}`
	)
	// The nodelists in the order they are imported, each followed by the
	// statement for its year, as the importer does it.
	type list struct {
		year   int
		domain string
		nodes  []string
	}
	lists := []list{
		// 2024: one list, where CM and V34 are first seen, on two nodes.
		{2024, "fidonet", []string{
			node("fidonet", "2024-12-27", 7, "['CM']", "['V34']", none),
			node("fidonet", "2024-12-27", 3, "['CM']", "[]", none),
		}},
		// 2025: three lists. Node 1 has IBN in all three, node 2 in the
		// last only, node 3 never; node 4 is there in the first alone. After
		// the first list the year has three nodes and one with IBN, so a
		// row that is not replaced shows.
		{2025, "fidonet", []string{
			node("fidonet", "2025-01-03", 1, "['CM','XA']", "['V34']", binkp),
			node("fidonet", "2025-01-03", 3, "['CM']", "[]", none),
			node("fidonet", "2025-01-03", 4, "['MO']", "[]", bareIP),
		}},
		// Another network in the same year does not count.
		{2025, "fsxnet", []string{
			node("fsxnet", "2025-01-03", 1, "['CM','ZZZ']", "[]", binkp),
			node("fsxnet", "2025-01-03", 9, "['CM']", "[]", none),
		}},
		{2025, "fidonet", []string{
			node("fidonet", "2025-01-10", 1, "['CM','XA']", "['V34']", binkp),
			node("fidonet", "2025-01-10", 2, "['CM']", "[]", none),
			node("fidonet", "2025-01-10", 3, "['CM']", "[]", email),
		}},
		{2025, "fidonet", []string{
			node("fidonet", "2025-12-26", 1, "['CM','XA']", "['V34']", binkp),
			node("fidonet", "2025-12-26", 2, "['CM']", "[]", oldForm),
			// The same address twice in one list, as a list that names a
			// node twice is stored; and the first one to carry XB.
			node("fidonet", "2025-12-26", 5, "['XB']", "[]", none),
			node("fidonet", "2025-12-26", 5, "['XB']", "[]", none),
		}},
	}
	script := ddl + "\n"
	for _, l := range lists {
		script += "INSERT INTO nodes VALUES " + strings.Join(l.nodes, ",") + ";\n" +
			fillPlaceholders(t, flagStatisticsYearSQL, flagStatisticsYearArgs(l.year, l.domain)...) + ";\n"
	}
	script += "SELECT flag, year, toString(nodelist_date), unique_nodes, total_nodes_in_year, first_node, toString(first_nodelist_date), first_raw_line " +
		"FROM flag_statistics FINAL WHERE domain = 'fidonet' ORDER BY year, flag FORMAT TSV;\n" +
		"SELECT '--';\n" +
		"SELECT flag, unique_nodes, total_nodes_in_year FROM flag_statistics FINAL WHERE domain = 'fsxnet' ORDER BY flag FORMAT TSV;\n" +
		"SELECT '--';\n" +
		fillPlaceholders(t, (&QueryBuilder{}).FlagUsageByYearSQL(), "fidonet", "fidonet", "IBN", "fidonet", "fidonet") + " FORMAT TSV;\n" +
		"SELECT '--';\n" +
		// nothing above may rest on rows having been merged away
		"SELECT count() > 14 FROM flag_statistics WHERE domain = 'fidonet' AND year = 2025;\n"

	path := filepath.Join(t.TempDir(), "case.sql")
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin, "local", "--queries-file", path).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	parts := strings.Split(strings.TrimSpace(string(out)), "\n--\n")
	if len(parts) != 4 {
		t.Fatalf("unexpected output:\n%s", out)
	}

	// flag, year, row date, nodes with it in the year, nodes in the year,
	// first node, its date, its line.
	wantFidonet := strings.Join([]string{
		"CM\t2024\t2024-12-31\t2\t2\t3\t2024-12-27\tline of 3 on 2024-12-27",
		"V34\t2024\t2024-12-31\t1\t2\t7\t2024-12-27\tline of 7 on 2024-12-27",
		"CM\t2025\t2025-12-31\t3\t5\t3\t2024-12-27\tline of 3 on 2024-12-27",
		"IBN\t2025\t2025-12-31\t2\t5\t1\t2025-01-03\tline of 1 on 2025-01-03",
		"IEM\t2025\t2025-12-31\t1\t5\t3\t2025-01-10\tline of 3 on 2025-01-10",
		"IMI\t2025\t2025-12-31\t1\t5\t3\t2025-01-10\tline of 3 on 2025-01-10",
		"INA\t2025\t2025-12-31\t2\t5\t1\t2025-01-03\tline of 1 on 2025-01-03",
		"INO4\t2025\t2025-12-31\t1\t5\t4\t2025-01-03\tline of 4 on 2025-01-03",
		"IP\t2025\t2025-12-31\t1\t5\t4\t2025-01-03\tline of 4 on 2025-01-03",
		"MO\t2025\t2025-12-31\t1\t5\t4\t2025-01-03\tline of 4 on 2025-01-03",
		"V34\t2025\t2025-12-31\t1\t5\t7\t2024-12-27\tline of 7 on 2024-12-27",
		"XA\t2025\t2025-12-31\t1\t5\t1\t2025-01-03\tline of 1 on 2025-01-03",
		"XB\t2025\t2025-12-31\t1\t5\t5\t2025-12-26\tline of 5 on 2025-12-26",
	}, "\n")
	if parts[0] != wantFidonet {
		t.Errorf("statistics of fidonet:\n%s\nwant:\n%s", parts[0], wantFidonet)
	}
	if want := "CM\t2\t2\nIBN\t1\t2\nINA\t1\t2\nZZZ\t1\t2"; parts[1] != want {
		t.Errorf("statistics of the other network:\n%s\nwant:\n%s", parts[1], want)
	}
	if parts[3] != "1" {
		t.Error("the table was merged; the readers were not tested on unmerged rows")
	}
	// The flag page: one row a year, and the year without the flag shows none.
	if want := "2024\t2\t0\t0\n2025\t5\t2\t40"; parts[2] != want {
		t.Errorf("usage of IBN by year:\n%s\nwant:\n%s", parts[2], want)
	}
}
