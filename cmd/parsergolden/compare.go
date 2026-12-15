package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
)

// errDiffers is what compare returns when the manifests disagree: an exit
// status of 1, with the differences already printed.
var errDiffers = errors.New("manifests differ")

type manifest struct {
	settings settings
	order    []string
	rows     map[string]map[string]any
}

// loadManifest reads a manifest as generic JSON objects, so that comparing
// does not depend on the row layout of the tool that happens to run it: a
// manifest written before a column was added still compares, and the new
// column shows up as a difference.
func loadManifest(path string) (*manifest, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	m := &manifest{rows: make(map[string]map[string]any)}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	line := 0
	for scanner.Scan() {
		line++
		if line == 1 {
			if err := json.Unmarshal(scanner.Bytes(), &m.settings); err != nil || m.settings.Manifest == 0 {
				return nil, fmt.Errorf("%s: first line is not a manifest header", path)
			}
			continue
		}
		var r map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &r); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, line, err)
		}
		p, _ := r["path"].(string)
		if p == "" {
			return nil, fmt.Errorf("%s:%d: row without a path", path, line)
		}
		if _, dup := m.rows[p]; dup {
			return nil, fmt.Errorf("%s:%d: %s listed twice", path, line, p)
		}
		m.order = append(m.order, p)
		m.rows[p] = r
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if line == 0 {
		return nil, fmt.Errorf("%s: empty", path)
	}
	return m, nil
}

// changedFields names the columns in which two rows differ.
func changedFields(a, b map[string]any) []string {
	seen := make(map[string]bool)
	var changed []string
	for k, v := range a {
		seen[k] = true
		if !reflect.DeepEqual(v, b[k]) {
			changed = append(changed, k)
		}
	}
	for k := range b {
		if !seen[k] {
			changed = append(changed, k)
		}
	}
	sort.Strings(changed)
	return changed
}

func show(v any) string {
	if v == nil {
		return "-"
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func loadExpected(path string) (map[string]bool, error) {
	expected := make(map[string]bool)
	if path == "" {
		return expected, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// A reviewed list may carry a note after the path.
		expected[strings.Fields(line)[0]] = true
	}
	return expected, scanner.Err()
}

func cmdCompare(args []string) error {
	fs := flag.NewFlagSet("compare", flag.ExitOnError)
	expectedPath := fs.String("expected", "", "file of paths that are allowed to differ, one per line (# comments, notes after the path)")
	allowColumns := fs.String("allow-columns", "", "columns that are allowed to differ, comma-separated: a file that changed in these only is expected")
	quiet := fs.Bool("quiet", false, "print the summary only")
	// Accept the flags on either side of the two manifests.
	var paths []string
	for len(args) > 0 {
		_ = fs.Parse(args) // ExitOnError: it does not return on failure
		if fs.NArg() == 0 {
			break
		}
		paths = append(paths, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if len(paths) != 2 {
		return errors.New("compare takes two manifests")
	}

	old, err := loadManifest(paths[0])
	if err != nil {
		return err
	}
	cur, err := loadManifest(paths[1])
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(old.settings, cur.settings) {
		return fmt.Errorf("the manifests were made under different settings:\n  %s: %s\n  %s: %s",
			paths[0], show(old.settings), paths[1], show(cur.settings))
	}
	expected, err := loadExpected(*expectedPath)
	if err != nil {
		return err
	}
	allowed := make(map[string]bool)
	for _, c := range strings.Split(*allowColumns, ",") {
		if c = strings.TrimSpace(c); c != "" {
			allowed[c] = true
		}
	}
	onlyAllowed := func(fields []string) bool {
		for _, f := range fields {
			if !allowed[f] {
				return false
			}
		}
		return len(allowed) > 0
	}

	w := bufio.NewWriter(os.Stdout)
	defer w.Flush()

	bySet := make(map[string]int)
	changed, added, removed, unexpected := 0, 0, 0, 0
	seenExpected := make(map[string]bool)
	note := func(path string) string {
		if expected[path] {
			seenExpected[path] = true
			return " (expected)"
		}
		unexpected++
		return ""
	}

	for _, path := range old.order {
		a := old.rows[path]
		b, ok := cur.rows[path]
		if !ok {
			removed++
			tag := note(path)
			if !*quiet {
				fmt.Fprintf(w, "removed  %s%s\n", path, tag)
			}
			continue
		}
		fields := changedFields(a, b)
		if len(fields) == 0 {
			continue
		}
		changed++
		bySet[strings.Join(fields, ",")]++
		tag := " (expected: allowed columns only)"
		if !onlyAllowed(fields) {
			tag = note(path)
		}
		if !*quiet {
			fmt.Fprintf(w, "changed  %s%s\n", path, tag)
			for _, f := range fields {
				fmt.Fprintf(w, "    %-24s %s -> %s\n", f, show(a[f]), show(b[f]))
			}
		}
	}
	for _, path := range cur.order {
		if _, ok := old.rows[path]; !ok {
			added++
			tag := note(path)
			if !*quiet {
				fmt.Fprintf(w, "added    %s%s\n", path, tag)
			}
		}
	}

	fmt.Fprintf(w, "%d files before, %d after: %d changed, %d added, %d removed\n",
		len(old.order), len(cur.order), changed, added, removed)
	if changed > 0 {
		sets := make([]string, 0, len(bySet))
		for s := range bySet {
			sets = append(sets, s)
		}
		sort.Slice(sets, func(i, j int) bool {
			if bySet[sets[i]] != bySet[sets[j]] {
				return bySet[sets[i]] > bySet[sets[j]]
			}
			return sets[i] < sets[j]
		})
		fmt.Fprintln(w, "changed columns:")
		for _, s := range sets {
			fmt.Fprintf(w, "  %6d  %s\n", bySet[s], s)
		}
	}
	stale := 0
	for path := range expected {
		if !seenExpected[path] {
			stale++
		}
	}
	if *expectedPath != "" {
		fmt.Fprintf(w, "expected list: %d entries, %d did not differ\n", len(expected), stale)
	}
	if *expectedPath != "" || len(allowed) > 0 {
		fmt.Fprintf(w, "%d differences are not expected\n", unexpected)
	}

	if unexpected > 0 {
		return errDiffers
	}
	return nil
}
