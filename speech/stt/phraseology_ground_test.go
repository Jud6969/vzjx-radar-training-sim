// speech/stt/phraseology_ground_test.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package stt

import (
	"testing"

	"github.com/mmp/vice/aviation/db"
	"github.com/mmp/vice/sim"
)

// groundAircraft returns a few aircraft on the ground at HXD, as
// BuildAircraftContext would.
func groundAircraft() map[string]Aircraft {
	airports := make(map[string]string)
	for _, icao := range []string{"KCLT", "KDCA", "KATL", "KBOS", "KORD", "KPHL", "KLGA", "KEWR", "KOPF", "KLUK", "KSSI", "KLBE", "KFXE"} {
		for _, n := range airportNameVariants(icao) {
			airports[n] = icao
		}
	}
	traffic := map[string]GroundTraffic{
		"Envoy 7104":                             {"ENY7104", "E170"},
		"Brickyard 3439":                         {"RPA3439", "E75L"},
		"november three eight four juliet delta": {"N384JD", "C172"},
		"cessna four juliet delta":               {"N384JD/T", "C172"},
		"november five two three yankee lima":    {"N523YL", "C525"},
	}
	m := make(map[string]Aircraft)
	for spoken, t := range traffic {
		ac := Aircraft{Callsign: t.Callsign, AircraftType: t.Type, Altitude: 19, State: stateDeparture,
			VFR: t.Type == "C172",
			Ground: &Ground{Airports: airports, Traffic: make(map[string]GroundTraffic),
				Taxiways: []string{"A", "A1", "A2", "A3", "A4", "A5", "A6", "F", "F1", "F2", "F3", "F4"}}}
		if t.Callsign == "N384JD/T" {
			ac.AddressingForm = sim.AddressingFormTypeTrailing3
		}
		for s, o := range traffic {
			if o.Type != t.Type {
				ac.Ground.Traffic[s] = o
			}
		}
		m[spoken] = ac
	}
	return m
}

func TestGroundPhraseology(t *testing.T) {
	db.InitDB()
	for _, c := range []struct{ transcript, want string }{
		// Clearances, whole and in parts, the way that the recognizer writes them.
		{"Envoy 7104, cleared to Charlotte airport as filed, maintain 2,000, expect flight level 350 10 minutes after departure, departure frequency 125.3, squawk 4524.",
			"ENY7104 CLR/KCLT RTE M20 E350 DF/125300 SQ4524"},
		{"Brickyard 3439 cleared to the Atlanta Airport as filed. Maintain 2000, expect flight level three four zero one zero minutes after departure. Departure 125.3. Squawk 1 6 5 3.",
			"RPA3439 CLR/KATL RTE M20 E340 DF/125300 SQ1653"},
		{"Envoy seventy one oh four cleared to Washington National Airport via radar vectors, then as filed, climb and maintain two thousand, expect three five zero ten minutes after departure, departure frequency one two five point three, squawk three two six zero",
			"ENY7104 CLR/KDCA RTE M20 E350 DF/125300 SQ3260"},
		{"Envoy 7104 cleared to the Chicago O'Hare International Airport, as filed.", "ENY7104 CLR/KORD RTE"},
		{"November 523 Yankee Lima, cleared to Fort Lauderdale Executive Airport as filed, maintain 2000, expect flight level 380, 10 minutes after departure, Savannah Departure frequency will be 125.3, squawk 7730",
			"N523YL CLR/KFXE RTE M20 E380 DF/125300 SQ7730"},
		{"Envoy 7104 cleared to the Philadelphia International Airport, via SMALZ, as filed, maintain 2000, expect your filed altitude 10 minutes after departure",
			"ENY7104 CLR/KPHL RTE M20 E"},
		{"Envoy 7104, squawk 4524", "ENY7104 SQ4524"},
		{"Envoy 7104 maintain 2,000, departure on 125.3", "ENY7104 M20 DF/125300"},
		{"Envoy 7104, readback correct.", "ENY7104 RBC"},
		{"Envoy 7104, read back correct, advise ready to taxi.", "ENY7104 RBC"},
		{"Envoy 7104, readback correct, information Zulu is current, advise ready for taxi", "ENY7104 RBC ATIS/Z"},
		{"Envoy 7104, negative, squawk 4524", "ENY7104 NEG SQ4524"},
		{"Envoy 7104, negative, maintain 2000", "ENY7104 NEG M20"},
		{"Envoy 7104 Hilton Head Ground, clearance on request, standby", "ENY7104 STBY"},
		{"Envoy 7104, I have your clearance, advise ready to copy", "ENY7104 RTC"},
		{"Envoy 7104, are you RVSM capable?", "ENY7104 RVSM"},
		{"Envoy 7104, can you accept flight level 340?", "ENY7104 AM340"},
		{"Envoy 7104, flight level 350 is wrong for your direction of flight, would you like flight level 340 or 360?", "ENY7104 AM340"},

		// Taxi.
		{"Envoy 7104, runway 21, taxi via foxtrot, foxtrot 4.", "ENY7104 RW21 TX/F,F4"},
		{"Envoy 7104, runway two one taxi via Foxtrot and Foxtrot four, hold short of runway two one", "ENY7104 RW21 TX/F,F4 HS/21"},
		{"November 384 Juliet Delta, Hilton Head Ground, runway 21, taxi via Alpha, Alpha 6", "N384JD RW21 TX/A,A6"},
		{"Cessna 4 Juliet Delta, runway 2-1, taxi via A, A6.", "N384JD/T RW21 TX/A,A6"},
		{"Cessna 4JD, taxi to runway 21 via alpha.", "N384JD/T RW21 TX/A"},
		{"November 523 Yankee Lima, runway 3, taxi via Alpha, Alpha 1", "N523YL RW3 TX/A,A1"},
		{"Envoy 7104, taxi to the terminal via Foxtrot", "ENY7104 PARK TX/F"},
		{"November 523YL, taxi to parking via Alpha.", "N523YL PARK TX/A"},
		{"November 523 Yankee Lima, taxi to the ramp", "N523YL PARK"},
		{"Envoy 7104, hold position", "ENY7104 HP"},
		{"Envoy 7104, continue taxi", "ENY7104 CT"},
		{"Envoy 7104, hold short of Foxtrot 3", "ENY7104 HS/F3"},
		{"Envoy 7104, cross runway 21", "ENY7104 X21"},
		{"November 523 Yankee Lima, give way to the Cessna on your left, then continue", "N523YL GW/N384JD CT"},
		{"November 523 Yankee Lima, give way to November 384 Juliet Delta", "N523YL GW/N384JD"},
		{"November 384 Juliet Delta, follow the Citation, runway 21, taxi via Alpha, Alpha 6", "N384JD FOL/N523YL RW21 TX/A,A6"},
		{"November 384 Juliet Delta, turn left on Alpha 3", "N384JD TL/A3"},
		{"November 384 Juliet Delta, make the next right", "N384JD TR"},
		{"November 384 Juliet Delta, make a 180", "N384JD TA"},
		{"Envoy 7104, contact tower 118.970", "ENY7104 TO/118970"},
		{"Envoy 7104, contact Hilton Head Tower on 118.97, good day", "ENY7104 TO/118970"},
		{"Envoy 7104, contact tower one one eight point niner seven five", "ENY7104 TO/118975"},
		{"Envoy 7104, monitor tower", "ENY7104 TO"},
		{"November 384 Juliet Delta, for flight following contact Savannah Approach on 125.3 when airborne", "N384JD FF/125300"},
		{"November 384 Juliet Delta, contact Beaufort Approach 123.7 once airborne for flight following", "N384JD FF/123700"},
		{"Envoy 7104, say your position", "ENY7104 POS"},
		{"Envoy 7104, push and start approved", "ENY7104 PB"},
		{"Envoy 7104, roger, standby", "ENY7104 STBY"},
		{"Envoy 7104, Hilton Head Ground", ""},

		// Less tidy ones.
		{"Envoy 7104, runway 21 taxi via F F4", "ENY7104 RW21 TX/F,F4"},
		{"Envoy 7104 runway 21 taxi via fox trot, fox trot for", "ENY7104 RW21 TX/F,F4"},
		{"Envoy 7104, runway 21, taxi via Foxtrot, Foxtrot-4, hold short runway 21.", "ENY7104 RW21 TX/F,F4 HS/21"},
		{"N384JD runway 21 taxi via alpha alpha six", "N384JD RW21 TX/A,A6"},
		{"Envoy 7104, uh, cleared to Charlotte as filed, maintain 2,000, expect 350 in 10 minutes, departure's 125.3, squawk 4524",
			"ENY7104 CLR/KCLT RTE M20 E350 DF/125300 SQ4524"},
		{"Envoy 7104 is cleared to Newark airport as filed maintain two thousand expect flight level three six zero one zero minutes after departure departure frequency one two five point three squawk four five two four",
			"ENY7104 CLR/KEWR RTE M20 E360 DF/125300 SQ4524"},
		{"Envoy 7104, cleared to LaGuardia Airport, as filed, maintain 2,000, expect flight level 370, 1-0 minutes after departure, departure frequency 125.3, squawk 1015",
			"ENY7104 CLR/KLGA RTE M20 E370 DF/125300 SQ1015"},
		{"November 384JD, cleared to St. Simons Island Airport as filed, maintain 2000, expect 6000 10 minutes after departure, departure frequency 125.3, squawk 3611",
			"N384JD CLR/KSSI RTE M20 E60 FF/125300 SQ3611"},
		{"Envoy 7104, redback correct", "ENY7104 RBC"},
		{"Envoy 7104, correction, squawk 4525", "ENY7104 SQ4525"},
		{"Envoy 7104, taxi via kilo", "ENY7104 TX/K"},
		{"Envoy 7104, runway 21, taxi via Foxtrot, give way to the Citation", "ENY7104 RW21 TX/F GW/N523YL"},
		{"Envoy 7104, contact tower 118.97, have a good one", "ENY7104 TO/118970"},
		{"Envoy 7104 tower 118.970, good flight", "ENY7104 TO/118970"},
		{"Envoy 7104, turn around", "ENY7104 TA"},
		{"Envoy 7104, stop", "ENY7104 HP"},
	} {
		got, err := NewTranscriber(nil).DecodeTranscript(groundAircraft(), c.transcript, "")
		if err != nil || got != c.want {
			t.Errorf("%s\n   got %q\n  want %q (error %v)", c.transcript, got, c.want, err)
		}
	}
}
