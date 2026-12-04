package parser

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/nodelistdb/internal/database"
)

// TestINAPortSplit: a port written into INA (INA:host:24555) is not part of
// the hostname. The parser stores the bare host and moves the port onto the
// protocol it belongs to.
func TestINAPortSplit(t *testing.T) {
	tests := []struct {
		name      string
		flags     string
		wantINA   []string
		wantPorts map[string][]int
	}{
		{
			name:      "port moves to bare IBN",
			flags:     "CM,MO,INA:many-glacier.dyndns.org:24555,IBN",
			wantINA:   []string{"many-glacier.dyndns.org"},
			wantPorts: map[string][]int{"IBN": {24555}},
		},
		{
			name:      "flag order does not matter",
			flags:     "IBN,INA:hub.example.org:24556",
			wantINA:   []string{"hub.example.org"},
			wantPorts: map[string][]int{"IBN": {24556}},
		},
		{
			name:      "IBN takes the port, ITN keeps its default",
			flags:     "ITN,IBN,INA:bbs.example.org:24556",
			wantINA:   []string{"bbs.example.org"},
			wantPorts: map[string][]int{"IBN": {24556}, "ITN": {23}},
		},
		{
			name:      "sole ITN takes the port",
			flags:     "INA:bbs.example.org:25647,ITN",
			wantINA:   []string{"bbs.example.org"},
			wantPorts: map[string][]int{"ITN": {25647}},
		},
		{
			name:      "IBN with its own port keeps it",
			flags:     "INA:bbs.example.org:24555,IBN:24600",
			wantINA:   []string{"bbs.example.org"},
			wantPorts: map[string][]int{"IBN": {24600}},
		},
		{
			name:      "IBN with its own host keeps its default port",
			flags:     "INA:bbs.example.org:24555,IBN:other.example.org",
			wantINA:   []string{"bbs.example.org"},
			wantPorts: map[string][]int{"IBN": {24554}},
		},
		{
			name:      "plain INA is unchanged",
			flags:     "INA:bbs.example.org,IBN",
			wantINA:   []string{"bbs.example.org"},
			wantPorts: map[string][]int{"IBN": {24554}},
		},
		{
			name:      "unbracketed IPv6 literal is not split",
			flags:     "INA:2001:db8::1,IBN",
			wantINA:   []string{"2001:db8::1"},
			wantPorts: map[string][]int{"IBN": {24554}},
		},
		{
			name:      "bracketed IPv6 literal loses its brackets",
			flags:     "INA:[2001:db8::1],IBN,INO4",
			wantINA:   []string{"2001:db8::1"},
			wantPorts: map[string][]int{"IBN": {24554}},
		},
		{
			name:      "same host with and without port is kept once",
			flags:     "INA:bbs.example.org,INA:bbs.example.org:24555,IBN",
			wantINA:   []string{"bbs.example.org"},
			wantPorts: map[string][]int{"IBN": {24555}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, configJSON := New(false).parseFlagsWithConfig(tt.flags)

			var ic database.InternetConfiguration
			if err := json.Unmarshal(configJSON, &ic); err != nil {
				t.Fatalf("internet_config %s: %v", configJSON, err)
			}
			if got := ic.Defaults["INA"]; !reflect.DeepEqual(got, tt.wantINA) {
				t.Errorf("INA = %q, want %q", got, tt.wantINA)
			}
			for proto, want := range tt.wantPorts {
				var got []int
				for _, d := range ic.Protocols[proto] {
					got = append(got, d.Port)
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%s ports = %v, want %v (config %s)", proto, got, want, configJSON)
				}
			}
		})
	}
}
