// sim/ground_report_test.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package sim

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestGroundReport(t *testing.T) {
	now := time.Date(2025, 11, 12, 17, 10, 0, 0, time.UTC)
	r := GroundRecord{
		Length:     time.Hour,
		Clearances: 5,
		Faults: []GroundFault{{Time: NewSimTime(now), Callsign: "ENY7104", What: "Readback error missed",
			Detail: "The pilot read the squawk back wrong.", Reference: "7110.65 2-4-3", Said: "Envoy 7104, readback correct"}},
		Waits: []GroundWait{{"N123AB", GroundRequestTaxi, 5 * time.Minute}, {"N456CD", GroundRequestTaxi, time.Minute}},
		Transmissions: []GroundTransmission{
			{Text: "Envoy 7104, cleared to Charlotte as filed"},
			{Text: "Envoy 7104, cleared to Charlotte airport as filed, expect flight level 350 10 minutes after departure"},
			{Text: "N123AB, cleared to taxi to runway 21 via alpha"},
		},
	}
	got := r.Text("S1 Clean", "", now)
	for _, want := range []string{"Readbacks                                    1 to review", "17:10Z  ENY7104: Readback error missed",
		`You said:   "Envoy 7104, readback correct"`, "N123AB waited 5 minutes: Taxi", "no mistakes", "once: \"Envoy 7104, cleared to Charlotte as filed\"",
		`"Cleared" isn't used for taxiing`, "The runway comes first"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, "N456CD") || strings.Contains(got, "Say when to expect") {
		t.Errorf("unexpected text in\n%s", got)
	}
}

// Every mistake that the sim records counts against a standard.
func TestGroundFaultsHaveStandards(t *testing.T) {
	recorded := regexp.MustCompile(`groundFault\([^"]*"([^"]+)"`)
	files, err := filepath.Glob("ground*.go")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, fn := range files {
		src, err := os.ReadFile(fn)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range recorded.FindAllStringSubmatch(string(src), -1) {
			n++
			if !slices.ContainsFunc(groundStandards, func(s groundStandard) bool { return slices.Contains(s.faults, m[1]) }) {
				t.Errorf("%s: %q is under no standard", fn, m[1])
			}
		}
	}
	if n == 0 {
		t.Error("found no mistakes in the source")
	}
}
