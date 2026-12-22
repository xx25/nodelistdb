package storage

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nodelistdb/internal/database"
)

// The FidoNet lists of February and May 1985 give no sysops. Their nodes are
// stored without one, and must not come out as a sysop with no name who ran
// all of them.

func TestUnnamedSysopIsNoChangeOfSysop(t *testing.T) {
	so := &SearchOperations{}
	for _, tc := range []struct {
		prev, curr, want string
	}{
		{"Ann_Able", "", ""},
		{"", "Ann_Able", ""},
		{"", "", ""},
		{"Ann_Able", "Ann_Able", ""},
		{"Ann_Able", "Bob_Baker", "Ann_Able → Bob_Baker"},
	} {
		got, changed := so.detectFieldChanges(&database.Node{SysopName: tc.prev}, &database.Node{SysopName: tc.curr})["sysop"]
		if got != tc.want || changed != (tc.want != "") {
			t.Errorf("%q to %q: change %q, want %q", tc.prev, tc.curr, got, tc.want)
		}
	}
}

func TestLastSysopNamed(t *testing.T) {
	for _, tc := range []struct {
		names []string
		want  string
	}{
		{nil, ""},
		{[]string{"", ""}, ""},
		{[]string{"Ann_Able"}, "Ann_Able"},
		{[]string{"Ann_Able", "Bob_Baker", "", ""}, "Bob_Baker"},
	} {
		var history []database.Node
		for _, name := range tc.names {
			history = append(history, database.Node{SysopName: name})
		}
		if got := lastSysopNamed(history); got != tc.want {
			t.Errorf("%q: %q, want %q", tc.names, got, tc.want)
		}
	}
}

func TestSysopListLeavesOutUnnamed(t *testing.T) {
	bin, err := exec.LookPath("clickhouse")
	if err != nil {
		t.Skip("clickhouse binary not found; the statements are not exercised here")
	}
	const nodes = `CREATE TABLE nodes (domain String, zone Int32, net Int32, node Int32, nodelist_date Date, sysop_name String) ENGINE = Memory;
INSERT INTO nodes VALUES ('fidonet',1,1,1,'1985-01-04','Ann_Able'), ('fidonet',1,1,1,'1985-02-08',''),
	('fidonet',1,1,2,'1985-02-08',''), ('fidonet',1,1,3,'1985-02-08','');
`
	qb := &QueryBuilder{}
	for what, query := range map[string]string{
		"all":         fillPlaceholders(t, qb.UniqueSysopsSQL(), 10, 0),
		"by a name":   fillPlaceholders(t, qb.UniqueSysopsWithFilterSQL(), "able", 10, 0),
		"by anything": fillPlaceholders(t, qb.UniqueSysopsWithFilterSQL(), "", 10, 0),
	} {
		script := filepath.Join(t.TempDir(), "sysops.sql")
		text := nodes + strings.TrimSpace(query) + " FORMAT TSV;"
		if err := os.WriteFile(script, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(bin, "local", "--queries-file", script).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", what, err, out)
		}
		const want = "Ann_Able\t1\t0\t1985-01-04\t1985-01-04\t[1]"
		if got := strings.TrimSpace(string(out)); got != want {
			t.Errorf("%s:\n got %q\nwant %q", what, got, want)
		}
	}
}

// GetOnThisDayNodes builds its statement where it runs it, so this one is
// read, like those in context_errors_test.go.
func TestOnThisDayLeavesOutUnnamed(t *testing.T) {
	body := functionBody(t, "analytics_operations.go", "GetOnThisDayNodes")
	_, lifetimes, _ := strings.Cut(body, "node_lifetimes AS (")
	lifetimes, _, _ = strings.Cut(lifetimes, "GROUP BY")
	if !strings.Contains(lifetimes, "WHERE sysop_name != ''") {
		t.Error("nodes of a list without sysops are taken for a sysop's first")
	}
}
