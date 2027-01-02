// sim/ground_pilot.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package sim

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	av "github.com/mmp/vice/aviation"
	"github.com/mmp/vice/math"
	"github.com/mmp/vice/speech"
	"github.com/mmp/vice/util"
)

// This file has what the pilots of a ground scenario say and understand. The
// commands for them, which the speech decoder makes and which can be typed:
//
//	CLR/KATL       cleared to Atlanta ("CLR/?" if it wasn't understood)
//	RTE            as filed
//	M20            maintain 2,000
//	E340           expect flight level 340 10 minutes after departure
//	DF/125300      departure frequency 125.3
//	SQ4524         squawk 4524
//	RBC, NEG       readback correct, negative
//	RTC            asks if the pilot is ready to copy
//	AM340          offers another cruise altitude
//	RVSM           asks if the aircraft is RVSM capable
//	RW21           runway 21
//	TX/A,A6        taxi via A, A6
//	HS/21, HS/A    hold short of runway 21, of A
//	X21            cross runway 21
//	PARK, PARK/GA2 taxi to parking
//	TL, TR, TL/A   progressive taxi: turn left, right, left on A
//	TA             make a 180
//	HP, CT         hold position, continue
//	GW/N123        give way to N123
//	FOL/N123       follow N123
//	PB             pushback approved
//	TO, TO/118975  contact tower
//	FF/125300      contact approach on 125.3 for flight following
//	ATIS/M         information M is current
//	GA, STBY       go ahead, stand by
//	POS            say position

// GroundCall is something that a pilot on the ground calls the controller for.
type GroundCall int

const (
	GroundCallNone GroundCall = iota
	GroundCallClearance
	GroundCallTaxi
	GroundCallQuestion     // for the parts of the clearance that are missing
	GroundCallHoldingShort // of a runway
	GroundCallLanded
	GroundCallBlocked // nose to nose with another aircraft
)

// The parts of an IFR clearance.
const (
	clearanceLimit     = "clearance limit"
	clearanceRoute     = "route"
	clearanceAltitude  = "altitude"
	clearanceExpect    = "expected altitude"
	clearanceFrequency = "departure frequency"
	clearanceSquawk    = "squawk"
)

// requiredClearance has what a pilot needs to depart, in the order that they
// ask for it.
var requiredClearance = []string{clearanceLimit, clearanceRoute, clearanceAltitude, clearanceFrequency, clearanceSquawk}

// GroundClearance is an IFR clearance as the pilot understood it.
type GroundClearance struct {
	Given     []string // the parts that the pilot has
	Limit     av.ICAOAirportCode
	Altitude  int
	Expect    int
	Frequency av.Frequency
	Squawk    av.Squawk

	// Misread is the part that the pilot read back wrong, if the controller
	// hasn't corrected it.
	Misread string
	// Missed is the part that the pilot has wrong for good.
	Missed string
	// Erred is set once the pilot has made a mistake; they make only one.
	Erred     bool
	Confirmed bool // "readback correct"
}

func (c *GroundClearance) has(part string) bool { return slices.Contains(c.Given, part) }

func (c *GroundClearance) missing() []string {
	return util.FilterSlice(requiredClearance, func(part string) bool { return !c.has(part) })
}

func (c *GroundClearance) complete() bool { return len(c.missing()) == 0 }

// groundTransmission is what one transmission of the controller gave a pilot.
type groundTransmission struct {
	heard     bool
	clearance bool // part of a clearance
	taxi      bool // a runway, route or destination
	giveWay   bool
	holdShort []string
	cross     []string
}

const groundReminderDelay = 150 * time.Second

// enqueueGroundCall has the pilot make a call once the frequency is free.
func (s *Sim) enqueueGroundCall(ga *GroundAircraft, call GroundCall, delay time.Duration) {
	s.dropPendingContacts(ga.ADSBCallsign, PendingTransmissionGround)
	ga.Call = call
	ga.NextReminder = Time{}
	s.addPendingContact(PendingContact{
		ADSBCallsign: ga.ADSBCallsign,
		TCP:          s.State.Ground.Position,
		ReadyTime:    s.State.SimTime.Add(delay),
		Type:         PendingTransmissionGround,
	})
}

// groundCallMade notes that the pilot has made their call.
func (s *Sim) groundCallMade(ac *Aircraft) {
	ga, ok := s.GroundAircraft[ac.ADSBCallsign]
	if !ok {
		return
	}
	if ga.Reminded == 0 && (ga.Call == GroundCallClearance || ga.Call == GroundCallTaxi || ga.Call == GroundCallLanded) {
		ga.RequestTime = s.State.SimTime
	}
	ga.Reminded++
	ga.NextReminder = s.State.SimTime.Add(groundReminderDelay + s.Rand.DurationRange(0, 30*time.Second))
}

// updateGroundPilot has the pilot call when it is time to.
func (s *Sim) updateGroundPilot(ac *Aircraft, ga *GroundAircraft) {
	if s.prespawn || ac.ControllerFrequency != ControlPosition(s.State.Ground.Position) {
		return
	}
	now := s.State.SimTime
	switch {
	case ga.Call == GroundCallNone && ga.Request == GroundRequestNone && !ga.Arrival && !ga.Taxi.Started &&
		!now.Before(ga.RequestTime):
		ga.Reminded = 0
		if ac.FlightRules == av.FlightRulesIFR && !ga.Clearance.complete() {
			ga.Request = GroundRequestClearance
			s.enqueueGroundCall(ga, GroundCallClearance, 0)
		} else {
			ga.Request = GroundRequestTaxi
			s.enqueueGroundCall(ga, GroundCallTaxi, 0)
		}

	case ga.Call != GroundCallNone && !ga.NextReminder.IsZero() && now.After(ga.NextReminder):
		s.enqueueGroundCall(ga, ga.Call, 0)
	}
}

// groundAnswered notes that the controller has dealt with the pilot's call.
func (s *Sim) groundAnswered(ga *GroundAircraft) {
	if ga.Reminded > 0 && ga.Request != GroundRequestNone {
		s.GroundRecord.Waits = append(s.GroundRecord.Waits, GroundWait{
			Callsign: ga.ADSBCallsign,
			Request:  ga.Request,
			Wait:     s.State.SimTime.Sub(ga.RequestTime),
		})
	}
	s.dropPendingContacts(ga.ADSBCallsign, PendingTransmissionGround)
	ga.Call = GroundCallNone
	ga.Request = GroundRequestNone
	ga.Reminded = 0
	ga.NextReminder = Time{}
}

// parkingPlace returns how the pilot says where they are parked.
func (s *Sim) parkingPlace(ga *GroundAircraft) string {
	if slices.Contains(s.State.Ground.TerminalSpots, ga.Spot) {
		return "[at the terminal|at gate " + ga.Spot + "]"
	}
	return "[at the GA ramp|at the FBO|on the ramp]"
}

// groundCallTransmission returns what the pilot says for their call.
func (s *Sim) groundCallTransmission(ac *Aircraft) *speech.RadioTransmission {
	ga := s.GroundAircraft[ac.ADSBCallsign]
	rt := &speech.RadioTransmission{Type: speech.RadioTransmissionContact}
	atis := s.State.ATISLetter[s.State.Ground.Airport]
	reminder := ga.Reminded > 0
	if reminder {
		rt.Add("[just checking in again|did you get our last call|still with you]")
	}

	switch ga.Call {
	case GroundCallClearance:
		if reminder {
			rt.Add("[looking for our IFR clearance|still waiting on our clearance] to {airport}", ac.ArrivalAirport)
			break
		}
		rt.Add(s.parkingPlace(ga)+", with information {ch}", atis)
		rt.Add("[ready to copy|request|looking for our|like to get our] IFR [clearance |]to {airport}", ac.ArrivalAirport)

	case GroundCallTaxi:
		if reminder {
			rt.Add("[ready to taxi|still looking for taxi]")
			break
		}
		if ac.FlightRules == av.FlightRulesIFR {
			rt.Add(s.parkingPlace(ga) + ", [ready to taxi|ready to taxi, IFR|request taxi]")
			break
		}
		rt.Add(s.parkingPlace(ga)+", with information {ch}", atis)
		rt.Add("[ready to taxi|request taxi], VFR " + util.Select(ga.Southbound, "[southbound|to the south]", "[northbound|to the north]"))
		if ga.WantsFlightFollowing {
			rt.Add("[and we'd like flight following|requesting flight following]")
		}

	case GroundCallQuestion:
		switch missing := ga.Clearance.missing(); {
		case len(missing) == 0:
			rt.Add("[was our readback correct|did you get our readback]")
		case missing[0] == clearanceLimit:
			rt.Add("[confirm we're cleared to|are we cleared all the way to] {airport}", ac.ArrivalAirport)
		case missing[0] == clearanceRoute:
			rt.Add("[is that as filed|what's our route|are we cleared as filed]")
		case missing[0] == clearanceAltitude:
			rt.Add("[what's our initial altitude|what altitude are we maintaining]")
		case missing[0] == clearanceFrequency:
			rt.Add("[what's the departure frequency|can we get the departure frequency]")
		case missing[0] == clearanceSquawk:
			rt.Add("[what's our squawk|can we get a squawk code]")
		}

	case GroundCallHoldingShort:
		rwy := ga.Taxi.HoldingShort
		if rwy == string(ga.Runway) && !ga.Arrival {
			rt.Add("holding short [of |]runway {rwy}[, ready for departure|, ready to go|]", rwy)
		} else {
			rt.Add("holding short [of |]runway {rwy}", rwy)
		}

	case GroundCallLanded:
		rt.Add("[clear of|off] runway {rwy} at {twys}", string(ga.Runway), ga.Taxi.ExitWay)
		rt.Add("[taxi|request taxi] to " + util.Select(slices.Contains(s.State.Ground.TerminalSpots, ga.Spot),
			"the terminal", "[parking|the FBO|the ramp]"))

	case GroundCallBlocked:
		rt.Add("[we're nose to nose with|we can't get by|we're blocked by] {callsign}",
			speech.CallsignArg{Callsign: ga.Taxi.BlockedBy, AlwaysFullCallsign: true})
		rt.Type = speech.RadioTransmissionUnexpected
	}
	return rt
}

// startGroundTransmission is called before the commands of a transmission run.
func (s *Sim) startGroundTransmission(callsign av.ADSBCallsign, said string) {
	if ga, ok := s.GroundAircraft[callsign]; ok {
		ga.said = groundTransmission{}
		ga.LastHeard = said
	}
}

// misread reports whether the pilot gets this part of the clearance wrong.
func (s *Sim) misread(ga *GroundAircraft, part string) bool {
	c := &ga.Clearance
	if c.Misread == part || c.Missed == part {
		// Corrected.
		c.Misread, c.Missed = "", ""
		return false
	}
	if c.Erred || c.has(part) || s.Rand.Float32() >= s.State.Ground.ReadbackErrors/3 {
		return false
	}
	c.Erred, c.Misread = true, part
	return true
}

func (s *Sim) hearClearance(ga *GroundAircraft, part string) {
	ga.said.clearance = true
	if !strings.Contains(ga.ClearanceHeard, ga.LastHeard) {
		ga.ClearanceHeard = strings.TrimSpace(ga.ClearanceHeard + " / " + ga.LastHeard)
		ga.ClearanceHeard = strings.TrimPrefix(ga.ClearanceHeard, "/ ")
	}
	if !ga.Clearance.has(part) {
		ga.Clearance.Given = append(ga.Clearance.Given, part)
	}
}

// swapDigits returns a four-digit number with two of its digits swapped, or
// another digit if that makes no difference.
func swapDigits(code string) string {
	b := []byte(code)
	for i := len(b) - 1; i > 0; i-- {
		if b[i] != b[i-1] {
			b[i], b[i-1] = b[i-1], b[i]
			return string(b)
		}
	}
	b[len(b)-1] = '0' + (b[len(b)-1]-'0'+1)%8
	return string(b)
}

// closeFrequency reports whether two frequencies are the same one: 118.97 and
// 118.975 are.
func closeFrequency(a, b av.Frequency) bool { return math.Abs(int(a)-int(b)) <= 5 }

// runGroundCommand runs a command for an aircraft on the ground.
func (s *Sim) runGroundCommand(tcw TCW, callsign av.ADSBCallsign, command string) (speech.CommandIntent, error) {
	var err error
	intent, derr := s.dispatchAircraftCommand(tcw, callsign, s.checkCanCommand,
		func(tcw TCW, ac *Aircraft) speech.CommandIntent {
			var intent speech.CommandIntent
			intent, err = s.groundCommand(tcw, ac, s.GroundAircraft[callsign], command)
			return intent
		})
	if derr != nil {
		return nil, derr
	}
	return intent, err
}

func (s *Sim) groundCommand(tcw TCW, ac *Aircraft, ga *GroundAircraft, command string) (speech.CommandIntent, error) {
	phrase, unable := speech.MakePhraseIntent, speech.MakeUnableIntent
	gc := s.State.Ground
	ifr := ac.FlightRules == av.FlightRulesIFR
	ga.said.heard = true

	name, arg, _ := strings.Cut(command, "/")
	number := func(prefix string) (int, bool) {
		n, ok := strings.CutPrefix(command, prefix)
		if !ok || n == "" {
			return 0, false
		}
		v, err := strconv.Atoi(n)
		return v, err == nil
	}
	frequency := func() (av.Frequency, error) {
		khz, err := strconv.Atoi(arg)
		if err != nil || khz < 118000 || khz > 137000 {
			return 0, ErrInvalidCommandSyntax
		}
		return av.Frequency(khz), nil
	}

	switch name {
	case "CLR":
		if !ifr {
			return unable("[we're VFR|we're going VFR, no clearance needed]"), nil
		}
		if arg == "?" {
			ga.said.clearance = true
			return phrase("[say again the clearance limit|cleared to where]"), nil
		}
		limit := av.ICAOAirportCode(arg)
		if limit != ac.ArrivalAirport {
			ga.said.clearance = true
			return unable("[confirm {airport}?|we filed to {airport}, confirm?] [we're going to|our destination is] {airport}",
				limit, ac.ArrivalAirport), nil
		}
		s.hearClearance(ga, clearanceLimit)
		ga.Clearance.Limit = limit
		return phrase("cleared to {airport}", limit), nil

	case "RTE":
		if !ifr {
			return nil, nil
		}
		s.hearClearance(ga, clearanceRoute)
		return phrase("as filed"), nil

	case "DF":
		if !ifr {
			return nil, nil
		}
		f, err := frequency()
		if err != nil {
			return nil, err
		}
		if s.misread(ga, clearanceFrequency) {
			f += util.Select(s.Rand.Intn(2) == 0, av.Frequency(200), av.Frequency(1000))
		}
		s.hearClearance(ga, clearanceFrequency)
		ga.Clearance.Frequency = f
		return phrase("[departure |departure on |]{freq}", f), nil

	case "RBC":
		if ga.Clearance.Misread != "" {
			s.groundFault(ga, "Readback error missed", fmt.Sprintf("The pilot read the %s back wrong and was told that the readback was correct.",
				ga.Clearance.Misread), "7110.65 2-4-3")
			ga.Clearance.Missed, ga.Clearance.Misread = ga.Clearance.Misread, ""
		}
		ga.Clearance.Confirmed = true
		ga.said.clearance = false
		return nil, nil

	case "NEG":
		return nil, nil

	case "RTC":
		ga.Reminded = max(ga.Reminded, 1)
		return phrase("[ready to copy|go ahead, ready to copy|ready]"), nil

	case "RVSM":
		if fp := s.aircraftFlightPlan(ac); fp != nil && !rvsmCapable(fp.EquipmentSuffix) {
			return phrase("[negative RVSM|negative, we're not RVSM capable]"), nil
		}
		return phrase("[affirmative, RVSM capable|affirm, we're RVSM]"), nil

	case "RW":
		return nil, ErrInvalidCommandSyntax

	case "TX":
		if arg == "" {
			return nil, ErrInvalidCommandSyntax
		}
		ga.said.taxi = true
		ga.Taxi.Ways = strings.Split(arg, ",")
		return nil, nil

	case "PARK":
		ga.said.taxi = true
		ga.Taxi.ToParking = true
		if arg != "" {
			if _, ok := gc.Map.Spot(arg); !ok {
				return unable("[say again the parking spot|where would you like us to park]"), nil
			}
			ga.Spot = arg
		}
		return nil, nil

	case "HS":
		if arg == "" {
			return nil, ErrInvalidCommandSyntax
		}
		ga.said.holdShort = append(ga.said.holdShort, arg)
		return nil, nil

	case "TL", "TR":
		return s.progressiveTaxi(ga, name == "TR", arg), nil

	case "TA":
		return s.turnAround(ga), nil

	case "HP":
		ga.Taxi.Holding = true
		return phrase("[holding position|hold position]"), nil

	case "CT":
		s.continueTaxi(ga)
		return phrase("[continuing|continue taxi]"), nil

	case "GW", "FOL":
		other, ok := s.GroundAircraft[av.ADSBCallsign(arg)]
		if !ok || other == ga {
			return unable("[say again the traffic|we don't see that traffic]"), nil
		}
		cs := speech.CallsignArg{Callsign: other.ADSBCallsign, AlwaysFullCallsign: true}
		s.giveWay(ga, other, name == "FOL")
		if name == "FOL" {
			return phrase("[follow|we'll follow] {callsign}", cs), nil
		}
		return phrase("[give way to|giving way to] {callsign}", cs), nil

	case "PB":
		return phrase("[push and start approved|pushing back]"), nil

	case "TO":
		f := s.State.Controllers[gc.Tower].Frequency
		if arg != "" {
			var err error
			if f, err = frequency(); err != nil {
				return nil, err
			}
		}
		if !closeFrequency(f, s.State.Controllers[gc.Tower].Frequency) {
			s.groundFault(ga, "Wrong tower frequency", fmt.Sprintf("Given %s, and tower is on %s.", f,
				s.State.Controllers[gc.Tower].Frequency), "HXD SOP; 7110.65 2-1-17")
			return unable("[{freq}? we've got|confirm {freq}? we show tower on] {freq}", f,
				s.State.Controllers[gc.Tower].Frequency), nil
		}
		if !ga.Taxi.Started || ga.Arrival {
			return unable("[we haven't taxied yet|we're still parked, we need taxi first]"), nil
		}
		s.groundAnswered(ga)
		s.checkFlightFollowing(ga)
		ga.Taxi.SwitchToTower = s.State.SimTime.Add(s.Rand.DurationRange(3*time.Second, 7*time.Second))
		return phrase("[over to tower, good day|tower {freq}, good day|tower {freq}]", f), nil

	case "FF":
		f, err := frequency()
		if err != nil {
			return nil, err
		}
		ga.FlightFollowing = f
		return phrase("[{freq} for flight following|{freq} once airborne|we'll contact them on {freq}]", f), nil

	case "ATIS":
		return phrase("[we have information {ch}|we've got {ch}]", arg), nil

	case "GA":
		if ga.Call == GroundCallNone {
			return phrase("[nothing from us|no request]"), nil
		}
		s.enqueueGroundCall(ga, ga.Call, 0)
		ga.Reminded = 0
		return nil, nil

	case "STBY":
		ga.Reminded = max(ga.Reminded, 1)
		ga.NextReminder = s.State.SimTime.Add(2 * groundReminderDelay)
		return phrase("[standing by|roger, standing by]"), nil

	case "POS":
		if way := ga.Taxi.way(gc.Map); ga.Taxi.Started && way != "" {
			return phrase("[on|we're on] {twys}", way), nil
		}
		return phrase(s.parkingPlace(ga)), nil

	case "SAYAGAIN":
		return phrase("[say again the " + strings.ToLower(arg) + "|you broke up, say again the " + strings.ToLower(arg) + "]"), nil
	}

	if n, ok := number("M"); ok {
		if !ifr {
			return nil, nil
		}
		alt := 100 * n
		if s.misread(ga, clearanceAltitude) {
			alt += 1000
		}
		s.hearClearance(ga, clearanceAltitude)
		ga.Clearance.Altitude = alt
		return phrase("[maintain |]{alt}", float32(alt)), nil
	}
	if n, ok := number("E"); ok || command == "E" {
		if !ifr {
			return nil, nil
		}
		alt := 100 * n
		if command == "E" { // "your filed altitude"
			alt = s.filedAltitude(ac)
		}
		s.hearClearance(ga, clearanceExpect)
		ga.Clearance.Expect = alt
		return phrase("[expect|expecting] {alt} [ten minutes after|in ten]", float32(alt)), nil
	}
	if n, ok := number("AM"); ok {
		if fp := s.aircraftFlightPlan(ac); fp != nil && n*100 >= highestNonRVSM+100 && !rvsmCapable(fp.EquipmentSuffix) {
			return phrase("[we're not RVSM capable, how about flight level 280|negative RVSM, we'd need to stay below flight level 290]"), nil
		}
		return phrase("[{alt} works|{alt} is fine|yeah, we'll take {alt}]", float32(100*n)), nil
	}
	if code, ok := strings.CutPrefix(command, "SQ"); ok {
		if len(code) != 4 {
			return nil, ErrInvalidCommandSyntax
		}
		if ifr && s.misread(ga, clearanceSquawk) {
			code = swapDigits(code)
		}
		sq, err := av.ParseSquawk(code)
		if err != nil {
			return nil, err
		}
		s.hearClearance(ga, clearanceSquawk)
		ga.Clearance.Squawk = sq
		s.enqueueTransponderChange(ac.ADSBCallsign, sq, av.TransponderModeStandby, 0)
		return phrase("[squawk |]{beacon}", sq), nil
	}
	if rwy, ok := strings.CutPrefix(command, "RW"); ok {
		rwy = strings.ToUpper(rwy)
		if _, ok := gc.Map.Runway(rwy); !ok {
			return unable("[say again the runway|which runway was that]"), nil
		}
		ga.said.taxi = true
		ga.Taxi.ToParking = false
		ga.Taxi.Runway = av.RunwayID(rwy)
		return nil, nil
	}
	if rwy, ok := strings.CutPrefix(command, "X"); ok {
		if _, ok := gc.Map.Runway(rwy); !ok {
			return unable("[say again the runway to cross|which runway are we crossing]"), nil
		}
		ga.said.cross = append(ga.said.cross, rwy)
		return nil, nil
	}
	return nil, ErrInvalidCommandSyntax
}

// finishGroundTransmission is called once the commands of a transmission have
// run. It returns what the pilot reads back of its taxi instructions, which
// only make sense together.
func (s *Sim) finishGroundTransmission(callsign av.ADSBCallsign, transcript string) []speech.CommandIntent {
	ga, ok := s.GroundAircraft[callsign]
	if !ok || !ga.said.heard {
		return nil
	}
	ac := s.Aircraft[callsign]
	if transcript != "" {
		s.GroundRecord.Transmissions = append(s.GroundRecord.Transmissions, GroundTransmission{
			Time: s.State.SimTime, Callsign: callsign, Text: transcript})
	}

	var intents []speech.CommandIntent
	if ga.said.taxi || len(ga.said.holdShort) > 0 || len(ga.said.cross) > 0 {
		intents = append(intents, s.taxiInstructions(ac, ga)...)
	}
	if ga.said.clearance {
		if ga.Clearance.complete() {
			if ga.Request == GroundRequestClearance {
				s.groundAnswered(ga)
			}
			ga.Call, ga.NextReminder = GroundCallNone, Time{}
			s.dropPendingContacts(callsign, PendingTransmissionGround)
			// The pilot gets the aircraft ready before calling to taxi.
			ga.RequestTime = s.State.SimTime.Add(s.Rand.DurationRange(time.Minute, 150*time.Second))
		} else {
			// Anything still missing may come in the next transmission.
			s.enqueueGroundCall(ga, GroundCallQuestion, 12*time.Second)
		}
	}
	return intents
}

// checkFlightFollowing notes if a VFR flight that wanted flight following goes
// to the tower without knowing who to call, or with the wrong frequency.
func (s *Sim) checkFlightFollowing(ga *GroundAircraft) {
	gc := s.State.Ground
	want := util.Select(ga.Southbound, gc.SouthFollowing, gc.NorthFollowing)
	if !ga.WantsFlightFollowing || len(want) == 0 {
		return
	}
	who := util.Select(ga.Southbound, "Southbound flights contact Savannah Approach on ", "Northbound flights contact Beaufort Approach on ") +
		want[0].String() + "."
	if ga.FlightFollowing == 0 {
		s.groundFault(ga, "Flight following not answered", who, "HXD SOP")
	} else if !slices.ContainsFunc(want, func(f av.Frequency) bool { return closeFrequency(f, ga.FlightFollowing) }) {
		s.groundFault(ga, "Wrong flight following frequency", fmt.Sprintf("Given %s. %s", ga.FlightFollowing, who), "HXD SOP")
	}
}

// filedAltitude returns the cruise altitude of the aircraft's flight plan.
func (s *Sim) filedAltitude(ac *Aircraft) int {
	if fp := s.aircraftFlightPlan(ac); fp != nil {
		return fp.RequestedAltitude
	}
	return 0
}
