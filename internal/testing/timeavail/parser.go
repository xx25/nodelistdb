package timeavail

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	nodelist "github.com/xx25/go-nodelist"
)

// mailPeriodRegex matches the mail period flags #nn and !nn, which may be
// strung together ("#08#09").
var mailPeriodRegex = regexp.MustCompile(`^(?:[#!]\d{2})+$`)

type Parser struct {
	defaultZone int
}

func NewParser(defaultZone int) *Parser {
	return &Parser{
		defaultZone: defaultZone,
	}
}

func (p *Parser) ParseNodeFlags(flags []string, zone int, phoneNumber string) (*NodeAvailability, error) {
	availability := &NodeAvailability{
		Windows:     []TimeWindow{},
		HasPSTN:     phoneNumber != "" && phoneNumber != "-Unpublished-",
		PhoneNumber: phoneNumber,
		RawFlags:    flags,
	}

	var hasZMH bool
	var timWindows []TimeWindow

	for _, raw := range flags {
		raw = strings.TrimSpace(raw)

		// Before the case is folded: in Tyz it is the half hour.
		if window := p.parseTFlag(raw); window != nil {
			timWindows = append(timWindows, *window)
			continue
		}

		flag := strings.ToUpper(raw)
		if flag == "CM" {
			availability.IsCM = true
			continue
		}

		if flag == "ICM" {
			availability.IsICM = true
			continue
		}

		if flag == "ZMH" {
			hasZMH = true
			continue
		}

		timWindows = append(timWindows, p.parseMailPeriods(flag)...)
	}

	// A PSTN node without CM is online during its zone's mail hour whatever
	// else it declares: the Tyz and #nn periods are in addition to ZMH
	// (FTS-5001 sections 5.6 and 5.7, and the notes closing the nodelist).
	// Without any of them, ZMH is all there is.
	if !availability.IsCM && availability.HasPSTN && !hasZMH {
		hasZMH = true
		availability.IsDefaultZMH = len(timWindows) == 0
	}

	if hasZMH {
		if zmhWindow := GetZMHWindow(zone); zmhWindow != nil {
			timWindows = append(timWindows, *zmhWindow)
		}
	}

	if len(timWindows) > 0 {
		availability.Windows = OptimizeWindows(timWindows)
	}

	return availability, nil
}

// parseTFlag reads an online-time flag Tyz (FTS-5001 section 5.7, and the
// letter table closing the nodelist): the node is online from the time of
// letter y until the time of letter z, every day, in UTC. An upper case letter
// is the full hour and a lower case one the half hour, so TuB is 20:30-01:00.
// Anything else, the flags TEL and TCP included, gives nil.
func (p *Parser) parseTFlag(flag string) *TimeWindow {
	if len(flag) != 3 || flag[0] != 'T' || flag == "TEL" || flag == "TCP" {
		return nil
	}
	from, ok1 := nodelist.OnlineTime(flag[1])
	until, ok2 := nodelist.OnlineTime(flag[2])
	if !ok1 || !ok2 || from == until {
		return nil
	}
	start, err1 := time.Parse("2006-01-02 15:04", "2024-01-01 "+from)
	end, err2 := time.Parse("2006-01-02 15:04", "2024-01-01 "+until)
	if err1 != nil || err2 != nil {
		return nil
	}
	if end.Before(start) {
		end = end.AddDate(0, 0, 1)
	}
	return &TimeWindow{StartUTC: start, EndUTC: end, Source: SourceTFlag, Days: allDays()}
}

// parseMailPeriods reads the mail period flags #nn and !nn: the hour that
// begins at nn UTC, except that 02 is the Zone 2 mail hour, 02:30-03:30.
func (p *Parser) parseMailPeriods(flag string) []TimeWindow {
	if !mailPeriodRegex.MatchString(flag) {
		return nil
	}
	var windows []TimeWindow
	for i := 0; i < len(flag); i += 3 {
		hour, err := strconv.Atoi(flag[i+1 : i+3])
		if err != nil || hour > 23 {
			continue
		}
		start := time.Date(2024, 1, 1, hour, 0, 0, 0, time.UTC)
		if hour == 2 {
			start = start.Add(30 * time.Minute)
		}
		windows = append(windows, TimeWindow{
			StartUTC: start, EndUTC: start.Add(time.Hour), Source: SourceNumber, Days: allDays(),
		})
	}
	return windows
}

func allDays() []time.Weekday {
	return []time.Weekday{
		time.Sunday, time.Monday, time.Tuesday, time.Wednesday,
		time.Thursday, time.Friday, time.Saturday,
	}
}

func ParseAvailability(flags []string, zone int, phoneNumber string) (*NodeAvailability, error) {
	parser := NewParser(zone)
	return parser.ParseNodeFlags(flags, zone, phoneNumber)
}

func FormatTimeWindow(window TimeWindow) string {
	startTime := window.StartUTC.Format("15:04")
	endTime := window.EndUTC.Format("15:04")

	dayStr := ""
	if len(window.Days) > 0 && len(window.Days) < 7 {
		dayNames := []string{}
		for _, day := range window.Days {
			dayNames = append(dayNames, day.String()[:3])
		}
		dayStr = fmt.Sprintf(" (%s)", strings.Join(dayNames, ","))
	}

	return fmt.Sprintf("%s-%s%s [%s]", startTime, endTime, dayStr, window.Source)
}

func FormatAvailability(availability *NodeAvailability) string {
	if availability.IsCM {
		return "CM (24/7 PSTN)"
	}

	if availability.IsICM {
		return "ICM (24/7 IP only)"
	}

	if len(availability.Windows) == 0 {
		return "No time restrictions"
	}

	windowStrs := []string{}
	for _, window := range availability.Windows {
		windowStrs = append(windowStrs, FormatTimeWindow(window))
	}

	result := strings.Join(windowStrs, ", ")
	if availability.IsDefaultZMH {
		result += " (default ZMH)"
	}

	return result
}
