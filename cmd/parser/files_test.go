package main

import (
	"regexp"
	"testing"
)

func TestIsNodelistFile(t *testing.T) {
	fidonet := regexp.MustCompile(`(?i)^nodelist`)
	other := regexp.MustCompile(`(?i)^fsxnet\.\d{3}$`)
	for _, tc := range []struct {
		path    string
		pattern *regexp.Regexp
		want    bool
	}{
		{"fidonet/2014/nodelist.357.gz", fidonet, true},
		{"fidonet/2014/NODELIST.357", fidonet, true},
		{"nodelist.z57", fidonet, true},
		// Marked bad by whoever keeps the archive: not a list to import,
		// whatever the pattern says.
		{"fidonet/2014/nodelist.357.bad.gz", fidonet, false},
		{"fidonet/2014/NODELIST.357.BAD", fidonet, false},
		{"fsxnet/2026/fsxnet.212.gz", other, true},
		{"fsxnet/2026/fsxnet.212.bad.gz", other, false},
		{"fsxnet/2026/fsxnet.txt", other, false},
		{"fidonet/2014/readme.txt", fidonet, false},
	} {
		if got := isNodelistFile(tc.path, tc.pattern); got != tc.want {
			t.Errorf("isNodelistFile(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}
