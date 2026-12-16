package parser

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nodelistdb/internal/database"
	"github.com/xx25/go-nodelist"
)

func TestSanitizeUTF8(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "valid UTF-8 string",
			input:    "Hello, World!",
			expected: "Hello, World!",
		},
		{
			name:     "empty string",
			input:    "",
			expected: "",
		},
		{
			name:     "UTF-8 with special characters",
			input:    "Café résumé",
			expected: "Café résumé",
		},
		{
			name:     "UTF-8 with emoji",
			input:    "Hello 👋 World",
			expected: "Hello 👋 World",
		},
		{
			name:     "cyrillic characters",
			input:    "Привет мир",
			expected: "Привет мир",
		},
		{
			name:     "invalid UTF-8 sequence",
			input:    "Hello\x80World",
			expected: "Hello?World",
		},
		{
			name:     "multiple invalid sequences",
			input:    "\x80\x81\x82",
			expected: "???",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := sanitizeUTF8(tt.input)
			if result != tt.expected {
				t.Errorf("sanitizeUTF8(%q) = %q, want %q", tt.input, result, tt.expected)
			}
		})
	}
}

func TestDetectFormat(t *testing.T) {
	tests := []struct {
		name      string
		line      string
		firstLine string
		expected  NodelistFormat
	}{
		{
			name:      "modern format with IBN",
			line:      "Hub,1,Test_Hub,City,User,123-4567,9600,CM,IBN:24554",
			firstLine: "",
			expected:  Format2020,
		},
		{
			name:      "modern format with ITN",
			line:      "Hub,1,Test_Hub,City,User,123-4567,9600,CM,ITN",
			firstLine: "",
			expected:  Format2020,
		},
		{
			name:      "modern format with INA",
			line:      "Hub,1,Test_Hub,City,User,123-4567,9600,CM,INA:host.example.com",
			firstLine: "",
			expected:  Format2020,
		},
		{
			name:      "2000s format with V34",
			line:      "Hub,1,Test_Hub,City,User,123-4567,9600,CM,V34",
			firstLine: "",
			expected:  Format2000,
		},
		{
			name:      "2000s format with V90",
			line:      "Hub,1,Test_Hub,City,User,123-4567,9600,CM,V90",
			firstLine: "",
			expected:  Format2000,
		},
		{
			name:      "2000s format with X75",
			line:      "Hub,1,Test_Hub,City,User,123-4567,9600,CM,X75",
			firstLine: "",
			expected:  Format2000,
		},
		{
			name:      "1990s format with XA",
			line:      "Hub,1,Test_Hub,City,User,123-4567,9600,CM,XA",
			firstLine: "",
			expected:  Format1990,
		},
		{
			name:      "1990s format with CM",
			line:      "Hub,1,Test_Hub,City,User,123-4567,9600,CM",
			firstLine: "",
			expected:  Format1990,
		},
		{
			name:      "1990s format with MO",
			line:      "Hub,1,Test_Hub,City,User,123-4567,9600,MO",
			firstLine: "",
			expected:  Format1990,
		},
		{
			name:      "1986 format with XP colon flag",
			line:      "Hub,1,Test_Hub,City,User,123-4567,9600,XP:",
			firstLine: "",
			expected:  Format1986,
		},
		{
			name:      "default to 1990s format",
			line:      "Hub,1,Test_Hub,City,User,123-4567,9600",
			firstLine: "",
			expected:  Format1990,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := detectFormat(tt.line, tt.firstLine)
			if result != tt.expected {
				t.Errorf("detectFormat(%q, %q) = %v, want %v", tt.line, tt.firstLine, result, tt.expected)
			}
		})
	}
}

func TestParseError(t *testing.T) {
	t.Run("Error with line number", func(t *testing.T) {
		err := NewParseError("test.txt", 42, "invalid field")
		expected := "parse error at test.txt:42: invalid field"
		if err.Error() != expected {
			t.Errorf("Error() = %q, want %q", err.Error(), expected)
		}
	})

	t.Run("Error without line number", func(t *testing.T) {
		err := NewParseError("test.txt", 0, "file-level error")
		expected := "parse error in test.txt: file-level error"
		if err.Error() != expected {
			t.Errorf("Error() = %q, want %q", err.Error(), expected)
		}
	})

	t.Run("Error with cause", func(t *testing.T) {
		cause := errors.New("underlying error")
		err := NewParseErrorWithCause("test.txt", 10, "wrapper", cause)
		if err.Unwrap() != cause {
			t.Errorf("Unwrap() = %v, want %v", err.Unwrap(), cause)
		}
	})

	t.Run("Field error", func(t *testing.T) {
		err := NewFieldParseError("test.txt", 5, "zone", "abc", "not a number")
		if err.Field != "zone" {
			t.Errorf("Field = %q, want %q", err.Field, "zone")
		}
		if err.Value != "abc" {
			t.Errorf("Value = %q, want %q", err.Value, "abc")
		}
	})
}

func TestFileError(t *testing.T) {
	t.Run("Basic error", func(t *testing.T) {
		cause := errors.New("permission denied")
		err := NewFileError("/path/to/file", "open", "cannot open file", cause)

		expected := "file open error: cannot open file"
		if err.Error() != expected {
			t.Errorf("Error() = %q, want %q", err.Error(), expected)
		}

		if err.Unwrap() != cause {
			t.Errorf("Unwrap() = %v, want %v", err.Unwrap(), cause)
		}

		if err.Path != "/path/to/file" {
			t.Errorf("Path = %q, want %q", err.Path, "/path/to/file")
		}
	})
}

func TestDateError(t *testing.T) {
	t.Run("Basic error", func(t *testing.T) {
		err := NewDateError("filename", "nodelist.abc", "invalid day number")

		expected := "date error from filename: invalid day number"
		if err.Error() != expected {
			t.Errorf("Error() = %q, want %q", err.Error(), expected)
		}

		if err.Source != "filename" {
			t.Errorf("Source = %q, want %q", err.Source, "filename")
		}

		if err.Value != "nodelist.abc" {
			t.Errorf("Value = %q, want %q", err.Value, "nodelist.abc")
		}
	})
}

func TestConversionError(t *testing.T) {
	t.Run("Basic error", func(t *testing.T) {
		cause := errors.New("strconv error")
		err := NewConversionError("zone", "abc", "int", cause)

		expected := "cannot convert zone='abc' to int"
		if err.Error() != expected {
			t.Errorf("Error() = %q, want %q", err.Error(), expected)
		}

		if err.Unwrap() != cause {
			t.Errorf("Unwrap() = %v, want %v", err.Unwrap(), cause)
		}
	})

	t.Run("WithValue", func(t *testing.T) {
		orig := ErrInvalidZone
		withVal := orig.WithValue("999999")

		if withVal.Value != "999999" {
			t.Errorf("Value = %q, want %q", withVal.Value, "999999")
		}
		if withVal.Field != "zone" {
			t.Errorf("Field = %q, want %q", withVal.Field, "zone")
		}
	})
}

func TestParseInt(t *testing.T) {
	tests := []struct {
		name      string
		field     string
		value     string
		expected  int
		wantError bool
	}{
		{
			name:      "valid positive integer",
			field:     "zone",
			value:     "42",
			expected:  42,
			wantError: false,
		},
		{
			name:      "valid zero",
			field:     "node",
			value:     "0",
			expected:  0,
			wantError: false,
		},
		{
			name:      "valid negative integer",
			field:     "offset",
			value:     "-10",
			expected:  -10,
			wantError: false,
		},
		{
			name:      "empty string",
			field:     "zone",
			value:     "",
			expected:  0,
			wantError: true,
		},
		{
			name:      "non-numeric string",
			field:     "zone",
			value:     "abc",
			expected:  0,
			wantError: true,
		},
		{
			name:      "float value",
			field:     "zone",
			value:     "3.14",
			expected:  0,
			wantError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := ParseInt(tt.field, tt.value)

			if tt.wantError {
				if err == nil {
					t.Errorf("ParseInt(%q, %q) expected error, got nil", tt.field, tt.value)
				}
				var convErr *ConversionError
				if !errors.As(err, &convErr) {
					t.Errorf("ParseInt(%q, %q) error type = %T, want *ConversionError", tt.field, tt.value, err)
				}
			} else {
				if err != nil {
					t.Errorf("ParseInt(%q, %q) unexpected error: %v", tt.field, tt.value, err)
				}
				if result != tt.expected {
					t.Errorf("ParseInt(%q, %q) = %d, want %d", tt.field, tt.value, result, tt.expected)
				}
			}
		})
	}
}

func TestParseUint32(t *testing.T) {
	tests := []struct {
		name      string
		field     string
		value     string
		expected  uint32
		wantError bool
	}{
		{
			name:      "valid positive integer",
			field:     "speed",
			value:     "9600",
			expected:  9600,
			wantError: false,
		},
		{
			name:      "valid zero",
			field:     "speed",
			value:     "0",
			expected:  0,
			wantError: false,
		},
		{
			name:      "max uint32",
			field:     "speed",
			value:     "4294967295",
			expected:  4294967295,
			wantError: false,
		},
		{
			name:      "empty string",
			field:     "speed",
			value:     "",
			expected:  0,
			wantError: true,
		},
		{
			name:      "negative number",
			field:     "speed",
			value:     "-1",
			expected:  0,
			wantError: true,
		},
		{
			name:      "non-numeric string",
			field:     "speed",
			value:     "fast",
			expected:  0,
			wantError: true,
		},
		{
			name:      "overflow",
			field:     "speed",
			value:     "4294967296",
			expected:  0,
			wantError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := ParseUint32(tt.field, tt.value)

			if tt.wantError {
				if err == nil {
					t.Errorf("ParseUint32(%q, %q) expected error, got nil", tt.field, tt.value)
				}
				var convErr *ConversionError
				if !errors.As(err, &convErr) {
					t.Errorf("ParseUint32(%q, %q) error type = %T, want *ConversionError", tt.field, tt.value, err)
				}
			} else {
				if err != nil {
					t.Errorf("ParseUint32(%q, %q) unexpected error: %v", tt.field, tt.value, err)
				}
				if result != tt.expected {
					t.Errorf("ParseUint32(%q, %q) = %d, want %d", tt.field, tt.value, result, tt.expected)
				}
			}
		})
	}
}

func TestParserExtractYearFromPath(t *testing.T) {
	p := New(false)

	tests := []struct {
		name     string
		path     string
		expected int
	}{
		{"4-digit year in path", "/data/nodelists/1989/nodelist.001", 1989},
		{"4-digit year 2024", "/data/nodelists/2024/nodelist.001", 2024},
		{"no year in path", "/data/nodelists/nodelist.001", 0},
		{"2-digit year 89", "nodelist.89", 1989},
		{"2-digit year 99", "nodelist.99", 1999},
		{"2-digit year 00", "nodelist.00", 2000},
		{"2-digit year 24", "nodelist.24", 2024},
		{"year in filename only", "1995/nodelist.001", 1995},
		{"multiple years takes first", "/1990/2000/nodelist.001", 1990},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := p.extractYearFromPath(tt.path)
			if result != tt.expected {
				t.Errorf("extractYearFromPath(%q) = %d, want %d", tt.path, result, tt.expected)
			}
		})
	}
}

func TestParseProtocolValue(t *testing.T) {
	p := New(false)

	tests := []struct {
		name     string
		value    string
		wantAddr string
		wantPort int
	}{
		{
			name:     "port only",
			value:    "24554",
			wantAddr: "",
			wantPort: 24554,
		},
		{
			name:     "hostname only",
			value:    "bbs.example.com",
			wantAddr: "bbs.example.com",
			wantPort: 0,
		},
		{
			name:     "hostname with port",
			value:    "bbs.example.com:24555",
			wantAddr: "bbs.example.com",
			wantPort: 24555,
		},
		{
			name:     "IPv4 only",
			value:    "192.168.1.1",
			wantAddr: "192.168.1.1",
			wantPort: 0,
		},
		{
			name:     "IPv4 with port",
			value:    "192.168.1.1:24554",
			wantAddr: "192.168.1.1",
			wantPort: 24554,
		},
		{
			name:     "bracketed IPv6 only",
			value:    "[::1]",
			wantAddr: "[::1]",
			wantPort: 0,
		},
		{
			name:     "bracketed IPv6 with port",
			value:    "[::1]:24554",
			wantAddr: "[::1]",
			wantPort: 24554,
		},
		{
			name:     "bracketed full IPv6 with port",
			value:    "[2001:db8::1]:8080",
			wantAddr: "[2001:db8::1]",
			wantPort: 8080,
		},
		{
			name:     "unbracketed IPv6",
			value:    "2001:db8::1",
			wantAddr: "2001:db8::1",
			wantPort: 0,
		},
		{
			name:     "invalid port number (too high)",
			value:    "host:99999",
			wantAddr: "host:99999",
			wantPort: 0,
		},
		{
			name:     "zero port",
			value:    "0",
			wantAddr: "0",
			wantPort: 0,
		},
		{
			name:     "bracketed IPv6 with out-of-range port",
			value:    "[::1]:99999",
			wantAddr: "[::1]",
			wantPort: 0, // Port out of range, should be ignored
		},
		{
			name:     "bracketed IPv6 with zero port",
			value:    "[::1]:0",
			wantAddr: "[::1]",
			wantPort: 0, // Port 0 is invalid
		},
		{
			name:     "bracketed IPv6 with negative port",
			value:    "[::1]:-1",
			wantAddr: "[::1]",
			wantPort: 0, // Negative port is invalid
		},
		{
			name:     "host with non-numeric port",
			value:    "host:abc",
			wantAddr: "host:abc",
			wantPort: 0, // Non-numeric port, treat as address
		},
		{
			name:     "host with negative port",
			value:    "host:-1",
			wantAddr: "host:-1",
			wantPort: 0, // Negative port is invalid
		},
		{
			name:     "port at boundary (65535)",
			value:    "host:65535",
			wantAddr: "host",
			wantPort: 65535,
		},
		{
			name:     "port just over boundary (65536)",
			value:    "host:65536",
			wantAddr: "host:65536",
			wantPort: 0, // Over max port
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			addr, port := p.parseProtocolValue(tt.value)

			if addr != tt.wantAddr {
				t.Errorf("address = %q, want %q", addr, tt.wantAddr)
			}
			if port != tt.wantPort {
				t.Errorf("port = %d, want %d", port, tt.wantPort)
			}
		})
	}
}

func TestParseFlagsWithConfig(t *testing.T) {
	p := New(false)

	tests := []struct {
		name           string
		flagsStr       string
		wantFlagsLen   int
		wantHasConfig  bool
		wantFlagsCheck []string // flags that should be in the result
	}{
		{
			name:           "empty flags",
			flagsStr:       "",
			wantFlagsLen:   0,
			wantHasConfig:  false,
			wantFlagsCheck: nil,
		},
		{
			name:           "simple flags",
			flagsStr:       "CM,MO,XA",
			wantFlagsLen:   3,
			wantHasConfig:  false,
			wantFlagsCheck: []string{"CM", "MO", "XA"},
		},
		{
			name:           "IBN protocol without value",
			flagsStr:       "IBN,CM",
			wantFlagsLen:   1, // Only CM goes to flags, IBN goes to config
			wantHasConfig:  true,
			wantFlagsCheck: []string{"CM"},
		},
		{
			name:           "IBN protocol with port",
			flagsStr:       "IBN:24555,CM",
			wantFlagsLen:   1,
			wantHasConfig:  true,
			wantFlagsCheck: []string{"CM"},
		},
		{
			name:           "IBN with hostname",
			flagsStr:       "IBN:bbs.example.com,CM",
			wantFlagsLen:   1,
			wantHasConfig:  true,
			wantFlagsCheck: []string{"CM"},
		},
		{
			name:           "INA default address",
			flagsStr:       "INA:node.fido.net,IBN,CM",
			wantFlagsLen:   1,
			wantHasConfig:  true,
			wantFlagsCheck: []string{"CM"},
		},
		{
			name:           "multiple protocols",
			flagsStr:       "IBN:24554,ITN:23,IFC,CM,MO",
			wantFlagsLen:   2, // CM and MO
			wantHasConfig:  true,
			wantFlagsCheck: []string{"CM", "MO"},
		},
		{
			name:           "user flags with values",
			flagsStr:       "U:ESTaBcD,CM",
			wantFlagsLen:   2,
			wantHasConfig:  false,
			wantFlagsCheck: []string{"U:ESTaBcD", "CM"},
		},
		{
			name:           "BND alternative for IBN",
			flagsStr:       "BND,CM",
			wantFlagsLen:   1,
			wantHasConfig:  true,
			wantFlagsCheck: []string{"CM"},
		},
		{
			name:           "TEL alternative for ITN",
			flagsStr:       "TEL,CM",
			wantFlagsLen:   1,
			wantHasConfig:  true,
			wantFlagsCheck: []string{"CM"},
		},
		{
			name:           "info flags INO4 ICM",
			flagsStr:       "INO4,ICM,CM",
			wantFlagsLen:   1,
			wantHasConfig:  true,
			wantFlagsCheck: []string{"CM"},
		},
		{
			name:           "email protocol IEM",
			flagsStr:       "IEM:sysop@example.com,CM",
			wantFlagsLen:   1,
			wantHasConfig:  true,
			wantFlagsCheck: []string{"CM"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			flags, config := p.parseFlagsWithConfig(tt.flagsStr)

			if len(flags) != tt.wantFlagsLen {
				t.Errorf("flags length = %d, want %d (flags: %v)", len(flags), tt.wantFlagsLen, flags)
			}

			hasConfig := len(config) > 0
			if hasConfig != tt.wantHasConfig {
				t.Errorf("hasConfig = %v, want %v", hasConfig, tt.wantHasConfig)
			}

			for _, wantFlag := range tt.wantFlagsCheck {
				found := false
				for _, f := range flags {
					if f == wantFlag {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("expected flag %q not found in %v", wantFlag, flags)
				}
			}
		})
	}
}

func TestParseFlagsWithConfigJSONContent(t *testing.T) {
	p := New(false)

	t.Run("IBN with port has correct JSON", func(t *testing.T) {
		_, config := p.parseFlagsWithConfig("IBN:24555,CM")

		var internetConfig database.InternetConfiguration
		if err := json.Unmarshal(config, &internetConfig); err != nil {
			t.Fatalf("failed to unmarshal config: %v", err)
		}

		if len(internetConfig.Protocols["IBN"]) != 1 {
			t.Errorf("expected 1 IBN protocol entry, got %d", len(internetConfig.Protocols["IBN"]))
		}
		if internetConfig.Protocols["IBN"][0].Port != 24555 {
			t.Errorf("IBN port = %d, want 24555", internetConfig.Protocols["IBN"][0].Port)
		}
	})

	t.Run("IBN with hostname has correct JSON", func(t *testing.T) {
		_, config := p.parseFlagsWithConfig("IBN:bbs.example.com")

		var internetConfig database.InternetConfiguration
		if err := json.Unmarshal(config, &internetConfig); err != nil {
			t.Fatalf("failed to unmarshal config: %v", err)
		}

		if len(internetConfig.Protocols["IBN"]) != 1 {
			t.Errorf("expected 1 IBN protocol entry, got %d", len(internetConfig.Protocols["IBN"]))
		}
		if internetConfig.Protocols["IBN"][0].Address != "bbs.example.com" {
			t.Errorf("IBN address = %q, want %q", internetConfig.Protocols["IBN"][0].Address, "bbs.example.com")
		}
		// Should have default port when hostname is provided
		if internetConfig.Protocols["IBN"][0].Port != 24554 {
			t.Errorf("IBN port = %d, want default 24554", internetConfig.Protocols["IBN"][0].Port)
		}
	})

	t.Run("INA default address in JSON", func(t *testing.T) {
		_, config := p.parseFlagsWithConfig("INA:node.fido.net,IBN")

		var internetConfig database.InternetConfiguration
		if err := json.Unmarshal(config, &internetConfig); err != nil {
			t.Fatalf("failed to unmarshal config: %v", err)
		}

		if got := internetConfig.Defaults["INA"]; len(got) != 1 || got[0] != "node.fido.net" {
			t.Errorf("INA default = %q, want %q", got, []string{"node.fido.net"})
		}
	})

	t.Run("repeated INA flags all kept", func(t *testing.T) {
		_, config := p.parseFlagsWithConfig("IBN,INA:first.example.org,INA:second.example.org,INA:first.example.org")

		var internetConfig database.InternetConfiguration
		if err := json.Unmarshal(config, &internetConfig); err != nil {
			t.Fatalf("failed to unmarshal config: %v", err)
		}

		want := []string{"first.example.org", "second.example.org"}
		got := internetConfig.Defaults["INA"]
		if len(got) != len(want) {
			t.Fatalf("INA defaults = %q, want %q", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("INA default %d = %q, want %q", i, got[i], want[i])
			}
		}
	})

	t.Run("legacy scalar INA unmarshals as single-element list", func(t *testing.T) {
		var internetConfig database.InternetConfiguration
		if err := json.Unmarshal([]byte(`{"defaults":{"INA":"legacy.example.org"}}`), &internetConfig); err != nil {
			t.Fatalf("failed to unmarshal legacy config: %v", err)
		}

		if got := internetConfig.Defaults["INA"]; len(got) != 1 || got[0] != "legacy.example.org" {
			t.Errorf("legacy INA default = %q, want %q", got, []string{"legacy.example.org"})
		}
	})

	t.Run("multiple protocols in JSON", func(t *testing.T) {
		_, config := p.parseFlagsWithConfig("IBN:24554,ITN:23,IFC")

		var internetConfig database.InternetConfiguration
		if err := json.Unmarshal(config, &internetConfig); err != nil {
			t.Fatalf("failed to unmarshal config: %v", err)
		}

		if len(internetConfig.Protocols["IBN"]) != 1 {
			t.Errorf("expected 1 IBN entry, got %d", len(internetConfig.Protocols["IBN"]))
		}
		if len(internetConfig.Protocols["ITN"]) != 1 {
			t.Errorf("expected 1 ITN entry, got %d", len(internetConfig.Protocols["ITN"]))
		}
		if len(internetConfig.Protocols["IFC"]) != 1 {
			t.Errorf("expected 1 IFC entry, got %d", len(internetConfig.Protocols["IFC"]))
		}

		if internetConfig.Protocols["IBN"][0].Port != 24554 {
			t.Errorf("IBN port = %d, want 24554", internetConfig.Protocols["IBN"][0].Port)
		}
		if internetConfig.Protocols["ITN"][0].Port != 23 {
			t.Errorf("ITN port = %d, want 23", internetConfig.Protocols["ITN"][0].Port)
		}
	})

	t.Run("info flags in JSON", func(t *testing.T) {
		_, config := p.parseFlagsWithConfig("INO4,ICM")

		var internetConfig database.InternetConfiguration
		if err := json.Unmarshal(config, &internetConfig); err != nil {
			t.Fatalf("failed to unmarshal config: %v", err)
		}

		if len(internetConfig.InfoFlags) != 2 {
			t.Errorf("expected 2 info flags, got %d", len(internetConfig.InfoFlags))
		}

		foundINO4, foundICM := false, false
		for _, flag := range internetConfig.InfoFlags {
			if flag == "INO4" {
				foundINO4 = true
			}
			if flag == "ICM" {
				foundICM = true
			}
		}
		if !foundINO4 {
			t.Error("INO4 not found in info flags")
		}
		if !foundICM {
			t.Error("ICM not found in info flags")
		}
	})

	t.Run("email protocol IEM in JSON", func(t *testing.T) {
		_, config := p.parseFlagsWithConfig("IEM:sysop@example.com")

		var internetConfig database.InternetConfiguration
		if err := json.Unmarshal(config, &internetConfig); err != nil {
			t.Fatalf("failed to unmarshal config: %v", err)
		}

		if got := internetConfig.Defaults["IEM"]; len(got) != 1 || got[0] != "sysop@example.com" {
			t.Errorf("IEM default = %q, want %q", got, []string{"sysop@example.com"})
		}
	})

	t.Run("BND mapped to IBN in JSON", func(t *testing.T) {
		_, config := p.parseFlagsWithConfig("BND")

		var internetConfig database.InternetConfiguration
		if err := json.Unmarshal(config, &internetConfig); err != nil {
			t.Fatalf("failed to unmarshal config: %v", err)
		}

		// BND should map to IBN
		if len(internetConfig.Protocols["IBN"]) != 1 {
			t.Errorf("expected 1 IBN entry for BND, got %d", len(internetConfig.Protocols["IBN"]))
		}
		if internetConfig.Protocols["IBN"][0].Port != 24554 {
			t.Errorf("IBN port = %d, want default 24554", internetConfig.Protocols["IBN"][0].Port)
		}
	})
}

func TestModemFlags(t *testing.T) {
	p := New(false)
	for field, want := range map[string][]string{
		"":                           nil,
		"V32B,V34,HST":               {"V32B", "V34", "HST"},
		"IBN:24554,ITN:23":           nil,
		"V34,IBN:24554,hst,CM":       {"V34", "HST"},
		"CM,XA,UV32b,ISDN,V42b,V34+": {"V32B", "ISDN", "V42B"},
	} {
		if got := p.modemFlags(field); !slices.Equal(got, want) {
			t.Errorf("%q: %v, want %v", field, got, want)
		}
	}
}

// lineNode reads one line as a list has it: in this zone and net, and in a
// region if that is not 0, under a header of this date.
func lineNode(t *testing.T, zone, net, region int, date time.Time, line string) (database.Node, error) {
	t.Helper()
	list := ";A Test Nodelist for " + date.Format("Monday, 2 January 2006") + fmt.Sprintf(" -- Day number %03d : 00001\n", date.YearDay())
	if region != 0 {
		list += fmt.Sprintf("Region,%d,Region,Place,Sysop,-Unpublished-,300\nHost,%d,Net,Place,Sysop,-Unpublished-,300\n", region, net)
	}
	reader := nodelist.NewReader(strings.NewReader(list+line+"\n"), zone, net, nodelist.ReaderOptions{})
	var last nodelist.Entry
	for reader.Next() {
		last = reader.Entry()
	}
	if err := reader.Err(); err != nil {
		t.Fatal(err)
	}
	return New(false).nodeOf(last, reader.Header()), last.Err
}

func TestParseLine(t *testing.T) {
	tests := []struct {
		name      string
		line      string
		initZone  int
		initNet   int
		wantZone  int
		wantNet   int
		wantNode  int
		wantType  string
		wantCM    bool
		wantMO    bool
		wantInet  bool
		wantError bool
	}{
		{
			name:      "simple node",
			line:      ",100,Test_BBS,New_York,John_Doe,1-212-555-1234,9600,CM",
			initZone:  1,
			initNet:   5001,
			wantZone:  1,
			wantNet:   5001,
			wantNode:  100,
			wantType:  "Node",
			wantCM:    true,
			wantMO:    false,
			wantInet:  false,
			wantError: false,
		},
		{
			name:      "node with IBN",
			line:      ",200,Internet_BBS,City,Sysop,000-000-000,9600,CM,IBN",
			initZone:  2,
			initNet:   5020,
			wantZone:  2,
			wantNet:   5020,
			wantNode:  200,
			wantType:  "Node",
			wantCM:    true,
			wantMO:    false,
			wantInet:  true,
			wantError: false,
		},
		{
			name:      "node with INA and IBN",
			line:      ",300,Full_Internet,City,Op,Phone,9600,CM,INA:bbs.example.com,IBN:24554",
			initZone:  1,
			initNet:   5001,
			wantZone:  1,
			wantNet:   5001,
			wantNode:  300,
			wantType:  "Node",
			wantCM:    true,
			wantMO:    false,
			wantInet:  true,
			wantError: false,
		},
		{
			name:      "hub node",
			line:      "Hub,50,Hub_BBS,Location,Admin,Phone,9600,CM,MO",
			initZone:  1,
			initNet:   5001,
			wantZone:  1,
			wantNet:   5001,
			wantNode:  50,
			wantType:  "Hub",
			wantCM:    true,
			wantMO:    true,
			wantInet:  false,
			wantError: false,
		},
		{
			name:      "zone coordinator",
			line:      "Zone,2,Zone2_HQ,Europe,ZC,Phone,9600,CM,IBN",
			initZone:  1,
			initNet:   1,
			wantZone:  2,
			wantNet:   2,
			wantNode:  0,
			wantType:  "Zone",
			wantCM:    true,
			wantMO:    false,
			wantInet:  true,
			wantError: false,
		},
		{
			name:      "host (network coordinator)",
			line:      "Host,5020,Net_5020_HQ,Moscow,NC,Phone,9600,CM",
			initZone:  2,
			initNet:   1,
			wantZone:  2,
			wantNet:   5020,
			wantNode:  0,
			wantType:  "Host",
			wantCM:    true,
			wantMO:    false,
			wantInet:  false,
			wantError: false,
		},
		{
			name:      "pvt node",
			line:      "Pvt,999,Private_BBS,City,Op,000-000-000,2400",
			initZone:  1,
			initNet:   5001,
			wantZone:  1,
			wantNet:   5001,
			wantNode:  999,
			wantType:  "Pvt",
			wantCM:    false,
			wantMO:    false,
			wantInet:  false,
			wantError: false,
		},
		{
			name:      "down node",
			line:      "Down,123,Offline_BBS,City,Op,Phone,9600",
			initZone:  1,
			initNet:   5001,
			wantZone:  1,
			wantNet:   5001,
			wantNode:  123,
			wantType:  "Down",
			wantCM:    false,
			wantMO:    false,
			wantInet:  false,
			wantError: false,
		},
		{
			name:      "insufficient fields",
			line:      ",100,BBS",
			initZone:  1,
			initNet:   1,
			wantError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			node, err := lineNode(t, tt.initZone, tt.initNet, 0, time.Now().UTC(), tt.line)

			if tt.wantError {
				if err == nil {
					t.Errorf("parseLine(%q) expected error, got nil", tt.line)
				}
				return
			}

			if err != nil {
				t.Errorf("parseLine(%q) unexpected error: %v", tt.line, err)
				return
			}

			if node.Zone != tt.wantZone {
				t.Errorf("Zone = %d, want %d", node.Zone, tt.wantZone)
			}
			if node.Net != tt.wantNet {
				t.Errorf("Net = %d, want %d", node.Net, tt.wantNet)
			}
			if node.Node != tt.wantNode {
				t.Errorf("Node = %d, want %d", node.Node, tt.wantNode)
			}
			if node.NodeType != tt.wantType {
				t.Errorf("NodeType = %q, want %q", node.NodeType, tt.wantType)
			}
			if node.IsCM != tt.wantCM {
				t.Errorf("IsCM = %v, want %v", node.IsCM, tt.wantCM)
			}
			if node.IsMO != tt.wantMO {
				t.Errorf("IsMO = %v, want %v", node.IsMO, tt.wantMO)
			}
			if node.HasInet != tt.wantInet {
				t.Errorf("HasInet = %v, want %v", node.HasInet, tt.wantInet)
			}
			if node.RawLine != tt.line {
				t.Errorf("RawLine = %q, want %q", node.RawLine, tt.line)
			}
		})
	}
}

func TestParseLineDetailedFields(t *testing.T) {
	t.Run("all fields parsed correctly", func(t *testing.T) {
		line := ",100,My_BBS_System,New_York_NY,John_Doe,1-212-555-1234,9600,CM,V34,HST"
		node, err := lineNode(t, 1, 5001, 0, time.Date(2024, 1, 15, 0, 0, 0, 0, time.UTC), line)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if node.SystemName != "My_BBS_System" {
			t.Errorf("SystemName = %q, want %q", node.SystemName, "My_BBS_System")
		}
		if node.Location != "New_York_NY" {
			t.Errorf("Location = %q, want %q", node.Location, "New_York_NY")
		}
		if node.SysopName != "John_Doe" {
			t.Errorf("SysopName = %q, want %q", node.SysopName, "John_Doe")
		}
		if node.Phone != "1-212-555-1234" {
			t.Errorf("Phone = %q, want %q", node.Phone, "1-212-555-1234")
		}
		if node.MaxSpeed != 9600 {
			t.Errorf("MaxSpeed = %d, want 9600", node.MaxSpeed)
		}
		if node.DayNumber != 15 {
			t.Errorf("DayNumber = %d, want 15", node.DayNumber)
		}
		if !node.NodelistDate.Equal(time.Date(2024, 1, 15, 0, 0, 0, 0, time.UTC)) {
			t.Errorf("NodelistDate = %v, want 2024-01-15", node.NodelistDate)
		}
	})

	t.Run("modem flags parsed", func(t *testing.T) {
		line := ",100,BBS,City,Op,Phone,9600,CM,V34,HST,V32B"
		node, err := lineNode(t, 1, 5001, 0, time.Now().UTC(), line)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		// Check that modem flags are captured
		if len(node.ModemFlags) == 0 {
			t.Error("expected modem flags to be captured")
		}
		foundV34 := false
		for _, flag := range node.ModemFlags {
			if flag == "V34" {
				foundV34 = true
				break
			}
		}
		if !foundV34 {
			t.Errorf("V34 not found in modem flags: %v", node.ModemFlags)
		}
	})

	// MN is an operating-condition flag (FTS-5001.006 section 5.1: compressed
	// mail is not processed automatically), listed beside CM, MO and LO. It
	// says nothing about the modem, and MNP is a different flag.
	t.Run("MN is not a modem flag", func(t *testing.T) {
		line := ",100,BBS,City,Op,Phone,9600,CM,MN,V34,MNP"
		node, err := lineNode(t, 1, 5001, 0, time.Now().UTC(), line)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if slices.Contains(node.ModemFlags, "MN") {
			t.Errorf("MN filed as a modem flag: %v", node.ModemFlags)
		}
		if !slices.Contains(node.Flags, "MN") {
			t.Errorf("MN missing from flags: %v", node.Flags)
		}
		for _, want := range []string{"V34", "MNP"} {
			if !slices.Contains(node.ModemFlags, want) {
				t.Errorf("%s missing from modem flags: %v", want, node.ModemFlags)
			}
		}
	})

	t.Run("internet config parsed for IBN", func(t *testing.T) {
		line := ",100,BBS,City,Op,Phone,9600,CM,IBN:bbs.example.com:24555"
		node, err := lineNode(t, 1, 5001, 0, time.Now().UTC(), line)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if !node.HasInet {
			t.Error("HasInet should be true for IBN")
		}
		if len(node.InternetConfig) == 0 {
			t.Error("InternetConfig should not be empty")
		}

		var config database.InternetConfiguration
		if err := json.Unmarshal(node.InternetConfig, &config); err != nil {
			t.Fatalf("failed to unmarshal InternetConfig: %v", err)
		}

		if len(config.Protocols["IBN"]) != 1 {
			t.Errorf("expected 1 IBN entry, got %d", len(config.Protocols["IBN"]))
		}
	})

	t.Run("HasInet true for info flags only", func(t *testing.T) {
		line := ",100,BBS,City,Op,Phone,9600,CM,INO4"
		node, err := lineNode(t, 1, 5001, 0, time.Now().UTC(), line)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if !node.HasInet {
			t.Error("HasInet should be true for INO4 info flag")
		}
	})

	t.Run("HasInet true for email flags only", func(t *testing.T) {
		line := ",100,BBS,City,Op,Phone,9600,CM,IEM:sysop@example.com"
		node, err := lineNode(t, 1, 5001, 0, time.Now().UTC(), line)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if !node.HasInet {
			t.Error("HasInet should be true for IEM email flag")
		}
	})

	t.Run("region context preserved", func(t *testing.T) {
		const region = 17
		line := ",100,BBS,City,Op,Phone,9600,CM"
		node, err := lineNode(t, 1, 5001, region, time.Now().UTC(), line)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if node.Region == nil {
			t.Error("Region should not be nil when context has region")
		} else if *node.Region != 17 {
			t.Errorf("Region = %d, want 17", *node.Region)
		}
	})

	t.Run("conflict fields initialized", func(t *testing.T) {
		line := ",100,BBS,City,Op,Phone,9600,CM"
		node, err := lineNode(t, 1, 5001, 0, time.Now().UTC(), line)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if node.ConflictSequence != 0 {
			t.Errorf("ConflictSequence = %d, want 0", node.ConflictSequence)
		}
		if node.HasConflict {
			t.Error("HasConflict should be false initially")
		}
	})
}

func TestTrackDuplicates(t *testing.T) {
	t.Run("first occurrence", func(t *testing.T) {
		p := New(false)
		nodes := []database.Node{}
		stats := struct {
			totalDuplicates int
			conflictGroups  int
		}{}

		node := database.Node{Zone: 1, Net: 5001, Node: 100}
		p.trackDuplicates(&node, &nodes, &stats, 1, "test.txt")

		if node.HasConflict {
			t.Error("first occurrence should not have conflict")
		}
		if node.ConflictSequence != 0 {
			t.Errorf("first occurrence ConflictSequence = %d, want 0", node.ConflictSequence)
		}
		if stats.totalDuplicates != 0 {
			t.Errorf("totalDuplicates = %d, want 0", stats.totalDuplicates)
		}
	})

	t.Run("duplicate occurrence", func(t *testing.T) {
		p := New(false)
		nodes := []database.Node{}
		stats := struct {
			totalDuplicates int
			conflictGroups  int
		}{}

		// Create and track first node
		firstNode := database.Node{Zone: 1, Net: 5001, Node: 100, HasConflict: false, ConflictSequence: 0}
		p.trackDuplicates(&firstNode, &nodes, &stats, 1, "test.txt")
		nodes = append(nodes, firstNode)

		// Now add duplicate
		duplicateNode := database.Node{Zone: 1, Net: 5001, Node: 100}
		p.trackDuplicates(&duplicateNode, &nodes, &stats, 10, "test.txt")

		if !duplicateNode.HasConflict {
			t.Error("duplicate should have conflict")
		}
		if duplicateNode.ConflictSequence != 1 {
			t.Errorf("duplicate ConflictSequence = %d, want 1", duplicateNode.ConflictSequence)
		}
		if !nodes[0].HasConflict {
			t.Error("original should be marked as having conflict")
		}
		if stats.totalDuplicates != 1 {
			t.Errorf("totalDuplicates = %d, want 1", stats.totalDuplicates)
		}
		if stats.conflictGroups != 1 {
			t.Errorf("conflictGroups = %d, want 1", stats.conflictGroups)
		}
	})

	t.Run("multiple duplicates", func(t *testing.T) {
		p := New(false)
		nodes := []database.Node{}
		stats := struct {
			totalDuplicates int
			conflictGroups  int
		}{}

		// Track first
		node1 := database.Node{Zone: 1, Net: 5001, Node: 100}
		p.trackDuplicates(&node1, &nodes, &stats, 1, "test.txt")
		nodes = append(nodes, node1)

		// Add second (first duplicate)
		dup1 := database.Node{Zone: 1, Net: 5001, Node: 100}
		p.trackDuplicates(&dup1, &nodes, &stats, 10, "test.txt")
		nodes = append(nodes, dup1)

		// Add third (second duplicate)
		dup2 := database.Node{Zone: 1, Net: 5001, Node: 100}
		p.trackDuplicates(&dup2, &nodes, &stats, 20, "test.txt")
		nodes = append(nodes, dup2)

		if nodes[2].ConflictSequence != 2 {
			t.Errorf("third occurrence ConflictSequence = %d, want 2", nodes[2].ConflictSequence)
		}
		if stats.totalDuplicates != 2 {
			t.Errorf("totalDuplicates = %d, want 2", stats.totalDuplicates)
		}
		if stats.conflictGroups != 1 {
			t.Errorf("conflictGroups = %d, want 1 (single node with duplicates)", stats.conflictGroups)
		}
	})

	t.Run("different nodes not duplicates", func(t *testing.T) {
		p := New(false)
		nodes := []database.Node{}
		stats := struct {
			totalDuplicates int
			conflictGroups  int
		}{}

		node1 := database.Node{Zone: 1, Net: 5001, Node: 100}
		node2 := database.Node{Zone: 1, Net: 5001, Node: 200}

		p.trackDuplicates(&node1, &nodes, &stats, 1, "test.txt")
		nodes = append(nodes, node1)
		p.trackDuplicates(&node2, &nodes, &stats, 2, "test.txt")
		nodes = append(nodes, node2) // Mirror production usage

		if node1.HasConflict || node2.HasConflict {
			t.Error("different nodes should not have conflicts")
		}
		if stats.totalDuplicates != 0 {
			t.Errorf("totalDuplicates = %d, want 0", stats.totalDuplicates)
		}
		if len(nodes) != 2 {
			t.Errorf("nodes length = %d, want 2", len(nodes))
		}
	})
}
