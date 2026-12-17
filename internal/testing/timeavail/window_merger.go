package timeavail

import (
	"sort"
	"time"
)

type WindowMerger struct {
	windows []TimeWindow
}

func NewWindowMerger() *WindowMerger {
	return &WindowMerger{
		windows: make([]TimeWindow, 0),
	}
}

func (wm *WindowMerger) AddWindow(window TimeWindow) {
	wm.windows = append(wm.windows, window)
}

func (wm *WindowMerger) AddWindows(windows []TimeWindow) {
	wm.windows = append(wm.windows, windows...)
}

func (wm *WindowMerger) Merge() []TimeWindow {
	if len(wm.windows) <= 1 {
		return wm.windows
	}

	sort.Slice(wm.windows, func(i, j int) bool {
		return wm.windows[i].StartUTC.Before(wm.windows[j].StartUTC)
	})

	merged := []TimeWindow{}
	current := wm.windows[0]

	for i := 1; i < len(wm.windows); i++ {
		next := wm.windows[i]

		if canMerge(current, next) {
			current = mergeWindows(current, next)
		} else {
			merged = append(merged, current)
			current = next
		}
	}

	merged = append(merged, current)
	return merged
}

// canMerge reports whether w1 and w2, sorted by start, form one period. Only
// windows that touch may be joined: the hull of two separate ones would claim
// the hours between them.
func canMerge(w1, w2 TimeWindow) bool {
	return w1.Source == w2.Source && sameDays(w1.Days, w2.Days) &&
		!w1.EndUTC.Before(w2.StartUTC)
}

func mergeWindows(w1, w2 TimeWindow) TimeWindow {
	start := w1.StartUTC
	if w2.StartUTC.Before(start) {
		start = w2.StartUTC
	}

	end := w1.EndUTC
	if w2.EndUTC.After(end) {
		end = w2.EndUTC
	}

	return TimeWindow{
		StartUTC: start,
		EndUTC:   end,
		Source:   w1.Source,
		Days:     w1.Days,
	}
}

func sameDays(days1, days2 []time.Weekday) bool {
	w1, w2 := TimeWindow{Days: days1}, TimeWindow{Days: days2}
	for _, d := range allDays() {
		if w1.IncludesDay(d) != w2.IncludesDay(d) {
			return false
		}
	}
	return true
}

func OptimizeWindows(windows []TimeWindow) []TimeWindow {
	if len(windows) <= 1 {
		return windows
	}

	merger := NewWindowMerger()
	merger.AddWindows(windows)
	return merger.Merge()
}
