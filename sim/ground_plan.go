// sim/ground_plan.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package sim

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	av "github.com/mmp/vice/aviation"
	"github.com/mmp/vice/aviation/db"
	"github.com/mmp/vice/math"
	"github.com/mmp/vice/util"
)

// PlanFault is something that is wrong with a filed flight plan.
type PlanFault int

const (
	PlanFaultNone PlanFault = iota
	PlanFaultDirection
	PlanFaultRVSM
)

// Flight levels above this one and below 420 are for RVSM aircraft only.
const highestNonRVSM = 28000

// rvsmCapable reports whether the equipment suffix includes RVSM (AIM table
// 5-1-4).
func rvsmCapable(suffix string) bool { return slices.Contains([]string{"L", "W", "Z"}, suffix) }

// equipmentSuffix returns what aircraft of the type normally file.
func equipmentSuffix(actype string) string {
	return util.Select(db.DB.AircraftPerformance[actype].Engine.AircraftType == "J", "L", "G")
}

func approachSpeed(actype string) float32 { // feet per second
	switch db.DB.AircraftPerformance[actype].Engine.AircraftType {
	case "J":
		return 225
	case "T":
		return 180
	default:
		return 125
	}
}

// wantsEvenAltitude returns whether IFR flights between the airports cruise
// at an even altitude: westbound ones, and by the SAV SOP those down the east
// coast of Florida, while those down its west coast have an odd one.
func (s *Sim) wantsEvenAltitude(depart, arrive av.ICAOAirportCode) (even bool, why string) {
	dep, arr := db.DB.Airports[depart], db.DB.Airports[arrive]
	if florida := arr.Location[1] < 30.8 && arr.Location[1] > 24 && arr.Location[0] > -87.7 &&
		arr.Location[0] < -79.5; florida && dep.Location[1] > arr.Location[1] {
		if arr.Location[0] > -81.9 {
			return true, "down the east coast of Florida, so an even altitude (SAV SOP 2.2)"
		}
		return false, "down the west coast of Florida, so an odd altitude (SAV SOP 2.2)"
	}
	hdg := math.TrueToMagnetic(math.Heading2LL(dep.Location, arr.Location), s.State.MagneticVariation)
	if hdg >= 180 {
		return true, "westbound, so an even altitude (7110.65 4-5-2)"
	}
	return false, "eastbound, so an odd altitude (7110.65 4-5-2)"
}

// planFault returns what is wrong with a flight plan and what would be right.
func (s *Sim) planFault(fp *FlightPlan) (PlanFault, string) {
	if alt := fp.RequestedAltitude; alt > highestNonRVSM && alt < 42000 && !rvsmCapable(fp.EquipmentSuffix) {
		return PlanFaultRVSM, fmt.Sprintf("%s/%s can't fly RVSM, so it has to stay at or below FL280 (7110.65 4-5-2)",
			fp.AircraftType, fp.EquipmentSuffix)
	}
	if fp.RequestedAltitude <= 41000 {
		if even, why := s.wantsEvenAltitude(fp.DepartureAirport, fp.ArrivalAirport); even != (fp.RequestedAltitude/1000%2 == 0) {
			return PlanFaultDirection, why
		}
	}
	return PlanFaultNone, ""
}

// finishFiledPlan makes the flight plan of a parked departure what the
// scenario calls for: right, or with something wrong for the controller to
// find.
func (s *Sim) finishFiledPlan(ac *Aircraft, ga *GroundAircraft) {
	fp := s.aircraftFlightPlan(ac)
	if fp == nil || ac.FlightRules != av.FlightRulesIFR {
		return
	}
	even, _ := s.wantsEvenAltitude(ac.DepartureAirport, ac.ArrivalAirport)
	alt := min(fp.RequestedAltitude/1000*1000, 41000)
	if !rvsmCapable(fp.EquipmentSuffix) {
		alt = min(alt, highestNonRVSM)
	}
	alt = max(alt, 4000)
	if (alt/1000%2 == 0) != even {
		alt -= 1000
	}

	if bad := s.State.Ground.BadPlans; bad > 0 && s.Rand.Float32() < bad {
		if alt > highestNonRVSM && s.Rand.Intn(5) < 2 {
			ga.FiledWrong = PlanFaultRVSM
			fp.EquipmentSuffix = []string{"G", "A", "I"}[s.Rand.Intn(3)]
		} else {
			ga.FiledWrong = PlanFaultDirection
			alt += 1000
		}
	}
	s.setCruiseAltitude(ac, fp, alt)
}

func (s *Sim) setCruiseAltitude(ac *Aircraft, fp *FlightPlan, alt int) {
	fp.RequestedAltitude = alt
	ac.CruiseAltitude = alt
	ac.Nav.FinalAltitude = float32(alt)
}

// GroundPlanAmendment is a change that the controller makes to the flight plan
// of an aircraft on the ground.
type GroundPlanAmendment struct {
	Callsign     av.ADSBCallsign
	AircraftType string
	Equipment    string
	Altitude     int
	Speed        int
	Route        string
	Remarks      string
}

var (
	ErrNoGroundFlightPlan = errors.New("No flight plan")
	ErrIllegalAltitude    = errors.New("Illegal altitude")
)

func (s *Sim) groundPlan(callsign av.ADSBCallsign) (*Aircraft, *GroundAircraft, *FlightPlan, error) {
	ga, ok := s.GroundAircraft[callsign]
	if !ok {
		return nil, nil, nil, ErrNoMatchingFlightPlan
	}
	ac := s.Aircraft[callsign]
	fp := s.aircraftFlightPlan(ac)
	if fp == nil {
		return nil, nil, nil, ErrNoGroundFlightPlan
	}
	return ac, ga, fp, nil
}

// AmendGroundFlightPlan changes the flight plan of an aircraft on the ground.
func (s *Sim) AmendGroundFlightPlan(tcw TCW, a GroundPlanAmendment) error {
	s.lastControlCommandTime = time.Now()
	ac, ga, fp, err := s.groundPlan(a.Callsign)
	if err != nil {
		return err
	}
	if a.Altitude < 1000 || a.Altitude > 60000 {
		return ErrIllegalAltitude
	}
	if _, ok := db.DB.AircraftPerformance[strings.ToUpper(a.AircraftType)]; !ok {
		return ErrIllegalACType
	}
	fp.AircraftType = strings.ToUpper(a.AircraftType)
	fp.EquipmentSuffix = strings.ToUpper(a.Equipment)
	fp.CruiseSpeed = a.Speed
	fp.Route = strings.ToUpper(a.Route)
	ga.Remarks = a.Remarks
	s.setCruiseAltitude(ac, fp, a.Altitude)
	return nil
}

// AssignGroundSquawk gives an aircraft on the ground its squawk code, or
// another one if it has one already.
func (s *Sim) AssignGroundSquawk(tcw TCW, callsign av.ADSBCallsign) error {
	s.lastControlCommandTime = time.Now()
	_, ga, fp, err := s.groundPlan(callsign)
	if err != nil {
		return err
	}
	if ga.SquawkShown || fp.AssignedSquawk == 0 {
		if err := s.reassignSquawk(fp); err != nil {
			return err
		}
	}
	ga.SquawkShown = true
	return nil
}

///////////////////////////////////////////////////////////////////////////
// What the report is made from

// GroundRecord is what happened in a session of a ground scenario.
type GroundRecord struct {
	Faults        []GroundFault
	Waits         []GroundWait
	Transmissions []GroundTransmission
	Clearances    int
	Departures    int
	Arrivals      int
	GoArounds     int
	// Unconfirmed is how many flights taxied without hearing that their
	// readback was correct.
	Unconfirmed int
	Length      time.Duration // set by GroundReport
}

// GroundFault is a mistake that the controller made.
type GroundFault struct {
	Time      Time
	Callsign  av.ADSBCallsign
	What      string
	Detail    string // what was expected
	Reference string
	Said      string
}

// GroundWait is how long a pilot waited for an answer.
type GroundWait struct {
	Callsign av.ADSBCallsign
	Request  GroundRequest
	Wait     time.Duration
}

// GroundTransmission is what the controller said, as it was understood.
type GroundTransmission struct {
	Time     Time
	Callsign av.ADSBCallsign
	Text     string
}

// groundFault notes a mistake, but the same one only once for a flight.
func (s *Sim) groundFault(ga *GroundAircraft, what, detail, reference string) {
	if slices.ContainsFunc(s.GroundRecord.Faults, func(f GroundFault) bool {
		return f.Callsign == ga.ADSBCallsign && f.What == what && f.Detail == detail
	}) {
		return
	}
	s.GroundRecord.Faults = append(s.GroundRecord.Faults, GroundFault{
		Time: s.State.SimTime, Callsign: ga.ADSBCallsign, What: what, Detail: detail, Reference: reference, Said: ga.LastHeard})
}

// checkClearance notes what was wrong with an IFR flight's clearance when it
// starts to taxi with it.
func (s *Sim) checkClearance(ac *Aircraft, ga *GroundAircraft) {
	fp := s.aircraftFlightPlan(ac)
	if fp == nil || ac.FlightRules != av.FlightRulesIFR {
		return
	}
	gc, c := s.State.Ground, &ga.Clearance
	heard := ga.LastHeard
	ga.LastHeard = ga.ClearanceHeard
	defer func() { ga.LastHeard = heard }()

	s.GroundRecord.Clearances++
	if !c.Confirmed {
		s.GroundRecord.Unconfirmed++
	}
	if c.Misread != "" {
		s.groundFault(ga, "Readback error missed", "The pilot read the "+c.Misread+" back wrong and wasn't corrected.", "7110.65 2-4-3")
		c.Missed, c.Misread = c.Misread, ""
	}
	if fault, why := s.planFault(fp); fault != PlanFaultNone {
		s.groundFault(ga, "Flight plan error missed", fmt.Sprintf("Filed at %s: %s.", av.FormatAltitude(float32(fp.RequestedAltitude)), why), "7110.65 4-5-2, 2-3-8; SAV SOP")
	}
	if c.Missed != clearanceAltitude && gc.InitialAltitude != 0 && c.Altitude != gc.InitialAltitude {
		s.groundFault(ga, "Wrong altitude", fmt.Sprintf("Cleared to %s; departures maintain %s.", av.FormatAltitude(float32(c.Altitude)),
			av.FormatAltitude(float32(gc.InitialAltitude))), "HXD SOP; 7110.65 4-2-1")
	}
	if !c.has(clearanceExpect) {
		if fp.RequestedAltitude > gc.InitialAltitude {
			s.groundFault(ga, "Expected altitude not given", fmt.Sprintf("Expect %s 10 minutes after departure.",
				av.FormatAltitude(float32(fp.RequestedAltitude))), "7110.65 4-2-1")
		}
	} else if c.Expect != fp.RequestedAltitude {
		s.groundFault(ga, "Wrong altitude", fmt.Sprintf("Told to expect %s; the flight plan has %s.", av.FormatAltitude(float32(c.Expect)),
			av.FormatAltitude(float32(fp.RequestedAltitude))), "7110.65 4-2-1")
	}
	if dep := s.State.Controllers[ControlPosition(gc.Departure)]; c.Missed != clearanceFrequency && !closeFrequency(c.Frequency, dep.Frequency) {
		s.groundFault(ga, "Wrong departure frequency", fmt.Sprintf("Given %s; departure is on %s.", c.Frequency, dep.Frequency), "SAV SOP 2.3")
	}
	if c.Missed != clearanceSquawk && (!ga.SquawkShown || c.Squawk != fp.AssignedSquawk) {
		s.groundFault(ga, "Wrong squawk", fmt.Sprintf("Given %s; %s.", c.Squawk,
			util.Select(ga.SquawkShown, "the assigned code is "+fp.AssignedSquawk.String(), "no code was assigned in the flight plan")), "")
	}
}
