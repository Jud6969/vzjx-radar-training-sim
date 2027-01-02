// sim/ground_report.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package sim

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mmp/vice/util"
)

// longGroundWait is how long a pilot may wait for an answer before the report
// has it.
const longGroundWait = 3 * time.Minute

// GroundReport returns the record of the session so far, along with the pilots
// who are still waiting.
func (s *Sim) GroundReport() GroundRecord {
	r := s.GroundRecord
	r.Waits = slices.Clone(r.Waits)
	for _, ga := range util.SortedMap(s.GroundAircraft) {
		if ga.Reminded > 0 && ga.Request != GroundRequestNone {
			r.Waits = append(r.Waits, GroundWait{Callsign: ga.ADSBCallsign, Request: ga.Request,
				Wait: s.State.SimTime.Sub(ga.RequestTime)})
		}
	}
	r.Length = s.groundSessionTime()
	return r
}

// groundSessionTime returns how long the session has been going.
func (s *Sim) groundSessionTime() time.Duration {
	if s.State.Ground == nil || s.prespawn {
		return 0
	}
	return s.State.SimTime.Sub(NewSimTime(s.Selection.StartTime))
}

// groundStandard is one of the lesson standards of the S1 curriculum (1.1.2
// and 1.1.3) that the report goes by, with the mistakes that count against it.
type groundStandard struct {
	name, reference string
	faults          []string
}

var groundStandards = []groundStandard{
	{"IFR clearances", "7110.65 4-2-1, 4-2-5", []string{"Wrong altitude", "Expected altitude not given",
		"Wrong departure frequency", "Wrong squawk"}},
	{"Flight plan errors and direction of flight", "7110.65 4-2-5, 4-5-2, 2-3-8; SAV SOP", []string{"Flight plan error missed"}},
	{"Readbacks", "7110.65 2-4-3", []string{"Readback error missed"}},
	{"Taxi instructions", "7110.65 3-7-2", []string{"Wrong runway", "Taxi route that doesn't work", "Nose to nose",
		"Runway incursion"}},
	{"HXD local procedures", "ZJX Minor ATC SOP (HXD)", []string{"Flight following not answered",
		"Wrong flight following frequency"}},
	{"Transfer to tower", "7110.65 2-1-17", []string{"Wrong tower frequency"}},
}

// wordingCheck is a phrase to suggest something about. The suggestions don't
// count, since the recognizer may have misheard.
type wordingCheck struct {
	said       *regexp.Regexp
	unless     *regexp.Regexp
	suggestion string
}

var wordingChecks = []wordingCheck{
	{regexp.MustCompile(`(?i)\bclear(ed)? (to|for) taxi`), nil,
		`"Cleared" isn't used for taxiing: "Runway 21, taxi via Alpha, Alpha 6" (7110.65 3-7-2)`},
	{regexp.MustCompile(`(?i)\btaxi to (runway )?(21|3|two one|three)\b`), nil,
		`The runway comes first: "Runway 21, taxi via Alpha, Alpha 6" (7110.65 3-7-2)`},
	{regexp.MustCompile(`(?i)\bcleared to\b`), regexp.MustCompile(`(?i)\b(airport|taxi|cross|field)\b`),
		`The clearance limit is an airport: "cleared to Charlotte airport" (7110.65 4-2-1)`},
	{regexp.MustCompile(`(?i)\bexpect\b.*\b(flight level|thousand|\d,?000)`), regexp.MustCompile(`(?i)\bminutes?\b`),
		`Say when to expect the altitude: "expect flight level 350, 10 minutes after departure" (7110.65 4-2-1)`},
	{regexp.MustCompile(`(?i)\b(no problem|sounds good|you're good|all set)\b`), nil,
		`Use standard phraseology: "roger", "readback correct" (7110.65 2-4)`},
}

// Suggestions returns what to say about the wording of the transmissions, each
// with the first that it is about.
func (r *GroundRecord) Suggestions() []string {
	var suggestions []string
	for _, c := range wordingChecks {
		var first string
		n := 0
		for _, t := range r.Transmissions {
			if c.said.MatchString(t.Text) && (c.unless == nil || !c.unless.MatchString(t.Text)) {
				if n++; n == 1 {
					first = t.Text
				}
			}
		}
		if n > 0 {
			suggestions = append(suggestions, fmt.Sprintf("%s\n    %s: %q", c.suggestion, times(n), first))
		}
	}
	if r.Unconfirmed > 0 {
		suggestions = append(suggestions, fmt.Sprintf(`Say "readback correct" when a clearance was read back right (7110.65 2-4-3)`+
			"\n    left out %s", times(r.Unconfirmed)))
	}
	return suggestions
}

func times(n int) string {
	switch n {
	case 1:
		return "once"
	case 2:
		return "twice"
	}
	return fmt.Sprintf("%d times", n)
}

// Text returns the report of the session.
func (r *GroundRecord) Text(scenario, student string, when time.Time) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }

	line("vZJX Radar Training Sim: session report")
	line("%s", scenario)
	line("%s, %s, %d min", util.Select(student != "", student, "Student"), when.Format("2006-01-02 15:04"), int(r.Length.Minutes()))
	line("")
	line("TRAFFIC")
	line("  IFR clearances  %d", r.Clearances)
	line("  Departures      %d", r.Departures)
	line("  Arrivals        %d", r.Arrivals)
	if r.GoArounds > 0 {
		line("  Go-arounds      %d", r.GoArounds)
	}

	line("")
	line("LESSON STANDARDS")
	for _, std := range groundStandards {
		n := 0
		for _, f := range r.Faults {
			if slices.Contains(std.faults, f.What) {
				n++
			}
		}
		line("  %-44s %s", std.name, util.Select(n == 0, "no mistakes", fmt.Sprintf("%d to review", n)))
	}
	long := util.FilterSlice(r.Waits, func(w GroundWait) bool { return w.Wait > longGroundWait })
	line("  %-44s %s", "Answering everyone in good time", util.Select(len(long) == 0, "no long waits", fmt.Sprintf("%d to review", len(long))))

	line("")
	line("TO REVIEW")
	if len(r.Faults)+len(long) == 0 {
		line("  %s", util.Select(r.Clearances+r.Departures+r.Arrivals > 0, "Nothing. Nice work.", "Nothing."))
	}
	for _, f := range r.Faults {
		line("  %s  %s: %s", f.Time.Time().UTC().Format("15:04Z"), f.Callsign, f.What)
		if f.Said != "" {
			line("    You said:   %q", f.Said)
		}
		line("    Details:    %s", f.Detail)
		if f.Reference != "" {
			line("    Reference:  %s", f.Reference)
		}
	}
	for _, w := range long {
		line("  %s waited %d minutes: %s", w.Callsign, int(w.Wait.Minutes()), w.Request)
	}

	if s := r.Suggestions(); len(s) > 0 {
		line("")
		line("WORDING (suggestions only: the voice recognition can mishear)")
		for _, suggestion := range s {
			line("  %s", suggestion)
		}
	}
	return b.String()
}
