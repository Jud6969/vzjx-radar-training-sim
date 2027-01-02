// sim/ground.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package sim

import (
	"slices"
	"strings"
	"time"

	av "github.com/mmp/vice/aviation"
	"github.com/mmp/vice/aviation/db"
	"github.com/mmp/vice/ground"
	"github.com/mmp/vice/math"
	"github.com/mmp/vice/util"
)

// GroundConfig makes a scenario one that is worked from the tower: departures
// from its airport start at their parking spots and the user sees the
// airport's surface rather than a radar scope.
type GroundConfig struct {
	Airport av.ICAOAirportCode `json:"airport"`

	// Position is the ground controller's position and Controller describes
	// it. Facility configurations have only radar and tower positions.
	Position   TCP            `json:"position"`
	Controller *av.Controller `json:"controller"`
	// Tower and Departure are the positions that take over the aircraft.
	Tower     TCP `json:"tower"`
	Departure TCP `json:"departure"`

	// Flights of the airlines in TerminalAirlines park at TerminalSpots and
	// all of the others elsewhere.
	TerminalAirlines []string `json:"terminal_airlines,omitempty"`
	TerminalSpots    []string `json:"terminal_spots,omitempty"`

	// InitialAltitude is what IFR departures are cleared to.
	InitialAltitude int `json:"initial_altitude"`
	// BadPlans is the fraction of IFR flights with something wrong with their
	// flight plan.
	BadPlans float32 `json:"bad_flight_plans,omitempty"`
	// ReadbackErrors is the fraction of IFR pilots who read a part of their
	// clearance back wrong.
	ReadbackErrors float32 `json:"readback_errors,omitempty"`
	// ArrivalShare is how many flights land for each that departs.
	ArrivalShare float32 `json:"arrivals_per_departure,omitempty"`
	// Who VFR flights talk to for flight following, by the way that they go.
	SouthFollowing []av.Frequency `json:"southbound_flight_following,omitempty"`
	NorthFollowing []av.Frequency `json:"northbound_flight_following,omitempty"`

	// Map is the airport's surface. It is loaded along with the scenario, whose
	// file doesn't have it; saved sims do.
	Map *ground.Airport `json:"map,omitempty"`
}

// Finalize checks the configuration, whose Map must have been loaded.
func (gc *GroundConfig) Finalize(controllers map[ControlPosition]*av.Controller, e *util.ErrorLogger) {
	for _, name := range gc.TerminalSpots {
		if _, ok := gc.Map.Spot(name); !ok {
			e.ErrorString(`"terminal_spots": the airport's map has no parking spot %q`, name)
		}
	}
	for what, tcp := range util.SortedMap(map[string]TCP{"position": gc.Position, "tower": gc.Tower,
		"departure": gc.Departure}) {
		if _, ok := controllers[tcp]; !ok {
			e.ErrorString("%q: %q isn't a control position", what, tcp)
		}
	}
}

// parkingSpots returns the spots where the flight may park.
func (gc *GroundConfig) parkingSpots(callsign string) []ground.Spot {
	terminal := slices.ContainsFunc(gc.TerminalAirlines, func(icao string) bool {
		number, ok := strings.CutPrefix(callsign, icao)
		return ok && number != "" && number[0] >= '0' && number[0] <= '9'
	})
	return util.FilterSlice(gc.Map.ParkingSpots(), func(spot ground.Spot) bool {
		return slices.Contains(gc.TerminalSpots, spot.Name) == terminal
	})
}

// GroundRequest is what a pilot on the ground wants from the controller.
type GroundRequest int

const (
	GroundRequestNone GroundRequest = iota
	GroundRequestClearance
	GroundRequestTaxi
	GroundRequestParking
)

func (r GroundRequest) String() string {
	return [...]string{"", "IFR clearance", "Taxi", "Parking"}[r]
}

// GroundAircraft is an aircraft on the surface of a ground scenario's airport.
type GroundAircraft struct {
	ADSBCallsign av.ADSBCallsign
	Spot         string      // where it is parked or is going to park
	Runway       av.RunwayID // that it departs from or landed on
	Arrival      bool

	Location ground.Point
	Heading  math.TrueHeading
	Altitude float32 // feet above the airport
	Speed    float32 // feet per second

	// Request is what the pilot wants and RequestTime is when they called
	// with it or, until then, when they are going to.
	Request     GroundRequest
	RequestTime Time

	// Call is what the pilot is about to say or said last. They repeat it at
	// NextReminder if there was no answer.
	Call         GroundCall
	NextReminder Time
	Reminded     int

	Clearance GroundClearance
	Taxi      GroundTaxi

	// VFR flights leave to the south or the north, and may want flight
	// following, for which they are told who to contact.
	Southbound           bool
	WantsFlightFollowing bool
	FlightFollowing      av.Frequency

	// FiledWrong says what is wrong with the filed flight plan.
	FiledWrong PlanFault
	// SquawkShown is set once the controller has assigned the flight its code.
	SquawkShown bool
	Remarks     string

	// LastHeard and ClearanceHeard are what the controller said last, and last
	// about the clearance.
	LastHeard, ClearanceHeard string

	// said has what the transmission that the pilot is hearing has changed.
	said groundTransmission
}

// GroundTrack is what the user sees of an aircraft on the ground, along with
// what it filed.
type GroundTrack struct {
	GroundAircraft

	Rules            av.FlightRules
	AircraftType     string
	EquipmentSuffix  string
	WeightClass      string
	DepartureAirport av.ICAOAirportCode
	ArrivalAirport   av.ICAOAirportCode
	Route            string
	CruiseAltitude   int // filed; 0 if none
	CruiseSpeed      int
	Squawk           av.Squawk // assigned; 0 if none
	CID              string
	HasFlightPlan    bool
	FiledType        string // in the flight plan, which may have been amended
}

// TypeAndEquipment returns the aircraft's type and equipment as on a flight
// strip, e.g. "B738/L".
func (gt *GroundTrack) TypeAndEquipment() string {
	if gt.EquipmentSuffix == "" {
		return gt.AircraftType
	}
	return gt.AircraftType + "/" + gt.EquipmentSuffix
}

const (
	// Only the last part of the prespawn fills the parking spots, and only
	// with a few aircraft, so that a session starts with something to do but
	// not with everyone calling at once.
	groundPrespawn    = 10 * time.Minute
	maxGroundPrespawn = 3

	minGroundCallDelay = 20 * time.Second
	maxGroundCallDelay = 2 * time.Minute
)

// isGroundAirport reports whether departures from the airport start at their
// parking spots.
func (s *Sim) isGroundAirport(icao av.ICAOAirportCode) bool {
	return s.State.Ground != nil && s.State.Ground.Airport == icao
}

// freeParkingSpots returns the spots that the flight may park at now.
func (s *Sim) freeParkingSpots(callsign string) []ground.Spot {
	return util.FilterSlice(s.State.Ground.parkingSpots(callsign), func(spot ground.Spot) bool {
		for _, ga := range s.GroundAircraft {
			if ga.Spot == spot.Name {
				return false
			}
		}
		return true
	})
}

// groundDeparture says what to do with a departure that is due at the ground
// scenario's airport: drop it for good or wait with it until there is room.
// At other airports it is always neither.
func (s *Sim) groundDeparture(icao av.ICAOAirportCode, callsign string) (drop, wait bool) {
	if !s.isGroundAirport(icao) {
		return false, false
	}
	if s.prespawn {
		left := NewSimTime(s.Selection.StartTime).Sub(s.State.SimTime)
		if left > groundPrespawn || len(s.GroundAircraft) >= maxGroundPrespawn {
			return true, false
		}
	}
	return false, len(s.freeParkingSpots(callsign)) == 0
}

// parkDeparture puts a new departure from the ground scenario's airport at a
// parking spot, where its pilot gets ready to call. It returns false if there
// is none free. The flight itself waits at the runway like any other
// departure that hasn't launched; where the aircraft is until takeoff is up to
// its GroundAircraft.
func (s *Sim) parkDeparture(ac *Aircraft, runway av.RunwayID) bool {
	spots := s.freeParkingSpots(string(ac.ADSBCallsign))
	if len(spots) == 0 {
		return false
	}
	spot := spots[s.Rand.Intn(len(spots))]
	gc := s.State.Ground

	if fp := s.aircraftFlightPlan(ac); fp != nil && fp.EquipmentSuffix == "" {
		fp.EquipmentSuffix = equipmentSuffix(ac.AircraftType)
	}

	ac.WaitingForLaunch = true
	s.addAircraft(*ac)
	if s.GroundAircraft == nil {
		s.GroundAircraft = make(map[av.ADSBCallsign]*GroundAircraft)
	}
	s.Aircraft[ac.ADSBCallsign].ControllerFrequency = ControlPosition(gc.Position)
	ga := &GroundAircraft{
		ADSBCallsign: ac.ADSBCallsign,
		Spot:         spot.Name,
		Runway:       runway,
		Location:     spot.Location,
		Heading:      spot.Heading,
		RequestTime:  s.State.SimTime.Add(s.Rand.DurationRange(minGroundCallDelay, maxGroundCallDelay)),
	}
	if ac.FlightRules == av.FlightRulesVFR {
		ga.Southbound = db.DB.Airports[ac.ArrivalAirport].Location[1] < db.DB.Airports[ac.DepartureAirport].Location[1]
		ga.WantsFlightFollowing = s.Rand.Intn(3) == 0
	}
	s.GroundAircraft[ac.ADSBCallsign] = ga
	s.finishFiledPlan(s.Aircraft[ac.ADSBCallsign], ga)
	return true
}

// updateGround advances the aircraft on the ground by a second.
func (s *Sim) updateGround() {
	if s.State.Ground == nil {
		return
	}
	s.landGroundArrivals()
	for callsign, ga := range util.SortedMap(s.GroundAircraft) {
		ac, ok := s.Aircraft[callsign]
		if !ok {
			delete(s.GroundAircraft, callsign)
			continue
		}
		s.updateGroundPilot(ac, ga)
		s.moveGroundAircraft(ac, ga)
	}
	s.updateTower()
}

// makeGroundTracks returns the aircraft on the ground as the user sees them,
// sorted by callsign.
func (s *Sim) makeGroundTracks() []GroundTrack {
	var tracks []GroundTrack
	for callsign, ga := range util.SortedMap(s.GroundAircraft) {
		ac, ok := s.Aircraft[callsign]
		if !ok {
			continue
		}
		gt := GroundTrack{
			GroundAircraft:   *ga,
			Rules:            ac.FlightRules,
			AircraftType:     ac.AircraftType,
			WeightClass:      db.DB.AircraftPerformance[ac.AircraftType].WeightClass,
			DepartureAirport: ac.DepartureAirport,
			ArrivalAirport:   ac.ArrivalAirport,
		}
		if fp := s.aircraftFlightPlan(ac); fp != nil {
			gt.EquipmentSuffix = fp.EquipmentSuffix
			gt.Route = fp.Route
			gt.CID = fp.CID
			gt.HasFlightPlan = true
			gt.FiledType = fp.AircraftType
			gt.CruiseAltitude = fp.RequestedAltitude
			gt.CruiseSpeed = fp.CruiseSpeed
			if ga.SquawkShown {
				gt.Squawk = fp.AssignedSquawk
			}
		}
		tracks = append(tracks, gt)
	}
	return tracks
}

// discardUnparkedDeparture gives back what a departure was given when it was
// created, since there is no spot to park it at.
func (s *Sim) discardUnparkedDeparture(ac *Aircraft) {
	s.lg.Infof("%s: no free parking spot", ac.ADSBCallsign)
	s.deleteAircraft(ac, DeletePrespawn)
}
