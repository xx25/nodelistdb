package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nodelistdb/internal/database"
)

// The fixtures here are invented: zone 999, example.org, no real system.

// fields lists a struct's fields as "Name type", in declaration order.
func fields(v any) []string {
	t := reflect.TypeOf(v)
	out := make([]string, t.NumField())
	for i := range out {
		out[i] = t.Field(i).Name + " " + t.Field(i).Type.String()
	}
	return out
}

// The row structs as the golden was written for them. A field added,
// renamed, retyped or moved fails here, and whoever changes the struct
// decides in visitNode or visitPoint whether the golden should see it.
func TestTheRowStructsAreTheOnesTheGoldenWalks(t *testing.T) {
	wantNode := []string{
		"Zone int", "Net int", "Node int", "Domain string", "NodelistDate time.Time", "DayNumber int",
		"SystemName string", "Location string", "SysopName string", "Phone string", "NodeType string",
		"Region *int", "MaxSpeed uint32", "IsCM bool", "IsMO bool", "HasInet bool",
		"Flags []string", "ModemFlags []string", "InternetConfig json.RawMessage",
		"ConflictSequence int", "HasConflict bool", "FtsId string", "RawLine string",
	}
	wantPoint := []string{
		"Zone int", "Net int", "Node int", "PointNum int", "Domain string", "PointlistDate time.Time", "DayNumber int",
		"ListSource string", "SourcePriority uint8", "SourceFormat string",
		"SystemName string", "Location string", "SysopName string", "Phone string",
		"MaxSpeed uint32", "IsCM bool", "IsMO bool", "HasInet bool",
		"Flags []string", "ModemFlags []string", "InternetConfig json.RawMessage",
		"ConflictSequence int", "HasConflict bool", "FtsId string", "RawLine string",
	}
	// json.RawMessage prints under another name from Go 1.27 on.
	raw := reflect.TypeOf(json.RawMessage(nil)).String()
	for _, want := range [][]string{wantNode, wantPoint} {
		for i := range want {
			want[i] = strings.Replace(want[i], "json.RawMessage", raw, 1)
		}
	}
	if got := fields(database.Node{}); !reflect.DeepEqual(got, wantNode) {
		t.Errorf("database.Node:\n got %s\nwant %s", strings.Join(got, ", "), strings.Join(wantNode, ", "))
	}
	if got := fields(database.Point{}); !reflect.DeepEqual(got, wantPoint) {
		t.Errorf("database.Point:\n got %s\nwant %s", strings.Join(got, ", "), strings.Join(wantPoint, ", "))
	}
	if err := checkCoverage(); err != nil {
		t.Error(err)
	}
}

// change gives a field another value of its type.
func change(t *testing.T, f reflect.Value, name string) {
	t.Helper()
	switch v := f.Addr().Interface().(type) {
	case *int:
		*v += 7
	case *uint8:
		*v += 7
	case *uint32:
		*v += 7
	case *bool:
		*v = !*v
	case *string:
		*v += "x"
	case *[]string:
		*v = append(append([]string(nil), *v...), "x")
	case **int:
		n := 7
		if *v != nil {
			n = **v + 7
		}
		*v = &n
	case *time.Time:
		*v = v.AddDate(0, 0, 1)
	case *json.RawMessage:
		*v = json.RawMessage(`{"changed":true}`)
	default:
		t.Fatalf("%s: no way here to change a %s", name, f.Type())
	}
}

// Every field of a row reaches its hash: a parser change that alters any
// one of them cannot leave the manifest as it was.
func TestEveryFieldOfARowReachesTheHash(t *testing.T) {
	region := 99
	node := database.Node{
		Zone: 999, Net: 1, Node: 2, Domain: "fidonet", NodelistDate: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), DayNumber: 2,
		SystemName: "Test_System", Location: "Nowhere", SysopName: "Test_Sysop", Phone: "-Unpublished-", NodeType: "Hub",
		Region: &region, MaxSpeed: 300, Flags: []string{"CM"}, ModemFlags: []string{"V34"}, InternetConfig: json.RawMessage(`{}`),
		FtsId: "id", RawLine: "Hub,2,Test_System",
	}
	hashNode := func(n database.Node) string {
		h := newRowHasher()
		visitNode(&n, h)
		h.endRow()
		return h.sum()
	}
	base := hashNode(node)
	for i := 0; i < reflect.TypeOf(node).NumField(); i++ {
		name := reflect.TypeOf(node).Field(i).Name
		changed := node
		change(t, reflect.ValueOf(&changed).Elem().Field(i), name)
		if hashNode(changed) == base {
			t.Errorf("database.Node.%s does not reach the node hash", name)
		}
	}

	point := database.Point{
		Zone: 999, Net: 1, Node: 2, PointNum: 3, Domain: "fidonet", PointlistDate: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), DayNumber: 2,
		ListSource: "z999", SourcePriority: 10, SourceFormat: "boss",
		SystemName: "Test_Point", Location: "Nowhere", SysopName: "Test_Sysop", Phone: "-Unpublished-",
		MaxSpeed: 300, Flags: []string{"CM"}, ModemFlags: []string{"V34"}, InternetConfig: json.RawMessage(`{}`),
		FtsId: "id", RawLine: "Point,3,Test_Point",
	}
	hashPoint := func(p database.Point) string {
		h := newRowHasher()
		visitPoint(&p, h)
		h.endRow()
		return h.sum()
	}
	base = hashPoint(point)
	for i := 0; i < reflect.TypeOf(point).NumField(); i++ {
		name := reflect.TypeOf(point).Field(i).Name
		changed := point
		change(t, reflect.ValueOf(&changed).Elem().Field(i), name)
		if hashPoint(changed) == base {
			t.Errorf("database.Point.%s does not reach the point hash", name)
		}
	}

	// A region of 0 is not the same as none, and the order of rows counts.
	zero := 0
	with, without := node, node
	with.Region, without.Region = &zero, nil
	if hashNode(with) == hashNode(without) {
		t.Error("region 0 and no region hash alike")
	}
	two := func(a, b database.Node) string {
		h := newRowHasher()
		visitNode(&a, h)
		h.endRow()
		visitNode(&b, h)
		h.endRow()
		return h.sum()
	}
	other := node
	other.Node = 3
	if two(node, other) == two(other, node) {
		t.Error("two rows hash alike in either order")
	}
}

// archive writes files under a fresh root and makes it the working
// directory, as openArchive does.
func archive(t *testing.T, files map[string]string) {
	t.Helper()
	root := t.TempDir()
	for name, text := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)
}

const header = ";A FidoNet Nodelist for Friday, January 2, 2026 -- Day number 002 : 12345\r\n"

// A nodelist with inline Point lines, one of them repeated. No list in the
// real archive has any, so this is the only cover that path gets.
const withPoints = header +
	"Zone,999,Test_Zone,Nowhere,Sysop_One,-Unpublished-,300,CM,IBN:host.example.org\r\n" +
	"Host,10,Test_Net,Nowhere,Sysop_Two,-Unpublished-,300,CM\r\n" +
	",7,Test_Node,Nowhere,Sysop_Three,-Unpublished-,300,CM,IBN\r\n" +
	"Point,1,First_Point,Nowhere,Sysop_Four,-Unpublished-,300,CM\r\n" +
	"Point,2,Second_Point,Nowhere,Sysop_Five,-Unpublished-,300\r\n" +
	"Point,2,Second_Again,Nowhere,Sysop_Five,-Unpublished-,300\r\n" +
	",8,Other_Node,Nowhere,Sysop_Six,-Unpublished-,300\r\n"

func nodelistRows(t *testing.T) []row {
	t.Helper()
	files, err := walkArchive()
	if err != nil {
		t.Fatal(err)
	}
	var rows []row
	for _, f := range files {
		if f.Kind == kindNodelist {
			rows = append(rows, goldenNodelist(f, nil))
		}
	}
	return rows
}

func TestInlinePointsAreHashed(t *testing.T) {
	archive(t, map[string]string{"fidonet/2026/nodelist.002": withPoints})
	rows := nodelistRows(t)
	if len(rows) != 1 {
		t.Fatalf("%d nodelists found, want 1", len(rows))
	}
	r := rows[0]
	if r.Disposition != dispImport || r.Nodes != 4 || r.Points != 3 || r.Dropped != 0 || r.DataLines != 7 {
		t.Fatalf("%+v; want an import of 4 nodes and 3 points from 7 lines, none dropped", r)
	}
	if r.PointHash == "" || r.NodeHash == "" {
		t.Fatal("a hash is missing")
	}

	// One character of one Point line, in a field no column but raw_line
	// and the name would show.
	archive(t, map[string]string{"fidonet/2026/nodelist.002": strings.Replace(withPoints, "Second_Again", "Second_Agaim", 1)})
	changed := nodelistRows(t)[0]
	if changed.PointHash == r.PointHash {
		t.Error("a changed Point line left the point hash as it was")
	}
	if changed.NodeHash != r.NodeHash {
		t.Error("a changed Point line changed the node hash")
	}
	// The order of two points is part of the hash too.
	swapped := strings.Replace(withPoints,
		"Point,1,First_Point,Nowhere,Sysop_Four,-Unpublished-,300,CM\r\nPoint,2,Second_Point,Nowhere,Sysop_Five,-Unpublished-,300\r\n",
		"Point,2,Second_Point,Nowhere,Sysop_Five,-Unpublished-,300\r\nPoint,1,First_Point,Nowhere,Sysop_Four,-Unpublished-,300,CM\r\n", 1)
	archive(t, map[string]string{"fidonet/2026/nodelist.002": swapped})
	if nodelistRows(t)[0].PointHash == r.PointHash {
		t.Error("two Point lines in the other order left the point hash as it was")
	}
}

// A bulk import sends every file of a directory through one parser. What a
// file yields must not depend on the file before it.
func TestAReusedParserGivesTheSameRows(t *testing.T) {
	second := header +
		"Zone,998,Other_Zone,Elsewhere,Sysop_Seven,-Unpublished-,300,CM\r\n" +
		"Region,50,Other_Region,Elsewhere,Sysop_Eight,-Unpublished-,300\r\n" +
		"Host,20,Other_Net,Elsewhere,Sysop_Nine,-Unpublished-,300,CM\r\n" +
		",7,Same_Number,Elsewhere,Sysop_Ten,-Unpublished-,300\r\n" +
		",7,Same_Number_Again,Elsewhere,Sysop_Ten,-Unpublished-,300\r\n"
	archive(t, map[string]string{
		"fidonet/2026/nodelist.002": withPoints,
		"fidonet/2026/nodelist.009": strings.Replace(second, "Day number 002", "Day number 009", 1),
	})
	files, err := walkArchive()
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("%d files, want 2", len(files))
	}
	shared := newNodelistParser()
	for round := 0; round < 2; round++ { // the second round follows the other file
		for _, f := range files {
			fresh, reused := goldenNodelist(f, nil), goldenNodelist(f, shared)
			if !reflect.DeepEqual(fresh, reused) {
				t.Errorf("round %d, %s:\n fresh  %+v\n reused %+v", round, f.Path, fresh, reused)
			}
		}
	}
}

// A run that cannot start must leave an existing manifest alone.
func TestRunLeavesTheManifestAloneWhenItCannotStart(t *testing.T) {
	out := filepath.Join(t.TempDir(), "baseline.jsonl")
	if err := os.WriteFile(out, []byte("a baseline\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	if err := cmdRun([]string{"-root", "no-such-directory", "-out", out}); err == nil {
		t.Fatal("a run on a missing root succeeded")
	}
	if got, _ := os.ReadFile(out); string(got) != "a baseline\n" {
		t.Errorf("the manifest now reads %q", got)
	}
	root := t.TempDir()
	if err := cmdRun([]string{"-root", root, "-only", "(", "-out", out}); err == nil {
		t.Fatal("a run with a broken -only succeeded")
	}
	if got, _ := os.ReadFile(out); string(got) != "a baseline\n" {
		t.Errorf("the manifest now reads %q", got)
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(out), "*.tmp"))
	if len(left) != 0 {
		t.Errorf("temporary files left behind: %v", left)
	}
}

// And a run that finishes replaces it whole.
func TestRunWritesTheManifest(t *testing.T) {
	out := filepath.Join(t.TempDir(), "manifest.jsonl")
	archive(t, map[string]string{"fidonet/2026/nodelist.002": withPoints})
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for _, reuse := range []string{"-reuse=false", "-reuse=true"} {
		if err := cmdRun([]string{"-root", root, "-workers", "2", reuse, "-out", out}); err != nil {
			t.Fatal(err)
		}
		text, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(text)), "\n")
		if len(lines) != 2 || !strings.Contains(lines[1], `"points":3`) || !strings.Contains(lines[1], `"nodes":4`) {
			t.Errorf("%s: manifest:\n%s", reuse, text)
		}
		left, _ := filepath.Glob(filepath.Join(filepath.Dir(out), "*.tmp"))
		if len(left) != 0 {
			t.Errorf("temporary files left behind: %v", left)
		}
	}
}

// A list marked bad sits beside the good one for the same day. The walk
// passes it over, as the importer does, and the good one is imported.
func TestAListMarkedBadIsPassedOver(t *testing.T) {
	archive(t, map[string]string{
		"fidonet/2026/nodelist.002.bad": strings.Replace(withPoints, "Test_Zone", "Bad_Zone", 1),
		"fidonet/2026/nodelist.002":     withPoints,
	})
	files, err := walkArchive()
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, f := range files {
		kinds[f.Path] = f.Kind
	}
	if kinds["fidonet/2026/nodelist.002.bad"] != kindIgnored || kinds["fidonet/2026/nodelist.002"] != kindNodelist {
		t.Fatalf("kinds %v; want the bad list ignored and the good one a nodelist", kinds)
	}
	var rows []row
	for _, f := range files {
		if f.Kind == kindNodelist {
			rows = append(rows, goldenNodelist(f, nil))
		}
	}
	applyDateGates(rows)
	if len(rows) != 1 || rows[0].Disposition != dispImport {
		t.Errorf("%+v; want the good list imported", rows)
	}
}
