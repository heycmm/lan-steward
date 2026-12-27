// Package usage turns two device observations into a single, immutable input
// for all billing and comparison algorithms. It has no network or clock access.
package usage

import (
	"math"
	"slices"
	"strings"
)

type App struct {
	ID                   int64
	Name, Level1, Level2 string
	Total                int64
}

type Snapshot struct {
	Online      bool
	OnlineSince int64
	// DeviceBytes is usable only if both directions were available.
	DeviceBytes   int64
	DownloadBytes int64
	UploadBytes   int64
	DeviceValid   bool
	Apps          []App
}

// Scope is compiled only after the application selectors have been verified.
type Scope struct{ labels map[string]bool }

func NewScope(names []string) Scope {
	labels := make(map[string]bool, len(names))
	for _, raw := range names {
		if name := label(raw); name != "" {
			labels[name] = true
		}
	}
	return Scope{labels: labels}
}

func label(name string) string { return strings.ToLower(strings.TrimSpace(name)) }

func (s Scope) matches(a App) bool {
	return s.labels[label(a.Name)] || s.labels[label(a.Level1)] || s.labels[label(a.Level2)]
}

type Change struct {
	ID    int64
	Name  string
	Bytes int64
	// Session evidence requires a match at both ends of an interval.
	PreviouslyMatched bool
}

type Delta struct {
	Online           bool
	SameSession      bool
	DeviceValid      bool
	DeviceContinuous bool
	DeviceBytes      int64
	// Batch meters need a complete denominator. Direct meters may still
	// use individual stable rows after an unrelated counter resets.
	Complete     bool
	AllBytes     int64
	Matched      []Change
	Overflow     bool
	VideoPresent bool
}

// Each position is a one-based row number. Zero means absent, -1 ambiguous.
// The index stores positions rather than two copies of each application.
type positions struct{ old, current int }

func indexRow(rows []App, prior, i int) int {
	if prior == 0 {
		return i + 1
	}
	if prior > 0 && rows[prior-1] == rows[i] {
		return prior
	}
	return -1
}

func (s Scope) Measure(previous, current Snapshot, video string) Delta {
	d := Delta{
		Online:      current.Online && current.OnlineSince > 0,
		DeviceValid: current.DeviceValid,
		Complete:    true,
	}
	d.SameSession = d.Online && previous.Online && previous.OnlineSince == current.OnlineSince
	if !d.SameSession {
		return d
	}
	if previous.DeviceValid && current.DeviceValid && current.DeviceBytes >= previous.DeviceBytes {
		d.DeviceContinuous = true
		d.DeviceBytes = current.DeviceBytes - previous.DeviceBytes
	}
	// Most polls contain precisely the same table between router reports.
	if slices.Equal(previous.Apps, current.Apps) {
		if video != "" {
			d.VideoPresent = slices.ContainsFunc(current.Apps, func(a App) bool {
				return a.ID > 0 && a.Total >= 0 && strings.EqualFold(strings.TrimSpace(a.Name), video) && s.matches(a)
			})
		}
		return d
	}
	byID := make(map[int64]positions, max(len(previous.Apps), len(current.Apps)))
	for i, a := range previous.Apps {
		pair := byID[a.ID]
		if pair.old != 0 {
			d.Complete = false
		}
		pair.old = indexRow(previous.Apps, pair.old, i)
		byID[a.ID] = pair
	}
	for i, a := range current.Apps {
		pair := byID[a.ID]
		if pair.current != 0 {
			d.Complete = false
		}
		pair.current = indexRow(current.Apps, pair.current, i)
		byID[a.ID] = pair
	}
	var matched int64
	for id, pair := range byID {
		if pair.current <= 0 || pair.old < 0 {
			d.Complete = false
			continue
		}
		a := current.Apps[pair.current-1]
		var before App
		if pair.old > 0 {
			before = previous.Apps[pair.old-1]
		}
		if before.Total < 0 || a.Total < before.Total {
			d.Complete = false
			continue
		}
		n := a.Total - before.Total
		if n > math.MaxInt64-d.AllBytes || pair.old > 0 && a.Name != before.Name {
			d.Complete = false
		} else {
			d.AllBytes += n
		}
		// New rows and generic traffic dilute the share but cannot earn time.
		if id <= 0 || pair.old == 0 {
			continue
		}
		name := strings.TrimSpace(a.Name)
		isVideo := video != "" && strings.EqualFold(name, video)
		if n == 0 && !isVideo {
			continue
		}
		if name == "" || !strings.EqualFold(name, strings.TrimSpace(before.Name)) || !s.matches(a) {
			continue
		}
		if isVideo {
			d.VideoPresent = true
			name = video
		}
		if n == 0 {
			continue
		}
		if n > math.MaxInt64-matched {
			d.Overflow = true
			d.Complete = false
			d.Matched = nil
			return d
		}
		matched += n
		d.Matched = append(d.Matched, Change{ID: id, Name: name, Bytes: n, PreviouslyMatched: s.matches(before)})
	}
	return d
}

func (d Delta) Hits(minimum int64) []int64 {
	var hits []int64
	for _, c := range d.Matched {
		if c.PreviouslyMatched && c.Bytes >= minimum {
			hits = append(hits, c.ID)
		}
	}
	return hits
}
