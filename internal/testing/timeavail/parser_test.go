package timeavail

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// The letter table of FTS-5001 section 5.7, which the nodelist reprints.
func TestParseTFlagLetters(t *testing.T) {
	p := NewParser(2)
	for i := 0; i < 24; i++ {
		for _, half := range []int{0, 30} {
			letter := byte('A' + i)
			if half != 0 {
				letter = byte('a' + i)
			}
			want := fmt.Sprintf("%02d:%02d", i, half)
			other := byte('A' + (i+12)%24)
			if w := p.parseTFlag("T" + string([]byte{letter, other})); w == nil || w.StartUTC.Format("15:04") != want {
				t.Errorf("T%c%c starts at %v, want %s", letter, other, w, want)
			}
			if w := p.parseTFlag("T" + string([]byte{other, letter})); w == nil || w.EndUTC.Format("15:04") != want {
				t.Errorf("T%c%c ends at %v, want %s", other, letter, w, want)
			}
		}
	}
	for _, flag := range []string{"", "T", "TA", "TABC", "TEL", "TCP", "TAA", "T1B", "tAB", "XAB", "TRACE"} {
		if w := p.parseTFlag(flag); w != nil {
			t.Errorf("%q read as hours %s", flag, FormatTimeWindow(*w))
		}
	}
}

// When a node may be called, from flags as nodelists write them. Every minute
// of the day is checked, so a window that is too wide fails as well.
func TestCallableHours(t *testing.T) {
	tests := []struct {
		flags string
		hours string // UTC, half-open
	}{
		{"CM,TWC", "00:00-24:00"},
		{"XX", "02:30-03:30"},
		{"XX,TEL", "02:30-03:30"},
		{"TuB", "20:30-01:00 02:30-03:30"}, // the example in FTS-5001
		{"XX,MO,LO,TWC", "22:00-02:00 02:30-03:30"},
		{"XX,TVE", "21:00-04:00"},
		{"MO,TAb", "00:00-01:30 02:30-03:30"},
		{"XX,TTc", "19:00-03:30"},
		{"XX,TTE", "19:00-04:00"},
		{"XX,MO,TQd,U,NEC", "16:00-03:30"},
		{"XX,TPA", "15:00-00:00 02:30-03:30"},
		{"TMN,TAB", "00:00-01:00 02:30-03:30 12:00-13:00"},
		{"#09", "02:30-03:30 09:00-10:00"},
		{"!02#09", "02:30-03:30 09:00-10:00"},
	}
	for _, tt := range tests {
		avail, err := ParseAvailability(strings.Split(tt.flags, ","), 2, "+74951234567")
		if err != nil {
			t.Fatalf("%s: %v", tt.flags, err)
		}
		for m := 0; m < 24*60; m++ {
			// 2024-01-05 is a Friday: the week's end must not matter.
			for day := 5; day <= 8; day++ {
				now := time.Date(2024, 1, day, m/60, m%60, 0, 0, time.UTC)
				if got, want := avail.IsCallableNow(now), inHours(t, tt.hours, m); got != want {
					t.Fatalf("%s at %s: callable %v, want %v", tt.flags, now.Format("Mon 15:04"), got, want)
				}
			}
		}
	}
}

func inHours(t *testing.T, hours string, minute int) bool {
	t.Helper()
	for _, span := range strings.Fields(hours) {
		var h1, m1, h2, m2 int
		if _, err := fmt.Sscanf(span, "%d:%d-%d:%d", &h1, &m1, &h2, &m2); err != nil {
			t.Fatal(err)
		}
		from, until := h1*60+m1, h2*60+m2
		if from < until && minute >= from && minute < until || from >= until && (minute >= from || minute < until) {
			return true
		}
	}
	return false
}

func TestNarrowed(t *testing.T) {
	avail, _ := ParseAvailability([]string{"TVA"}, 2, "+74951234567")
	narrow := avail.Narrowed(5 * time.Minute)
	for at, want := range map[string]bool{
		"21:00": false, "21:04": false, "21:05": true, "23:54": true, "23:55": false, "00:00": false,
		"02:30": false, "02:35": true, "03:24": true, "03:25": false,
	} {
		now, _ := time.Parse("2006-01-02 15:04", "2024-01-05 "+at)
		if got := narrow.IsCallableNow(now); got != want {
			t.Errorf("%s: callable %v, want %v", at, got, want)
		}
	}
	if opening, _ := time.Parse("2006-01-02 15:04", "2024-01-05 21:00"); !avail.IsCallableNow(opening) {
		t.Error("the original was changed")
	}
	// Mail hour is too short to give up 20 minutes at each end.
	wide := avail.Narrowed(20 * time.Minute)
	for at, want := range map[string]bool{"02:30": true, "03:29": true, "21:19": false, "21:20": true} {
		now, _ := time.Parse("2006-01-02 15:04", "2024-01-05 "+at)
		if got := wide.IsCallableNow(now); got != want {
			t.Errorf("20 minutes, %s: callable %v, want %v", at, got, want)
		}
	}
	cm, _ := ParseAvailability([]string{"CM"}, 2, "+74951234567")
	if !cm.Narrowed(5 * time.Minute).IsCallableNow(time.Date(2024, 1, 5, 12, 0, 0, 0, time.UTC)) {
		t.Error("a CM node must stay callable at any time")
	}
}

func TestParseAvailability(t *testing.T) {
	tests := []struct {
		name        string
		flags       []string
		zone        int
		phoneNumber string
		expectCM    bool
		expectICM   bool
		expectZMH   bool
		windowCount int
	}{
		{
			name:        "CM flag - always available",
			flags:       []string{"CM"},
			zone:        2,
			phoneNumber: "+1234567890",
			expectCM:    true,
			expectICM:   false,
			expectZMH:   false,
			windowCount: 0,
		},
		{
			name:        "ICM flag - IP only 24/7",
			flags:       []string{"ICM"},
			zone:        2,
			phoneNumber: "",
			expectCM:    false,
			expectICM:   true,
			expectZMH:   false,
			windowCount: 0,
		},
		{
			name:        "ZMH flag - zone mail hour",
			flags:       []string{"ZMH"},
			zone:        2,
			phoneNumber: "",
			expectCM:    false,
			expectICM:   false,
			expectZMH:   true,
			windowCount: 1,
		},
		{
			name:        "T-flag",
			flags:       []string{"TAG"},
			zone:        2,
			phoneNumber: "",
			expectCM:    false,
			expectICM:   false,
			expectZMH:   false,
			windowCount: 1,
		},
		{
			name:        "Multiple T-flags",
			flags:       []string{"TAB", "TBC"},
			zone:        2,
			phoneNumber: "",
			windowCount: 1, // These get merged since they're consecutive
		},
		{
			name:        "Number flag #09",
			flags:       []string{"#09"},
			zone:        2,
			phoneNumber: "",
			windowCount: 1,
		},
		{
			name:        "Combined flags",
			flags:       []string{"ZMH", "TAB", "#09"},
			zone:        2,
			phoneNumber: "",
			windowCount: 3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			availability, err := ParseAvailability(tt.flags, tt.zone, tt.phoneNumber)
			if err != nil {
				t.Errorf("ParseAvailability() error = %v", err)
				return
			}

			if availability.IsCM != tt.expectCM {
				t.Errorf("IsCM = %v, want %v", availability.IsCM, tt.expectCM)
			}
			if availability.IsICM != tt.expectICM {
				t.Errorf("IsICM = %v, want %v", availability.IsICM, tt.expectICM)
			}
			if len(availability.Windows) != tt.windowCount {
				t.Errorf("Windows count = %v, want %v", len(availability.Windows), tt.windowCount)
			}
		})
	}
}

func TestIsCallableNow(t *testing.T) {
	tests := []struct {
		name       string
		avail      *NodeAvailability
		testTime   time.Time
		expectCall bool
	}{
		{
			name: "CM node - always callable",
			avail: &NodeAvailability{
				IsCM: true,
			},
			testTime:   time.Now(),
			expectCall: true,
		},
		{
			name: "No restrictions",
			avail: &NodeAvailability{
				Windows: []TimeWindow{},
			},
			testTime:   time.Now(),
			expectCall: true,
		},
		{
			name: "Within window",
			avail: &NodeAvailability{
				Windows: []TimeWindow{
					{
						StartUTC: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC),
						EndUTC:   time.Date(2024, 1, 1, 18, 0, 0, 0, time.UTC),
						Days:     allDays(),
					},
				},
			},
			testTime:   time.Date(2024, 1, 1, 14, 0, 0, 0, time.UTC),
			expectCall: true,
		},
		{
			name: "Outside window",
			avail: &NodeAvailability{
				Windows: []TimeWindow{
					{
						StartUTC: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC),
						EndUTC:   time.Date(2024, 1, 1, 18, 0, 0, 0, time.UTC),
						Days:     allDays(),
					},
				},
			},
			testTime:   time.Date(2024, 1, 1, 20, 0, 0, 0, time.UTC),
			expectCall: false,
		},
		{
			// Bug: overnight window 19:00-08:00 on weekdays; Saturday 02:00 is
			// the "after midnight" portion of Friday's window → should be callable
			name: "Overnight weekday window - Saturday 02:00 (Friday overflow)",
			avail: &NodeAvailability{
				Windows: []TimeWindow{
					{
						StartUTC: time.Date(2024, 1, 1, 19, 0, 0, 0, time.UTC),
						EndUTC:   time.Date(2024, 1, 1, 8, 0, 0, 0, time.UTC),
						Days:     weekdays(),
					},
				},
			},
			// 2024-01-06 is a Saturday
			testTime:   time.Date(2024, 1, 6, 2, 0, 0, 0, time.UTC),
			expectCall: true,
		},
		{
			// Saturday 10:00 — outside the overnight window entirely
			name: "Overnight weekday window - Saturday 10:00 (outside)",
			avail: &NodeAvailability{
				Windows: []TimeWindow{
					{
						StartUTC: time.Date(2024, 1, 1, 19, 0, 0, 0, time.UTC),
						EndUTC:   time.Date(2024, 1, 1, 8, 0, 0, 0, time.UTC),
						Days:     weekdays(),
					},
				},
			},
			testTime:   time.Date(2024, 1, 6, 10, 0, 0, 0, time.UTC),
			expectCall: false,
		},
		{
			// Saturday 20:00 — weekend, window only covers weekdays
			name: "Overnight weekday window - Saturday 20:00 (weekend, no start)",
			avail: &NodeAvailability{
				Windows: []TimeWindow{
					{
						StartUTC: time.Date(2024, 1, 1, 19, 0, 0, 0, time.UTC),
						EndUTC:   time.Date(2024, 1, 1, 8, 0, 0, 0, time.UTC),
						Days:     weekdays(),
					},
				},
			},
			testTime:   time.Date(2024, 1, 6, 20, 0, 0, 0, time.UTC),
			expectCall: false,
		},
		{
			// Sunday 03:00 — overflow from Saturday, but Saturday is not in weekdays
			name: "Overnight weekday window - Sunday 03:00 (Saturday not in window)",
			avail: &NodeAvailability{
				Windows: []TimeWindow{
					{
						StartUTC: time.Date(2024, 1, 1, 19, 0, 0, 0, time.UTC),
						EndUTC:   time.Date(2024, 1, 1, 8, 0, 0, 0, time.UTC),
						Days:     weekdays(),
					},
				},
			},
			// 2024-01-07 is a Sunday
			testTime:   time.Date(2024, 1, 7, 3, 0, 0, 0, time.UTC),
			expectCall: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.avail.IsCallableNow(tt.testTime); got != tt.expectCall {
				t.Errorf("IsCallableNow() = %v, want %v", got, tt.expectCall)
			}
		})
	}
}

func TestWindowMerger(t *testing.T) {
	merger := NewWindowMerger()

	// Add overlapping windows
	merger.AddWindow(TimeWindow{
		StartUTC: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC),
		EndUTC:   time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC),
		Source:   SourceTFlag,
		Days:     allDays(),
	})
	merger.AddWindow(TimeWindow{
		StartUTC: time.Date(2024, 1, 1, 11, 30, 0, 0, time.UTC),
		EndUTC:   time.Date(2024, 1, 1, 14, 0, 0, 0, time.UTC),
		Source:   SourceTFlag,
		Days:     allDays(),
	})

	merged := merger.Merge()

	if len(merged) != 1 {
		t.Errorf("Expected 1 merged window, got %d", len(merged))
	}

	if merged[0].StartUTC.Hour() != 10 || merged[0].EndUTC.Hour() != 14 {
		t.Errorf("Merged window has wrong times: %v to %v", merged[0].StartUTC, merged[0].EndUTC)
	}
}

func TestZMHDefaults(t *testing.T) {
	tests := []struct {
		zone       int
		wantStart  int
		wantStartM int // minute
		wantEnd    int
		wantEndM   int // minute
	}{
		{zone: 1, wantStart: 9, wantStartM: 0, wantEnd: 10, wantEndM: 0},
		{zone: 2, wantStart: 2, wantStartM: 30, wantEnd: 3, wantEndM: 30}, // 02:30-03:30 UTC
		{zone: 3, wantStart: 18, wantStartM: 0, wantEnd: 19, wantEndM: 0},
		{zone: 4, wantStart: 8, wantStartM: 0, wantEnd: 9, wantEndM: 0},
		{zone: 5, wantStart: 2, wantStartM: 30, wantEnd: 3, wantEndM: 30}, // Same as Zone 2
		{zone: 6, wantStart: 22, wantStartM: 0, wantEnd: 23, wantEndM: 0},
		{zone: 999, wantStart: 2, wantStartM: 30, wantEnd: 3, wantEndM: 30}, // Default = Zone 2
	}

	for _, tt := range tests {
		t.Run(fmt.Sprintf("Zone %d", tt.zone), func(t *testing.T) {
			window := GetZMHWindow(tt.zone)
			if window == nil {
				t.Fatal("GetZMHWindow returned nil")
			}
			if window.StartUTC.Hour() != tt.wantStart {
				t.Errorf("Start hour = %d, want %d", window.StartUTC.Hour(), tt.wantStart)
			}
			if window.StartUTC.Minute() != tt.wantStartM {
				t.Errorf("Start minute = %d, want %d", window.StartUTC.Minute(), tt.wantStartM)
			}
			if window.EndUTC.Hour() != tt.wantEnd {
				t.Errorf("End hour = %d, want %d", window.EndUTC.Hour(), tt.wantEnd)
			}
			if window.EndUTC.Minute() != tt.wantEndM {
				t.Errorf("End minute = %d, want %d", window.EndUTC.Minute(), tt.wantEndM)
			}
			if window.Source != SourceZMH {
				t.Errorf("Source = %s, want %s", window.Source, SourceZMH)
			}
		})
	}
}

func TestParseNumberFlag(t *testing.T) {
	parser := NewParser(2)

	tests := []struct {
		flag     string
		wantHour int
		wantNil  bool
	}{
		{"#09", 9, false},
		{"#00", 0, false},
		{"#23", 23, false},
		{"#24", 0, true}, // Invalid hour
		{"#99", 0, true}, // Invalid hour
		{"#9", 0, true},  // Wrong format
		{"09", 0, true},  // Missing #
		{"#AB", 0, true}, // Not a number
	}

	for _, tt := range tests {
		t.Run(tt.flag, func(t *testing.T) {
			windows := parser.parseMailPeriods(tt.flag)
			if tt.wantNil {
				if len(windows) != 0 {
					t.Errorf("Expected no window for %s, got %v", tt.flag, windows)
				}
			} else {
				if len(windows) != 1 {
					t.Errorf("Expected one window for %s, got %v", tt.flag, windows)
				} else if windows[0].StartUTC.Hour() != tt.wantHour {
					t.Errorf("Start hour = %d, want %d", windows[0].StartUTC.Hour(), tt.wantHour)
				}
			}
		})
	}
}

func TestZMHDefaultBehavior(t *testing.T) {
	// Test that PSTN nodes without CM and without time flags get ZMH as default
	// Per FidoNet standards (FRL-1017)
	tests := []struct {
		name          string
		flags         []string
		zone          int
		phoneNumber   string
		expectZMH     bool
		expectDefault bool // IsDefaultZMH flag
		windowCount   int
	}{
		{
			name:          "PSTN node without flags - should get ZMH default",
			flags:         []string{},
			zone:          2,
			phoneNumber:   "+1234567890",
			expectZMH:     true,
			expectDefault: true,
			windowCount:   1,
		},
		{
			name:          "PSTN node with only modem flags - should get ZMH default",
			flags:         []string{"V34", "V42B"},
			zone:          2,
			phoneNumber:   "+1234567890",
			expectZMH:     true,
			expectDefault: true,
			windowCount:   1,
		},
		{
			name:          "IP-only node without flags - no ZMH needed",
			flags:         []string{"IBN"},
			zone:          2,
			phoneNumber:   "",
			expectZMH:     false,
			expectDefault: false,
			windowCount:   0,
		},
		{
			name:          "ICM node without phone - IP 24/7, no PSTN",
			flags:         []string{"ICM", "IBN"},
			zone:          2,
			phoneNumber:   "",
			expectZMH:     false,
			expectDefault: false,
			windowCount:   0,
		},
		{
			name:          "ICM dual-capable node - PSTN gets ZMH default",
			flags:         []string{"ICM", "IBN"},
			zone:          2,
			phoneNumber:   "+1234567890",
			expectZMH:     true,
			expectDefault: true,
			windowCount:   1,
		},
		{
			name:          "CM node - always available, no ZMH needed",
			flags:         []string{"CM"},
			zone:          2,
			phoneNumber:   "+1234567890",
			expectZMH:     false,
			expectDefault: false,
			windowCount:   0,
		},
		{
			name:          "Node with Txy flag - that window and ZMH",
			flags:         []string{"TAB"},
			zone:          2,
			phoneNumber:   "+1234567890",
			expectZMH:     true, // the hours are in addition to ZMH
			expectDefault: false,
			windowCount:   2,
		},
		{
			name:          "Node with explicit ZMH flag - not a default",
			flags:         []string{"ZMH"},
			zone:          2,
			phoneNumber:   "+1234567890",
			expectZMH:     true,
			expectDefault: false, // Explicit ZMH, not default
			windowCount:   1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			availability, err := ParseAvailability(tt.flags, tt.zone, tt.phoneNumber)
			if err != nil {
				t.Fatalf("ParseAvailability() error = %v", err)
			}

			if len(availability.Windows) != tt.windowCount {
				t.Errorf("Windows count = %d, want %d", len(availability.Windows), tt.windowCount)
			}

			if availability.IsDefaultZMH != tt.expectDefault {
				t.Errorf("IsDefaultZMH = %v, want %v", availability.IsDefaultZMH, tt.expectDefault)
			}

			// Check if ZMH window is present
			hasZMH := false
			for _, w := range availability.Windows {
				if w.Source == SourceZMH {
					hasZMH = true
					break
				}
			}
			if hasZMH != tt.expectZMH {
				t.Errorf("Has ZMH window = %v, want %v", hasZMH, tt.expectZMH)
			}
		})
	}
}

func weekdays() []time.Weekday {
	return []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday}
}
