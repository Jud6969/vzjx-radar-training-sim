// scenario/ground_test.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package scenario

import (
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	av "github.com/mmp/vice/aviation"
	"github.com/mmp/vice/aviation/db"
	"github.com/mmp/vice/log"
	"github.com/mmp/vice/sim"
	"github.com/mmp/vice/util"
)

// TestGroundScenarios runs each ground scenario for an hour: its departures
// stay parked, each on a spot of its own, and call for what they need.
func TestGroundScenarios(t *testing.T) {
	db.InitDB()
	lg := &log.Logger{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}

	var e util.ErrorLogger
	tables := Load(util.GetResourcesFS(), &e, lg)
	if e.HaveErrors() {
		t.Fatal(e.String())
	}

	tested := 0
	for facility, groups := range tables.Groups {
		for _, sg := range groups {
			for name, sc := range sg.Scenarios {
				if sc.Ground != nil {
					tested++
					t.Run(name, func(t *testing.T) { testGroundScenario(t, tables, facility, name, lg) })
				}
			}
		}
	}
	if tested == 0 {
		t.Error("there are no ground scenarios")
	}
}

func testGroundScenario(t *testing.T, tables *Tables, facility, name string, lg *log.Logger) {
	config, err := tables.NewSimConfigurationForScenario(facility, name)
	if err != nil {
		t.Fatal(err)
	}
	config.StartTime = time.Date(2025, time.November, 12, 17, 0, 0, 0, time.UTC)
	s := sim.NewSim(*config, lg)
	s.Activate(lg, config.WXProvider)
	gc := config.Ground
	tcw := sim.TCW(gc.Position)
	if err := s.SignOn(tcw, s.AllScenarioPositions()); err != nil {
		t.Fatal(err)
	}
	s.Prespawn()

	tracks := s.GetStateUpdate(tcw).GroundTracks
	if len(tracks) == 0 || len(tracks) > 3 {
		t.Errorf("%d aircraft are parked at the start", len(tracks))
	}
	for _, gt := range tracks {
		if gt.Request != sim.GroundRequestNone {
			t.Errorf("%s has called before the session started", gt.ADSBCallsign)
		}
	}

	for range 3600 {
		s.Step(time.Second)
	}
	update := s.GetStateUpdate(tcw)
	tracks = update.GroundTracks
	spots := make(map[string]av.ADSBCallsign)
	rules := make(map[av.FlightRules]int)
	for _, gt := range tracks {
		if other, ok := spots[gt.Spot]; ok {
			t.Errorf("%s and %s are both on %s", gt.ADSBCallsign, other, gt.Spot)
		}
		spots[gt.Spot] = gt.ADSBCallsign
		rules[gt.Rules]++

		spot, ok := gc.Map.Spot(gt.Spot)
		if !ok || strings.HasPrefix(gt.Spot, "RWY") || gt.Location != spot.Location {
			t.Errorf("%s is at %v rather than on its spot %q", gt.ADSBCallsign, gt.Location, gt.Spot)
		}
		if gt.Rules == av.FlightRulesIFR && (gt.Route == "" || gt.CruiseAltitude == 0 || gt.EquipmentSuffix == "") {
			t.Errorf("%s: incomplete flight plan: %+v", gt.ADSBCallsign, gt)
		}
		if gt.AircraftType == "" || gt.DepartureAirport != gc.Airport || gt.ArrivalAirport == "" {
			t.Errorf("%s: incomplete flight: %+v", gt.ADSBCallsign, gt)
		}
		want := util.Select(gt.Rules == av.FlightRulesIFR, sim.GroundRequestClearance, sim.GroundRequestTaxi)
		if update.SimTime.Sub(s.Aircraft[gt.ADSBCallsign].FirstSeen) > 3*time.Minute &&
			gt.Request != want && gt.Request != sim.GroundRequestNone {
			t.Errorf("%s wants %q", gt.ADSBCallsign, gt.Request)
		}
		if !s.Aircraft[gt.ADSBCallsign].WaitingForLaunch {
			t.Errorf("%s took off", gt.ADSBCallsign)
		}
	}
	if len(tracks) < 5 || rules[av.FlightRulesIFR] == 0 || rules[av.FlightRulesVFR] == 0 {
		t.Errorf("after an hour there are only %d IFR and %d VFR flights", rules[av.FlightRulesIFR], rules[av.FlightRulesVFR])
	}
	if len(update.Tracks) > 0 {
		t.Errorf("radar sees %d aircraft", len(update.Tracks))
	}
	if ctrl := config.ControlPositions[gc.Position]; ctrl == nil || ctrl.Callsign != gc.Controller.Callsign {
		t.Errorf("the ground position is %+v", ctrl)
	}

	s.CheckLeaks()
	checkRestore(t, s, tcw, config, lg)
	ac := s.Aircraft[tracks[0].ADSBCallsign]
	if err := s.DeleteAircraft(tcw, ac.ADSBCallsign); err != nil {
		t.Error(err)
	} else if n := len(s.GetStateUpdate(tcw).GroundTracks); n != len(tracks)-1 {
		t.Errorf("%d of %d aircraft are left after deleting one", n, len(tracks))
	}
	for _, gt := range tracks {
		t.Logf("%-8s %-7s %s %s %-6s %-14s %d %s %s", gt.ADSBCallsign, gt.TypeAndEquipment(), gt.Rules, gt.ArrivalAirport, gt.Spot, gt.Request, gt.CruiseAltitude, gt.Squawk, gt.Route)
	}
}

// checkRestore checks that a saved and restored sim has the same ground
// traffic and still runs.
func checkRestore(t *testing.T, s *sim.Sim, tcw sim.TCW, config *sim.NewSimConfiguration, lg *log.Logger) {
	t.Helper()
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var restored sim.Sim
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	restored.Activate(lg, config.WXProvider)
	restored.Step(time.Second)
	if was, is := len(s.GroundAircraft), len(restored.GroundAircraft); is < was {
		t.Errorf("%d of %d aircraft are left after restoring", is, was)
	}
	if restored.State.Ground == nil || len(restored.State.Ground.Map.Edges) != len(config.Ground.Map.Edges) {
		t.Error("the airport's map wasn't restored")
	}
}
