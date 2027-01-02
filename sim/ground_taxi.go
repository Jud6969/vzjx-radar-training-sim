// sim/ground_taxi.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package sim

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	av "github.com/mmp/vice/aviation"
	"github.com/mmp/vice/ground"
	"github.com/mmp/vice/math"
	"github.com/mmp/vice/speech"
	"github.com/mmp/vice/util"
)

// GroundTaxi is where an aircraft is taxiing.
type GroundTaxi struct {
	Started bool
	// Path is the nodes that the aircraft passes; it is Along feet past the
	// first one.
	Path  []int
	Along float32

	// What the controller has said so far.
	Ways      []string
	Runway    av.RunwayID
	ToParking bool
	HoldShort []string // taxiways to hold short of
	Cross     []string // names of the runways that may be crossed
	Holding   bool     // "hold position"

	// GiveWay is the aircraft to wait for, until they are out of the way or, if
	// Follow is set, until they are ahead.
	GiveWay      []av.ADSBCallsign
	Follow       bool
	GiveWayUntil Time

	HoldingShort string          // the runway that it is at the hold line of
	BlockedBy    av.ADSBCallsign // the aircraft that it is nose to nose with
	BlockedSince Time

	SwitchToTower   Time // zero if it hasn't been told to
	WithTower       bool
	ClearedTakeoff  bool
	AtHoldLineSince Time
	Departing       *DepartureAircraft

	ExitWay   string  // where it left the runway after landing
	StopAfter float32 // for arrivals: how far past the runway they stop, if nonzero
	ParkedAt  Time
}

// way returns the taxiway that the aircraft is on, if any.
func (t *GroundTaxi) way(m *ground.Airport) string {
	if len(t.Path) >= 2 {
		if e, ok := m.EdgeBetween(t.Path[0], t.Path[1]); ok && !e.Runway {
			return e.Way
		}
	}
	return ""
}

const (
	taxiSpeed     = 28 // feet per second
	rampSpeed     = 14
	taxiAccel     = 3
	landingDecel  = 6
	exitSpeed     = 30
	touchdownZone = 1000

	// Aircraft stay this far from the path of others, and from others on
	// their own path.
	taxiwayClearance = 80
	rampClearance    = 45
	// How far ahead pilots look for traffic.
	trafficLookahead = 400

	finalLength     = 3 * 6076
	arrivalInterval = 80 * time.Second // a takeoff needs this much before an arrival
	parkedTime      = 3 * time.Minute
)

///////////////////////////////////////////////////////////////////////////
// Instructions

// taxiInstructions acts on the taxi instructions of a transmission and returns
// the pilot's answer.
func (s *Sim) taxiInstructions(ac *Aircraft, ga *GroundAircraft) []speech.CommandIntent {
	phrase, unable := speech.MakePhraseIntent, speech.MakeUnableIntent
	m, t := s.State.Ground.Map, &ga.Taxi
	one := func(i speech.CommandIntent) []speech.CommandIntent { return []speech.CommandIntent{i} }

	for _, name := range slices.Concat(t.Ways, ga.said.holdShort) {
		if _, runway := m.Runway(name); !runway && !m.HasWay(name) {
			t.Ways = nil
			return one(unable("[we don't see a taxiway {twys}, say again|say again, taxiway {twys}?]", name))
		}
	}

	var intents []speech.CommandIntent
	if ga.said.taxi {
		if ga.Arrival {
			t.ToParking = true
		}
		if !ga.Arrival && ac.FlightRules == av.FlightRulesIFR && !ga.Clearance.complete() {
			return one(unable("[we still need our IFR clearance|we don't have our clearance yet]"))
		}
		var done func(int) bool
		if t.ToParking {
			spot, _ := m.Spot(ga.Spot)
			done = func(n int) bool { return n == spot.Node }
		} else {
			if t.Runway == "" {
				return one(phrase("[which runway|say the runway]?"))
			}
			if t.Runway != ga.Runway {
				wrong := t.Runway
				t.Runway = ""
				s.groundFault(ga, "Wrong runway", fmt.Sprintf("Taxied to runway %s; runway %s is in use.", wrong, ga.Runway),
					"7110.65 3-7-2")
				return one(unable("[confirm runway {rwy}? the ATIS has runway {rwy}|runway {rwy}? we have {rwy} in use]",
					string(wrong), string(ga.Runway)))
			}
			end, _ := m.RunwayEnd(t.Runway)
			done = func(n int) bool { return n == end.Node }
			if len(t.Ways) == 0 {
				return one(phrase("runway {rwy}, [say our taxi route|which way would you like us to taxi]?", string(t.Runway)))
			}
		}

		ways := t.Ways
		if !s.route(ga, ways, done) {
			t.Ways = nil
			s.groundFault(ga, "Taxi route that doesn't work", "The pilot can't get there via "+strings.Join(ways, ", ")+".", "")
			if t.ToParking {
				return one(unable("[unable, that doesn't get us to parking, say again the route|say again the route to parking]"))
			}
			return one(unable("[unable, {twys} doesn't get us to runway {rwy}|unable {twys} to runway {rwy}, say again the route]",
				util.Select(len(ways) > 0, strings.Join(ways, ","), "A"), string(t.Runway)))
		}
		if !t.Started && !ga.Arrival {
			s.checkClearance(ac, ga)
		}
		t.Started = true
		t.Holding, t.HoldShort = false, nil
		if !ga.said.giveWay {
			t.GiveWay = nil
		}
		t.BlockedBy = ""
		t.StopAfter = 0
		s.groundAnswered(ga)

		if t.ToParking {
			if len(ways) > 0 {
				intents = append(intents, phrase("[taxi to parking|to parking] via {twys}", strings.Join(ways, ",")))
			} else {
				intents = append(intents, phrase("[taxi to parking|taxiing to parking]"))
			}
		} else {
			intents = append(intents, phrase("runway {rwy}, [taxi |]via {twys}", string(t.Runway), strings.Join(ways, ",")))
		}
	}

	for _, name := range ga.said.holdShort {
		if _, ok := m.Runway(name); ok {
			// They hold short of all runways anyway.
			t.Cross = slices.DeleteFunc(t.Cross, func(n string) bool { r, _ := m.Runway(name); return r.Name == n })
			intents = append(intents, phrase("[hold short|holding short] [of |]runway {rwy}", name))
		} else {
			if !slices.Contains(t.HoldShort, name) {
				t.HoldShort = append(t.HoldShort, name)
			}
			intents = append(intents, phrase("[hold short|holding short] of {twys}", name))
		}
	}
	for _, name := range ga.said.cross {
		rwy, _ := m.Runway(name)
		t.Cross = append(t.Cross, rwy.Name)
		if ga.Call == GroundCallHoldingShort {
			s.groundAnswered(ga)
		}
		t.HoldingShort = ""
		intents = append(intents, phrase("cross[ing|] runway {rwy}", name))
	}
	return intents
}

// route gives the aircraft the path via the taxiways to the place for which
// done is true, from where it is. It reports whether there is one.
func (s *Sim) route(ga *GroundAircraft, ways []string, done func(int) bool) bool {
	m, t := s.State.Ground.Map, &ga.Taxi
	find := func(from int) ([]int, bool) {
		if len(ways) == 0 {
			return m.PathOffRunways(from, done)
		}
		if path, ok := m.TaxiRoute(from, ways, done); ok {
			return path, true
		}
		if w := t.way(m); w != "" && w != ways[0] {
			// The taxiway that they are on already went without saying.
			return m.TaxiRoute(from, slices.Concat([]string{w}, ways), done)
		}
		return nil, false
	}

	if len(t.Path) < 2 {
		at := m.NearestNode(ga.Location)
		if spot, ok := m.Spot(ga.Spot); ok && !t.Started && !ga.Arrival {
			at = spot.Node
		}
		path, ok := find(at)
		if ok {
			t.Path, t.Along = path, 0
		}
		return ok
	}

	behind, ahead := t.Path[0], t.Path[1]
	e, _ := m.EdgeBetween(behind, ahead)
	blocked := func(path []int) bool {
		other, ok := s.GroundAircraft[t.BlockedBy]
		return ok && distanceToPath(m, path, other.Location) < taxiwayClearance/2
	}
	var best []int
	along, bestLength := float32(0), float32(0)
	if path, ok := find(ahead); ok && !(len(path) > 1 && path[1] == behind) {
		if path = slices.Concat([]int{behind}, path); !blocked(path) {
			best, along, bestLength = path, t.Along, pathLength(m, path)-t.Along
		}
	}
	// Turning around is only for when there is a good reason to, and not for
	// going back onto the runway.
	if path, ok := find(behind); ok && !(len(path) > 1 && path[1] == ahead) && !m.OnRunway(behind) {
		path = slices.Concat([]int{ahead}, path)
		if l := pathLength(m, path) - (e.Length - t.Along) + 500; !blocked(path) && (best == nil || l < bestLength) {
			best, along = path, e.Length-t.Along
		}
	}
	if best == nil {
		return false
	}
	t.Path, t.Along = best, along
	return true
}

// progressiveTaxi has the aircraft turn at the next junction and follow the
// taxiway from there. It returns the pilot's answer.
func (s *Sim) progressiveTaxi(ga *GroundAircraft, right bool, way string) speech.CommandIntent {
	m, t := s.State.Ground.Map, &ga.Taxi
	path, along := t.Path, t.Along
	if len(path) < 2 {
		at := m.NearestNode(ga.Location)
		if spot, ok := m.Spot(ga.Spot); ok && !t.Started && !ga.Arrival {
			at = spot.Node
		}
		if len(m.Nodes[at].Edges) != 1 {
			return speech.MakeUnableIntent("[say again the turn|which way would you like us to go]")
		}
		path, along = []int{at, m.Edges[m.Nodes[at].Edges[0]].Other(at)}, 0
	} else {
		path = slices.Clone(path[:2])
	}
	extend := func(way string, n int) {
		path = append(path, n)
		for {
			last, prev := path[len(path)-1], path[len(path)-2]
			if m.OnRunway(last) {
				return
			}
			next := -1
			for _, i := range m.Nodes[last].Edges {
				if e := m.Edges[i]; e.Way == way && !e.Runway && e.Other(last) != prev && !slices.Contains(path, e.Other(last)) {
					next = e.Other(last)
				}
			}
			if next == -1 {
				return
			}
			path = append(path, next)
		}
	}
	for range len(m.Nodes) {
		last, prev := path[len(path)-1], path[len(path)-2]
		in := math.VectorHeading(math.Sub2f(m.Nodes[last].Location, m.Nodes[prev].Location))
		best, bestTurn, straight := -1, float32(0), -1
		for _, i := range m.Nodes[last].Edges {
			e := m.Edges[i]
			n := e.Other(last)
			if n == prev || e.Runway {
				continue
			}
			out := math.VectorHeading(math.Sub2f(m.Nodes[n].Location, m.Nodes[last].Location))
			turn := math.HeadingSignedTurn(in, out)
			if !right {
				turn = -turn
			}
			if turn > 30 && (way == "" || e.Way == way) && e.Way != "" && turn > bestTurn {
				best, bestTurn = i, turn
			}
			if math.Abs(turn) <= 30 {
				straight = n
			}
		}
		if best != -1 {
			e := m.Edges[best]
			extend(e.Way, e.Other(last))
			if t.Path, t.Along = path, along; !t.Started && !ga.Arrival {
				s.checkClearance(s.Aircraft[ga.ADSBCallsign], ga)
			}
			t.Started, t.Holding, t.StopAfter = true, false, 0
			s.groundAnswered(ga)
			return speech.MakePhraseIntent("["+util.Select(right, "right", "left")+" turn|turning "+
				util.Select(right, "right", "left")+"] on {twys}", e.Way)
		}
		if straight == -1 || slices.Contains(path, straight) {
			break
		}
		path = append(path, straight)
	}
	return speech.MakeUnableIntent("[we don't see that turn|there's no turn there, say again]")
}

// turnAround has the aircraft turn back the way it came. It returns the
// pilot's answer.
func (s *Sim) turnAround(ga *GroundAircraft) speech.CommandIntent {
	m, t := s.State.Ground.Map, &ga.Taxi
	if len(t.Path) < 2 || t.WithTower || m.OnRunway(t.Path[0]) && m.OnRunway(t.Path[1]) {
		return speech.MakeUnableIntent("[unable to turn around here|unable]")
	}
	e, _ := m.EdgeBetween(t.Path[0], t.Path[1])
	path := []int{t.Path[1], t.Path[0]}
	for {
		last, next := path[len(path)-1], -1
		if m.OnRunway(last) {
			break
		}
		for _, i := range m.Nodes[last].Edges {
			if f := m.Edges[i]; f.Way == e.Way && !f.Runway && !slices.Contains(path, f.Other(last)) {
				next = f.Other(last)
			}
		}
		if next == -1 {
			break
		}
		path = append(path, next)
	}
	t.Path, t.Along = path, e.Length-t.Along
	t.Holding, t.GiveWay, t.HoldShort, t.HoldingShort = false, nil, nil, ""
	s.groundAnswered(ga)
	return speech.MakePhraseIntent("[making a one eighty|turning around]")
}

// continueTaxi ends a hold that isn't for a runway.
func (s *Sim) continueTaxi(ga *GroundAircraft) {
	ga.Taxi.Holding = false
	ga.Taxi.GiveWay = nil
	ga.Taxi.HoldShort = nil
}

func (s *Sim) giveWay(ga, other *GroundAircraft, follow bool) {
	if !ga.said.giveWay {
		ga.Taxi.GiveWay = nil
	}
	ga.said.giveWay = true
	ga.Taxi.GiveWay, ga.Taxi.Follow = append(ga.Taxi.GiveWay, other.ADSBCallsign), follow
	ga.Taxi.GiveWayUntil = s.State.SimTime.Add(6 * time.Minute)
}

///////////////////////////////////////////////////////////////////////////
// Movement

func pathLength(m *ground.Airport, path []int) float32 {
	var l float32
	for i := range len(path) - 1 {
		l += math.Distance2f(m.Nodes[path[i]].Location, m.Nodes[path[i+1]].Location)
	}
	return l
}

func distanceToPath(m *ground.Airport, path []int, p ground.Point) float32 {
	best := float32(1e9)
	for i := range len(path) - 1 {
		best = min(best, math.PointSegmentDistance(p, m.Nodes[path[i]].Location, m.Nodes[path[i+1]].Location))
	}
	return best
}

// ahead returns the point the distance ahead on the aircraft's path; ok is
// false past its end.
func (t *GroundTaxi) ahead(m *ground.Airport, d float32) (p ground.Point, way string, ok bool) {
	d += t.Along
	for i := range len(t.Path) - 1 {
		a, b := m.Nodes[t.Path[i]].Location, m.Nodes[t.Path[i+1]].Location
		if l := math.Distance2f(a, b); d <= l && l > 0 {
			e, _ := m.EdgeBetween(t.Path[i], t.Path[i+1])
			return math.Lerp2f(d/l, a, b), e.Way, true
		} else {
			d -= l
		}
	}
	return
}

// onGround reports whether the aircraft is one that others have to keep clear
// of: parked ones are out of the way.
func (ga *GroundAircraft) onGround() bool {
	return ga.Altitude < 20 && (ga.Taxi.Started || ga.Arrival) && ga.Taxi.ParkedAt.IsZero()
}

// trafficAhead returns the nearest aircraft in the way and how far this one
// can go before it has to stop for it.
func (s *Sim) trafficAhead(ga *GroundAircraft) (*GroundAircraft, float32) {
	m := s.State.Ground.Map
	for d := float32(20); d <= trafficLookahead; d += 20 {
		p, way, ok := ga.Taxi.ahead(m, d)
		if !ok {
			break
		}
		clearance := util.Select(way == "", float32(rampClearance), float32(taxiwayClearance))
		for _, other := range util.SortedMap(s.GroundAircraft) {
			if other == ga || !other.onGround() {
				continue
			}
			to := math.Distance2f(p, other.Location)
			if to < clearance && to < math.Distance2f(ga.Location, other.Location) {
				return other, max(0, d-clearance)
			}
		}
	}
	return nil, 0
}

// noseToNose reports whether each of the aircraft is on the other's path.
func (s *Sim) noseToNose(a, b *GroundAircraft) bool {
	on := func(a, b *GroundAircraft) bool {
		for d := float32(0); d <= trafficLookahead; d += 20 {
			if p, _, ok := a.Taxi.ahead(s.State.Ground.Map, d); !ok {
				return false
			} else if math.Distance2f(p, b.Location) < 30 {
				return true
			}
		}
		return false
	}
	return on(a, b) && on(b, a)
}

// stopDistance returns how far the aircraft may go before it has to stop, and
// the runway that it holds short of there, if that is why.
func (s *Sim) stopDistance(ga *GroundAircraft) (stop float32, holdShort string) {
	m, t := s.State.Ground.Map, &ga.Taxi
	d := -t.Along
	for i := range len(t.Path) - 1 {
		a, b := t.Path[i], t.Path[i+1]
		e, _ := m.EdgeBetween(a, b)
		at := max(0, d+e.Length-m.HoldShortDistance(a, b))
		if name := m.RunwayAt(b); name != "" && !e.Runway && m.RunwayAt(a) != name &&
			!t.ClearedTakeoff && !slices.Contains(t.Cross, name) {
			id := string(ga.Runway)
			for _, rwy := range m.Runways {
				if rwy.Name == name && string(rwy.Ends[0].Id) != id && string(rwy.Ends[1].Id) != id {
					id = string(rwy.Ends[0].Id)
				}
			}
			return at, id
		}
		for _, way := range t.HoldShort {
			if e.Way != way && slices.ContainsFunc(m.Nodes[b].Edges, func(i int) bool { return m.Edges[i].Way == way }) {
				return at, ""
			}
		}
		if t.StopAfter > 0 && m.OnRunway(a) && !e.Runway {
			return max(0, d+min(t.StopAfter, e.Length*0.9)), ""
		}
		d += e.Length
	}
	return max(0, d), ""
}

// stillGivingWay reports whether the aircraft that this one waits for isn't
// out of the way yet.
func (s *Sim) stillGivingWay(ga *GroundAircraft, callsign av.ADSBCallsign) bool {
	m, t := s.State.Ground.Map, &ga.Taxi
	other, ok := s.GroundAircraft[callsign]
	if !ok || !other.Taxi.ParkedAt.IsZero() || other.Taxi.ClearedTakeoff || s.State.SimTime.After(t.GiveWayUntil) {
		return false
	}
	if t.Follow {
		for d := float32(20); ; d += 20 {
			if p, _, ok := t.ahead(m, d); !ok {
				return true
			} else if math.Distance2f(p, other.Location) < 50 {
				return false // it is ahead
			}
		}
	}
	if !other.onGround() || len(other.Taxi.Path) < 2 {
		return false
	}
	for mine := float32(0); mine <= 800; mine += 40 {
		p, _, ok := t.ahead(m, mine)
		if !ok {
			break
		}
		for d := float32(0); d <= 1500; d += 40 {
			if q, _, ok := other.Taxi.ahead(m, d); !ok {
				break
			} else if math.Distance2f(p, q) < taxiwayClearance+20 {
				return true
			}
		}
	}
	return false
}

// moveGroundAircraft advances the aircraft by a second.
func (s *Sim) moveGroundAircraft(ac *Aircraft, ga *GroundAircraft) {
	m, t, now := s.State.Ground.Map, &ga.Taxi, s.State.SimTime

	if !t.SwitchToTower.IsZero() && !t.WithTower && now.After(t.SwitchToTower) {
		t.WithTower = true
		ac.ControllerFrequency = ControlPosition(s.State.Ground.Tower)
	}
	if !ga.Arrival && !ac.WaitingForLaunch {
		// It is taking off, which is up to its flight.
		ga.Location = m.FromLatLong(ac.Position())
		ga.Heading = math.MagneticToTrue(ac.Heading(), ac.MagneticVariation())
		ga.Altitude = ac.Altitude() - ac.Nav.FlightState.DepartureAirportElevation
		ga.Speed = ac.GS() * 6076.12 / 3600
		if ga.Altitude > 1500 {
			delete(s.GroundAircraft, ga.ADSBCallsign)
		}
		return
	}
	if ga.Altitude > 0 || len(t.Path) < 2 || !t.ParkedAt.IsZero() {
		if !t.ParkedAt.IsZero() && now.Sub(t.ParkedAt) > parkedTime {
			s.deleteAircraft(ac, DeletePrespawn)
		}
		return
	}

	stop, holdShort := s.stopDistance(ga)
	t.GiveWay = slices.DeleteFunc(t.GiveWay, func(callsign av.ADSBCallsign) bool { return !s.stillGivingWay(ga, callsign) })
	if t.Holding || len(t.GiveWay) > 0 {
		stop, holdShort = 0, ""
	}

	onRunway := m.OnRunway(t.Path[0]) && m.OnRunway(t.Path[1])
	blockedBy := av.ADSBCallsign("")
	if other, d := s.trafficAhead(ga); other != nil && !onRunway {
		nose := s.noseToNose(ga, other)
		theirs, _ := s.trafficAhead(other)
		// Of two that converge, one goes first.
		if goFirst := !nose && theirs == ga && ga.ADSBCallsign < other.ADSBCallsign; !goFirst && d < stop {
			stop, holdShort = d, ""
		}
		if nose && ga.Speed < 1 && other.Speed < 1 {
			blockedBy = other.ADSBCallsign
		}
	}
	if blockedBy != t.BlockedBy {
		t.BlockedBy, t.BlockedSince = blockedBy, now
		if ga.Call == GroundCallBlocked {
			s.groundAnswered(ga)
		}
	}
	if blockedBy != "" && ga.ADSBCallsign < blockedBy && ga.Call == GroundCallNone && !t.WithTower &&
		now.Sub(t.BlockedSince) > 15*time.Second {
		s.groundFault(ga, "Nose to nose", fmt.Sprintf("%s and %s were taxied toward each other.", ga.ADSBCallsign, blockedBy),
			"7110.65 3-7-2")
		ga.Reminded = 0
		s.enqueueGroundCall(ga, GroundCallBlocked, 0)
	}

	limit := float32(taxiSpeed)
	if onRunway && ga.Arrival {
		limit = ga.Speed + 1
	} else if t.way(m) == "" {
		limit = rampSpeed
	}
	decel := util.Select(onRunway, float32(landingDecel), float32(taxiAccel))
	if onRunway && ga.Arrival {
		// Slow down for the exit.
		d := -t.Along
		for i := range len(t.Path) - 1 {
			if e, _ := m.EdgeBetween(t.Path[i], t.Path[i+1]); !e.Runway {
				break
			} else {
				d += e.Length
			}
		}
		limit = min(limit, math.Sqrt(exitSpeed*exitSpeed+2*landingDecel*max(0, d)))
	}
	limit = min(limit, math.Sqrt(2*decel*stop))
	if ga.Speed < limit {
		ga.Speed = min(limit, ga.Speed+taxiAccel)
	} else {
		ga.Speed = max(limit, ga.Speed-2*decel)
	}
	if stop < 2 {
		ga.Speed = 0
	}
	s.advance(ga, min(ga.Speed, stop))

	if stopped := stop < 2; stopped && holdShort != "" {
		if t.HoldingShort != holdShort {
			t.HoldingShort, t.AtHoldLineSince = holdShort, now
			if t.SwitchToTower.IsZero() && ga.Call == GroundCallNone {
				ga.Reminded = 0
				s.enqueueGroundCall(ga, GroundCallHoldingShort, s.Rand.DurationRange(3*time.Second, 8*time.Second))
			}
		}
	} else if stopped && t.ToParking {
		if spot, ok := m.Spot(ga.Spot); ok && len(t.Path) > 0 && t.Path[len(t.Path)-1] == spot.Node &&
			math.Distance2f(spot.Location, ga.Location) < 100 {
			ga.Location, ga.Heading = spot.Location, spot.Heading
			if ga.Arrival {
				t.ParkedAt = now
			} else {
				// Back at the gate; they'll call again.
				ga.Taxi = GroundTaxi{}
				ga.RequestTime = now.Add(3 * time.Minute)
			}
		}
	} else if stopped && ga.Arrival && t.StopAfter > 0 && t.WithTower {
		// Off the runway.
		t.WithTower = false
		ac.ControllerFrequency = ControlPosition(s.State.Ground.Position)
		ga.Request, ga.RequestTime, ga.Reminded = GroundRequestParking, now, 0
		s.enqueueGroundCall(ga, GroundCallLanded, s.Rand.DurationRange(2*time.Second, 6*time.Second))
	}
}

// advance moves the aircraft along its path.
func (s *Sim) advance(ga *GroundAircraft, d float32) {
	m, t := s.State.Ground.Map, &ga.Taxi
	t.Along += d
	for len(t.Path) > 2 {
		e, _ := m.EdgeBetween(t.Path[0], t.Path[1])
		if t.Along < e.Length {
			break
		}
		t.Along -= e.Length
		from, at := m.RunwayAt(t.Path[0]), m.RunwayAt(t.Path[1])
		t.Path = t.Path[1:]
		if from == "" && at != "" && !t.ClearedTakeoff {
			s.checkIncursion(ga, at)
		}
		if next := m.RunwayAt(t.Path[1]); at != "" && next != at {
			t.Cross = slices.DeleteFunc(t.Cross, func(name string) bool { return name == at })
		}
	}
	a, b := m.Nodes[t.Path[0]].Location, m.Nodes[t.Path[1]].Location
	l := math.Distance2f(a, b)
	if l == 0 {
		return
	}
	t.Along = min(t.Along, l)
	ga.Location = math.Lerp2f(t.Along/l, a, b)
	if d > 0 {
		turnToward(ga, math.VectorHeading(math.Sub2f(b, a)))
	}
}

func turnToward(ga *GroundAircraft, hdg math.TrueHeading) {
	turn := math.HeadingSignedTurn(ga.Heading, hdg)
	ga.Heading = math.NormalizeHeading(ga.Heading + math.TrueHeading(math.Clamp(turn, -25, 25)))
}

///////////////////////////////////////////////////////////////////////////
// The computer's tower

// runwayUse says who is on or about to land on a runway.
func (s *Sim) runwayUse(name string, except *GroundAircraft) (occupied bool, arrival time.Duration) {
	m := s.State.Ground.Map
	arrival = time.Hour
	i := slices.IndexFunc(m.Runways, func(r ground.Runway) bool { return r.Name == name })
	rwy := m.Runways[i]
	a, b := rwy.Points[0], rwy.Points[len(rwy.Points)-1]
	for _, ga := range s.GroundAircraft {
		if ga == except {
			continue
		}
		if ga.Arrival && ga.Altitude > 0 {
			end, _ := m.RunwayEnd(ga.Runway)
			eta := time.Duration(math.Distance2f(ga.Location, m.Nodes[end.Node].Location)/max(1, ga.Speed)) * time.Second
			arrival = min(arrival, eta)
		} else if (ga.Arrival || ga.Taxi.Started) && ga.Altitude < 300 && math.PointSegmentDistance(ga.Location, a, b) < 140 {
			occupied = true
		}
	}
	return
}

// checkIncursion notes when an aircraft was told to cross a runway that was in
// use.
func (s *Sim) checkIncursion(ga *GroundAircraft, runway string) {
	if occupied, arrival := s.runwayUse(runway, ga); occupied || arrival < 45*time.Second {
		s.groundFault(ga, "Runway incursion", "It was told to cross runway "+runway+" while the runway was in use.", "7110.65 3-7-2")
	}
}

// updateTower lets aircraft take off and land.
func (s *Sim) updateTower() {
	gc, now := s.State.Ground, s.State.SimTime
	m := gc.Map

	// Takeoffs, in the order that they got to the runway.
	var next *GroundAircraft
	for _, ga := range util.SortedMap(s.GroundAircraft) {
		t := &ga.Taxi
		if ga.Arrival || !t.WithTower || s.Aircraft[ga.ADSBCallsign] == nil || !s.Aircraft[ga.ADSBCallsign].WaitingForLaunch {
			continue
		}
		if t.ClearedTakeoff {
			if next = nil; t.Departing != nil && len(t.Path) >= 2 {
				end, _ := m.RunwayEnd(ga.Runway)
				if stop, _ := s.stopDistance(ga); stop < 2 {
					if math.Abs(math.HeadingSignedTurn(ga.Heading, end.Heading)) > 2 {
						turnToward(ga, end.Heading)
					} else {
						s.takeOff(ga)
					}
				}
			}
			return
		}
		if t.HoldingShort == string(ga.Runway) && (next == nil || t.AtHoldLineSince.Before(next.Taxi.AtHoldLineSince)) {
			next = ga
		}
	}
	if next == nil || now.Sub(next.Taxi.AtHoldLineSince) < 5*time.Second {
		return
	}

	ac := s.Aircraft[next.ADSBCallsign]
	if next.Taxi.Departing == nil {
		d := makeDepartureAircraft(ac, now, 0)
		next.Taxi.Departing = &d
	}
	rwy, _ := m.Runway(string(next.Runway))
	depState := s.DepartureState[gc.Airport][next.Runway]
	if occupied, arrival := s.runwayUse(rwy.Name, next); occupied || arrival < arrivalInterval ||
		depState == nil || !s.runwayAvailable(depState, gc.Airport, next.Runway, ac.FlightRules) ||
		!s.departureSpaced(depState, *next.Taxi.Departing, gc.Airport, next.Runway) {
		return
	}
	next.Taxi.ClearedTakeoff = true
	next.Taxi.HoldingShort = ""
}

// takeOff hands the aircraft to its flight.
func (s *Sim) takeOff(ga *GroundAircraft) {
	ac := s.Aircraft[ga.ADSBCallsign]
	depState := s.DepartureState[s.State.Ground.Airport][ga.Runway]
	ac.ControllerFrequency = ControlPosition(s.State.Ground.Departure)
	if ac.FlightRules == av.FlightRulesVFR {
		ac.ControllerFrequency = ""
	}
	dep := *ga.Taxi.Departing
	dep.QueuedTime = s.State.SimTime
	if ac.FlightRules == av.FlightRulesIFR {
		depState.ReleasedIFR = append(depState.ReleasedIFR, dep)
	} else {
		depState.ReleasedVFR = append(depState.ReleasedVFR, dep)
	}
	s.GroundRecord.Departures++
	ga.Taxi.Departing = nil // once is enough
}

///////////////////////////////////////////////////////////////////////////
// Arrivals

// groundArrivalRate returns how many flights land in an hour, which goes with
// how many the user has chosen to depart.
func (s *Sim) groundArrivalRate() float32 {
	var rate float32
	for _, runways := range s.State.LaunchConfig.DepartureRates[s.State.Ground.Airport] {
		for _, r := range runways {
			rate += r
		}
	}
	return rate * s.State.LaunchConfig.DepartureRateScale * s.State.Ground.ArrivalShare
}

func (s *Sim) landGroundArrivals() {
	gc, now := s.State.Ground, s.State.SimTime
	if s.prespawn {
		return
	}
	if rate := s.groundArrivalRate(); rate <= 0 {
		s.NextGroundArrival = Time{}
	} else if s.NextGroundArrival.IsZero() {
		s.NextGroundArrival = now.Add(s.Rand.DurationRange(time.Minute, 4*time.Minute))
	} else if now.After(s.NextGroundArrival) && !util.SeqContainsFunc(maps.Values(s.GroundAircraft),
		func(ga *GroundAircraft) bool { return ga.Arrival && (ga.Altitude > 0 || ga.Taxi.WithTower) }) {
		s.addGroundArrival()
		mean := time.Duration(float32(time.Hour) / rate)
		s.NextGroundArrival = now.Add(s.Rand.DurationRange(mean/2, mean*3/2))
	}

	for callsign, ga := range util.SortedMap(s.GroundAircraft) {
		if !ga.Arrival || ga.Altitude <= 0 {
			continue
		}
		end, _ := gc.Map.RunwayEnd(ga.Runway)
		threshold := gc.Map.Nodes[end.Node].Location
		d := math.Distance2f(ga.Location, threshold) - ga.Speed
		if rwy, _ := gc.Map.Runway(string(ga.Runway)); d < 2500 {
			if occupied, _ := s.runwayUse(rwy.Name, ga); occupied {
				s.GroundRecord.GoArounds++
				s.deleteAircraft(s.Aircraft[callsign], DeletePrespawn)
				continue
			}
		}
		if d > 0 {
			ga.Location = math.Sub2f(threshold, math.Scale2f(math.HeadingVector(end.Heading), d))
			ga.Altitude = max(1, (d+touchdownZone)*0.0524)
			continue
		}
		ga.Altitude = 0
		ga.Location = threshold
		s.chooseExit(ga, end)
	}
}

// chooseExit gives an aircraft that has landed the path to where it leaves the
// runway.
func (s *Sim) chooseExit(ga *GroundAircraft, end ground.RunwayEnd) {
	m, t := s.State.Ground.Map, &ga.Taxi
	nodes := m.RunwayNodes(end.Node)
	spot, _ := m.Spot(ga.Spot)
	needed := touchdownZone + (ga.Speed*ga.Speed-exitSpeed*exitSpeed)/(2*landingDecel)

	var d float32
	for i, n := range nodes {
		if i > 0 {
			d += math.Distance2f(m.Nodes[nodes[i-1]].Location, m.Nodes[n].Location)
		}
		for _, ei := range m.Nodes[n].Edges {
			e := m.Edges[ei]
			if e.Runway || e.Way == "" || i == 0 {
				continue
			}
			to := e.Other(n)
			if _, ok := m.PathOffRunways(to, func(n int) bool { return n == spot.Node }); !ok {
				continue
			}
			inUse := false
			for _, other := range s.GroundAircraft {
				inUse = inUse || other != ga && other.onGround() &&
					math.PointSegmentDistance(other.Location, m.Nodes[n].Location, m.Nodes[to].Location) < taxiwayClearance
			}
			// The last one will do if there is nothing better.
			if t.ExitWay == "" || d < needed || !inUse {
				t.Path, t.ExitWay = append(slices.Clone(nodes[:i+1]), to), e.Way
				t.StopAfter = m.HoldShortDistance(to, n) + 50
			}
			if d >= needed && !inUse {
				return
			}
		}
	}
}

// addGroundArrival has a flight to the airport show up on final.
func (s *Sim) addGroundArrival() {
	gc := s.State.Ground
	deps := s.State.Airports[gc.Airport].Departures
	if len(deps) == 0 {
		return
	}
	dep := deps[s.Rand.Intn(len(deps))]
	airline := dep.Airlines[s.Rand.Intn(len(dep.Airlines))].AirlineSpecifier
	ac := s.sampleAircraft(airline, dep.Destination, gc.Airport, s.currentCallsigns(), s.lg)
	if ac == nil {
		return
	}
	spots := s.freeParkingSpots(string(ac.ADSBCallsign))
	var runway av.RunwayID
	for _, rwy := range util.SortedMapKeys(s.DepartureState[gc.Airport]) {
		runway = rwy
	}
	end, ok := gc.Map.RunwayEnd(runway)
	if !ok || len(spots) < 2 { // leave one for a departure
		return
	}
	spot := spots[s.Rand.Intn(len(spots))]

	ac.FlightRules = util.Select(airline.Fleet == "lightGA" && s.Rand.Intn(2) == 0, av.FlightRulesVFR, av.FlightRulesIFR)
	ac.WaitingForLaunch = true // it isn't up to the flying code
	ac.ControllerFrequency = ControlPosition(gc.Tower)
	if ac.FlightRules == av.FlightRulesIFR {
		fp := s.initFlightPlan(ac, av.FlightTypeArrival)
		fp.EquipmentSuffix = equipmentSuffix(ac.AircraftType)
		if _, err := s.STARSComputer.CreateFlightPlan(fp); err != nil {
			s.lg.Warnf("%s: %v", ac.ADSBCallsign, err)
		}
	}
	s.addAircraft(*ac)

	dir := math.HeadingVector(end.Heading)
	s.GroundAircraft[ac.ADSBCallsign] = &GroundAircraft{
		ADSBCallsign: ac.ADSBCallsign,
		Spot:         spot.Name,
		Runway:       runway,
		Arrival:      true,
		Location:     math.Sub2f(gc.Map.Nodes[end.Node].Location, math.Scale2f(dir, finalLength)),
		Heading:      end.Heading,
		Altitude:     finalLength * 0.0524,
		Speed:        approachSpeed(ac.AircraftType),
		Taxi:         GroundTaxi{WithTower: true},
	}
	s.GroundRecord.Arrivals++
}
