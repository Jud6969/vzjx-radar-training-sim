// scenario/ground_test.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package scenario

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	av "github.com/mmp/vice/aviation"
	"github.com/mmp/vice/aviation/db"
	"github.com/mmp/vice/log"
	"github.com/mmp/vice/math"
	"github.com/mmp/vice/sim"
	"github.com/mmp/vice/util"
)

// TestGroundScenarios has a controller who makes no mistakes work each ground
// scenario for a while: all of the traffic has to get where it is going.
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
	s, tcw := startGround(t, config, lg)
	gc := config.Ground

	tracks := s.GetStateUpdate(tcw).GroundTracks
	if len(tracks) == 0 || len(tracks) > 3 {
		t.Errorf("%d aircraft are parked at the start", len(tracks))
	}
	for _, gt := range tracks {
		if gt.Request != sim.GroundRequestNone {
			t.Errorf("%s has called before the session started", gt.ADSBCallsign)
		}
	}

	c := groundController{t: t, s: s, tcw: tcw, gc: gc, seen: make(map[av.ADSBCallsign]time.Time)}
	for i := range 5400 {
		s.Step(time.Second)
		c.work()
		if i == 2700 {
			s.CheckLeaks()
			checkRestore(t, s, tcw, config, lg)
		}
	}
	update := s.GetStateUpdate(tcw)
	if len(update.Tracks) > 0 && config.Ground == nil {
		t.Errorf("radar sees %d aircraft", len(update.Tracks))
	}
	r := s.GroundRecord
	t.Logf("%d clearances, %d departures, %d arrivals, %d go-arounds, %d faults", r.Clearances, r.Departures, r.Arrivals,
		r.GoArounds, len(r.Faults))
	for _, f := range r.Faults {
		t.Errorf("%s: %s: %s (said %q)", f.Callsign, f.What, f.Detail, f.Said)
	}
	if r.Departures < 12 || r.Arrivals < 4 || r.Clearances < 6 {
		t.Error("there was too little traffic")
	}
	if r.GoArounds > 1 {
		t.Errorf("%d arrivals went around", r.GoArounds)
	}
	for _, w := range r.Waits {
		if w.Wait > 2*time.Minute {
			t.Errorf("%s waited %s for %s", w.Callsign, w.Wait, w.Request)
		}
	}
	if bad := c.dirty > 0; bad != (gc.BadPlans > 0) {
		t.Errorf("%d flight plans had a mistake", c.dirty)
	}
	if c.misread == 0 {
		t.Error("no pilot read back wrong")
	}
	if ctrl := config.ControlPositions[gc.Position]; ctrl == nil || ctrl.Callsign != gc.Controller.Callsign {
		t.Errorf("the ground position is %+v", ctrl)
	}
}

func startGround(t *testing.T, config *sim.NewSimConfiguration, lg *log.Logger) (*sim.Sim, sim.TCW) {
	t.Helper()
	s := sim.NewSim(*config, lg)
	s.Activate(lg, config.WXProvider)
	tcw := sim.TCW(config.Ground.Position)
	s.State.Ground.ReadbackErrors *= 2 // so that there always are some
	if err := s.SignOn(tcw, s.AllScenarioPositions()); err != nil {
		t.Fatal(err)
	}
	s.Prespawn()
	return s, tcw
}

// TestGroundMistakes checks what pilots make of instructions that are wrong or
// incomplete.
func TestGroundMistakes(t *testing.T) {
	db.InitDB()
	lg := &log.Logger{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	var e util.ErrorLogger
	tables := Load(util.GetResourcesFS(), &e, lg)
	config, err := tables.NewSimConfigurationForScenario("SAV", "S1 Clean Flight Plans, Runway 21")
	if err != nil {
		t.Fatal(err)
	}
	config.StartTime = time.Date(2025, time.November, 12, 17, 0, 0, 0, time.UTC)
	s, tcw := startGround(t, config, lg)
	s.State.Ground.ReadbackErrors, s.State.Ground.ArrivalShare = 0, 0
	m := config.Ground.Map

	step := func(d time.Duration) {
		for range d / time.Second {
			s.Step(time.Second)
			if pt := s.NextPilotTransmission(tcw); pt != nil {
				s.TakePilotTransmission(tcw, *pt)
			}
		}
	}
	find := func(match func(*sim.GroundAircraft, *sim.Aircraft) bool) *sim.GroundAircraft {
		for range 3600 {
			for cs, ga := range util.SortedMap(s.GroundAircraft) {
				if match(ga, s.Aircraft[cs]) {
					return ga
				}
			}
			step(time.Second)
		}
		t.Fatal("no such aircraft")
		return nil
	}
	say := func(ga *sim.GroundAircraft, commands, want string) {
		t.Helper()
		res := s.RunAircraftControlCommands(tcw, ga.ADSBCallsign, commands, 0, 0, "")
		if res.Error != nil || !regexp.MustCompile(want).MatchString(res.ReadbackSpokenText) {
			t.Errorf("%s: %q, error %v; expected %q", commands, res.ReadbackSpokenText, res.Error, want)
		}
	}
	fault := func(ga *sim.GroundAircraft, what string) {
		t.Helper()
		if !slices.ContainsFunc(s.GroundRecord.Faults, func(f sim.GroundFault) bool {
			return f.Callsign == ga.ADSBCallsign && f.What == what
		}) {
			t.Errorf("%s: no %q in %+v", ga.ADSBCallsign, what, s.GroundRecord.Faults)
		}
	}
	park := func(ga *sim.GroundAircraft, name string) {
		spot, _ := m.Spot(name)
		ga.Spot, ga.Location, ga.Heading = name, spot.Location, spot.Heading
	}
	gaRamp := func(ga *sim.GroundAircraft) bool {
		return strings.HasPrefix(ga.Spot, "GA") && !ga.Arrival && !ga.Taxi.Started
	}

	// A clearance with parts missing: the pilot asks for them one by one.
	ifr := find(func(ga *sim.GroundAircraft, ac *sim.Aircraft) bool {
		return gaRamp(ga) && ga.Call == sim.GroundCallClearance
	})
	park(ifr, "GA6")
	ac := s.Aircraft[ifr.ADSBCallsign]
	say(ifr, "RW21 TX/A,A6", "clearance")
	say(ifr, "CLR/KMIA", "confirm|filed")
	say(ifr, "CLR/"+string(ac.ArrivalAirport)+" RTE M50", "as filed.*5 thousand|as filed.*five thousand")
	step(30 * time.Second)
	if ifr.Call != sim.GroundCallQuestion || ifr.Reminded == 0 {
		t.Errorf("the pilot didn't ask for the rest of the clearance: %+v", ifr)
	}
	say(ifr, "DF/125300 SQ4521", ".")
	if ifr.Call != sim.GroundCallNone {
		t.Error("the pilot is still asking")
	}

	// Taxi instructions that make no sense.
	say(ifr, "RW3 TX/A,A6", "confirm runway|runway")
	fault(ifr, "Wrong runway")
	say(ifr, "TX/A,A6", "[wW]hich runway|say the runway")
	say(ifr, "RW21 TX/F,F4", "unable")
	say(ifr, "RW21", "route|way")
	say(ifr, "RW21 TX/K,A6", "taxiway")
	if ifr.Taxi.Started {
		t.Error("taxied without good instructions")
	}
	say(ifr, "RW21 TX/A,A6", "alpha 6")
	for _, what := range []string{"Wrong altitude", "Wrong squawk", "Expected altitude not given", "Taxi route that doesn't work"} {
		fault(ifr, what)
	}

	// Holding position and continuing.
	step(20 * time.Second)
	say(ifr, "HP", "hold")
	step(10 * time.Second)
	at := ifr.Location
	step(20 * time.Second)
	if ifr.Location != at {
		t.Error("it didn't hold position")
	}
	say(ifr, "CT", "continu")
	step(20 * time.Second)
	if ifr.Location == at {
		t.Error("it didn't continue")
	}
	say(ifr, "TO/121900", `\?|confirm`)
	fault(ifr, "Wrong tower frequency")

	// It never enters the runway on its own.
	step(7 * time.Minute)
	rwy := m.Runways[0]
	if d := math.PointSegmentDistance(ifr.Location, rwy.Points[0], rwy.Points[len(rwy.Points)-1]); d < 150 || ifr.Taxi.HoldingShort != "21" {
		t.Errorf("it is %f feet from the runway, holding short of %q", d, ifr.Taxi.HoldingShort)
	}
	if ifr.Call != sim.GroundCallHoldingShort {
		t.Error("it didn't call from the hold line")
	}

	// Two aircraft nose to nose on A stay there until one turns around.
	a := find(func(ga *sim.GroundAircraft, ac *sim.Aircraft) bool {
		return gaRamp(ga) && ac.FlightRules == av.FlightRulesVFR && ga.Call == sim.GroundCallTaxi
	})
	park(a, "GA3")
	say(a, "RW21 TX/A,A6", "alpha 6")
	b := ifr // comes back from the hold line
	say(b, "PARK TX/A", "parking via alpha")
	step(3 * time.Minute)
	if a.Taxi.BlockedBy != b.ADSBCallsign || b.Taxi.BlockedBy != a.ADSBCallsign {
		t.Errorf("they aren't nose to nose: %+v %+v", a.Taxi, b.Taxi)
	}
	if a.Call != sim.GroundCallBlocked && b.Call != sim.GroundCallBlocked {
		t.Error("nobody said that they can't get by")
	}
	say(b, "TA", "one eighty|turning around")
	step(30 * time.Second)
	say(b, "RW21 TX/A,A6", "alpha 6")
	step(4 * time.Minute)
	if b.Taxi.HoldingShort != "21" || a.Taxi.BlockedBy != "" {
		t.Errorf("they are still stuck: %+v %+v", a.Taxi, b.Taxi)
	}
}

// groundController works a ground scenario the way it is meant to be.
type groundController struct {
	t              *testing.T
	s              *sim.Sim
	tcw            sim.TCW
	gc             *sim.GroundConfig
	seen           map[av.ADSBCallsign]time.Time
	dirty, misread int
}

func (c *groundController) say(callsign av.ADSBCallsign, commands string) {
	c.t.Helper()
	res := c.s.RunAircraftControlCommands(c.tcw, callsign, commands, 0, 0, "")
	if res.Error != nil {
		c.t.Errorf("%s %s: %v", callsign, commands, res.Error)
	}
	if testing.Verbose() {
		c.t.Logf("%s    %s %s -> %s", c.s.State.SimTime.Format("15:04:05"), callsign, commands, res.ReadbackSpokenText)
	}
}

func (c *groundController) work() {
	s, gc := c.s, c.gc
	for _, ga := range s.GroundAircraft {
		if t := &ga.Taxi; t.Started && !t.WithTower && t.SwitchToTower.IsZero() && !ga.Arrival && ga.Call == sim.GroundCallHoldingShort {
			c.say(ga.ADSBCallsign, "TO/118970")
		}
	}

	pt := s.NextPilotTransmission(c.tcw)
	if pt == nil || !s.TakePilotTransmission(c.tcw, *pt) {
		return
	}
	if testing.Verbose() {
		c.t.Logf("%s %s", s.State.SimTime.Format("15:04:05"), pt.Written)
	}
	callsign := pt.ADSBCallsign
	ga, ac := s.GroundAircraft[callsign], s.Aircraft[callsign]
	way, connector := "A", map[av.RunwayID]string{"21": "6", "3": "1"}[ga.Runway]
	if slices.Contains(gc.TerminalSpots, ga.Spot) {
		way, connector = "F", map[av.RunwayID]string{"21": "4", "3": "1"}[ga.Runway]
	}

	switch ga.Call {
	case sim.GroundCallClearance, sim.GroundCallQuestion:
		if ga.Call == sim.GroundCallQuestion {
			c.t.Errorf("%s: %q after a full clearance", callsign, pt.Written)
		}
		gt := c.track(callsign)
		alt := gt.CruiseAltitude
		switch ga.FiledWrong {
		case sim.PlanFaultDirection:
			alt -= 1000
		case sim.PlanFaultRVSM:
			alt = 28000 - (alt/1000%2)*1000
		}
		if ga.FiledWrong != sim.PlanFaultNone {
			c.dirty++
			if err := s.AmendGroundFlightPlan(c.tcw, sim.GroundPlanAmendment{Callsign: callsign, AircraftType: gt.AircraftType,
				Equipment: gt.EquipmentSuffix, Altitude: alt, Speed: gt.CruiseSpeed, Route: gt.Route}); err != nil {
				c.t.Error(err)
			}
		}
		if err := s.AssignGroundSquawk(c.tcw, callsign); err != nil {
			c.t.Error(err)
		}
		squawk := c.track(callsign).Squawk
		c.say(callsign, fmt.Sprintf("CLR/%s RTE M20 E%d DF/125300 SQ%s", ac.ArrivalAirport, alt/100, squawk))
		if part := ga.Clearance.Misread; part != "" {
			c.misread++
			fix := map[string]string{"altitude": "M20", "departure frequency": "DF/125300", "squawk": "SQ" + squawk.String()}[part]
			c.say(callsign, "NEG "+fix)
			if ga.Clearance.Misread != "" {
				c.t.Errorf("%s still has the wrong %s", callsign, part)
			}
		}
		c.say(callsign, "RBC")

	case sim.GroundCallTaxi:
		commands := fmt.Sprintf("RW%s TX/%s,%s%s", ga.Runway, way, way, connector)
		if ga.WantsFlightFollowing {
			commands += " FF/" + util.Select(ga.Southbound, "125300", "125125")
		}
		c.say(callsign, c.giveWay(way)+commands)

	case sim.GroundCallLanded:
		c.say(callsign, c.giveWay(way)+"PARK TX/"+way)

	case sim.GroundCallBlocked:
		c.t.Logf("%s: %s", callsign, pt.Written)
		c.say(callsign, "PARK")

	case sim.GroundCallHoldingShort:
		c.say(callsign, "TO/118970")
	}
}

// giveWay returns the command to give way to whoever taxis on the taxiway.
func (c *groundController) giveWay(way string) (commands string) {
	for callsign, ga := range util.SortedMap(c.s.GroundAircraft) {
		if t := &ga.Taxi; t.Started && !t.WithTower && t.HoldingShort == "" && t.ParkedAt.IsZero() && slices.Contains(t.Ways, way) {
			commands += "GW/" + string(callsign) + " "
		}
	}
	return commands
}

func (c *groundController) track(callsign av.ADSBCallsign) sim.GroundTrack {
	for _, gt := range c.s.GetStateUpdate(c.tcw).GroundTracks {
		if gt.ADSBCallsign == callsign {
			return gt
		}
	}
	c.t.Fatalf("%s isn't on the ground", callsign)
	return sim.GroundTrack{}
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
