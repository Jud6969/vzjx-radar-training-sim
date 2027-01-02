// client/ground.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package client

import (
	"errors"
	"regexp"
	"strings"

	av "github.com/mmp/vice/aviation"
	"github.com/mmp/vice/server"
	"github.com/mmp/vice/sim"
)

// AmendGroundFlightPlan changes the flight plan of an aircraft on the ground.
func (c *ControlClient) AmendGroundFlightPlan(a sim.GroundPlanAmendment, callback func(error)) {
	var update server.SimStateUpdate
	c.addCall(makeStateUpdateRPCCall(c.client.Go(server.AmendGroundFlightPlanRPC, &server.AmendGroundFlightPlanArgs{
		ControllerToken: c.controllerToken,
		Amendment:       a,
	}, &update, nil), &update, callback))
}

// AssignGroundSquawk gives an aircraft on the ground a squawk code.
func (c *ControlClient) AssignGroundSquawk(callsign av.ADSBCallsign, callback func(error)) {
	var update server.SimStateUpdate
	c.addCall(makeStateUpdateRPCCall(c.client.Go(server.AssignGroundSquawkRPC, &server.AssignGroundSquawkArgs{
		ControllerToken: c.controllerToken,
		Callsign:        callsign,
	}, &update, nil), &update, callback))
}

// groundCommandRE matches the commands that sim/ground_pilot.go lists, for
// telling them from words.
var groundCommandRE = regexp.MustCompile(`^(CLR/.*|RTE|M\d+|E\d+|DF/\d+|SQ\d{4}|RBC|RW\d+[LRC]?|TX/.*|HS/.*|X\d+[LRC]?|PARK|TO(/\d+)?|` +
	`GW/.*|FOL/.*|FF/\d+|HP|CT|TA|T[LR](/.*)?|AM\d+|RVSM|RTC|GA|STBY|POS|PB)$`)

var errNotUnderstood = errors.New("not understood")

// SendTyped sends what the controller typed to a pilot: what they would say,
// starting with the callsign, or the callsign and commands.
func (c *ControlClient) SendTyped(text string, callback func(error)) {
	fields := strings.Fields(strings.ToUpper(text))
	var callsign, commands string
	if len(fields) >= 2 && groundCommandRE.MatchString(fields[1]) {
		for _, gt := range c.State.GroundTracks {
			if cs := string(gt.ADSBCallsign); cs == fields[0] || callsign == "" && strings.HasSuffix(cs, fields[0]) {
				callsign = cs
			}
		}
		commands = strings.Join(fields[1:], " ")
	}
	if callsign == "" {
		decoded, err := c.sttTranscriber.DecodeTranscript(
			c.sttTranscriber.BuildAircraftContext(&c.State.UserState, c.State.UserTCW), text, "")
		if err != nil {
			callback(err)
			return
		}
		var ok bool
		if callsign, commands, ok = strings.Cut(decoded, " "); !ok {
			callback(errNotUnderstood)
			return
		}
	}
	c.RunAircraftCommands(AircraftCommandRequest{
		Callsign:      av.ADSBCallsign(callsign),
		Commands:      commands,
		ClickedTrack:  true,
		STTTranscript: text,
	}, func(err error, remaining string) { callback(err) })
}

// GroundReport fetches what the report of the session is made from.
func (c *ControlClient) GroundReport(callback func(sim.GroundRecord, error)) {
	var record sim.GroundRecord
	c.addCall(makeRPCCall(c.client.Go(server.GroundReportRPC, c.controllerToken, &record, nil), func(err error) {
		callback(record, err)
	}))
}
