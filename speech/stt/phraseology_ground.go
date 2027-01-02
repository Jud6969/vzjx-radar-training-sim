// speech/stt/phraseology_ground.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package stt

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	av "github.com/mmp/vice/aviation"
	"github.com/mmp/vice/aviation/db"
	"github.com/mmp/vice/sim"
	"github.com/mmp/vice/speech"
)

// Ground is what a ground or clearance delivery controller may name to an
// aircraft on the ground.
type Ground struct {
	Airports map[string]string `json:",omitempty"` // spoken name -> ICAO code of where flights go
	Taxiways []string          `json:",omitempty"`
	// Traffic has the other aircraft on the ground, by their spoken
	// callsigns, as in the map that this aircraft is in.
	Traffic map[string]GroundTraffic `json:",omitempty"`
}

// GroundTraffic is an aircraft that another one may be told to give way to.
type GroundTraffic struct {
	Callsign string // with "/T" for the type and the last three characters
	Type     string
}

// phraseologyFor returns the phraseology for instructions to an aircraft.
func phraseologyFor(ac *Aircraft) *phraseology {
	if ac != nil && ac.Ground != nil {
		return theGroundPhraseology()
	}
	return thePhraseology()
}

// theGroundPhraseology is the phraseology of ground and clearance delivery
// controllers. The commands are those of sim/ground_pilot.go.
var theGroundPhraseology = sync.OnceValue(func() *phraseology {
	p := &phraseology{grammar: newGrammar()}
	p.defineSlots()
	p.slot("dest", (*decoding).readDestination)
	p.slot("taxiway", (*decoding).readTaxiway)
	p.slot("taxiways", (*decoding).readTaxiways)
	p.slot("ground_traffic", (*decoding).readGroundTraffic)
	p.slot("ground_frequency", (*decoding).readGroundFrequency)
	p.defineDeliveryRules()
	p.defineTaxiRules()
	p.defineGroundDiscourse()
	return p
})

func constantly(cmd string) func(captured) string { return func(captured) string { return cmd } }

func (p *phraseology) defineDeliveryRules() {
	p.command("cleared|clear [to] {dest} [international|regional|executive|municipal|national] [airport]",
		func(c captured) string { return "CLR/" + c.str(0) })
	p.command("cleared|clear to {unknown_name} airport", constantly("CLR/?")).scaled(incompleteScale)
	p.command("[route] [cleared] [then] as filed", func(c captured) string {
		if !c.said("filed", "file", "field", "files") {
			return ""
		}
		return "RTE"
	})
	p.command("[via] radar vectors [to] [{fix}] [then] as filed", constantly("RTE"))
	p.remark(kindInformational, "[via] radar vectors")
	p.remark(kindInformational, "[on] [departure] fly|maintain runway heading")

	maintain := func(c captured) string { return fmt.Sprintf("M%d", c.int(0)) }
	p.orSayAgain(p.command("maintain [at] {altitude_fl}", maintain).in(categoryAltitude), "ALTITUDE")
	p.command("climb [and] [maintain] [to] {altitude_fl}", maintain).in(categoryAltitude)
	expect := func(c captured) string {
		if c.values[1] == nil && c.said("minute", "minutes") && !c.said("thousand", "hundred") && c.int(0) <= 100 {
			return "" // the number of minutes, with the altitude lost or not said
		}
		return fmt.Sprintf("E%d", c.int(0))
	}
	after := " [in] [{minutes}] [minute|minutes] [after|from] [departure]"
	p.command("expect [your] [filed] [altitude] [of] {altitude_fl}"+after, expect)
	p.command("expect [higher] [your] filed [altitude]"+after, constantly("E"))
	p.command("{altitude_fl} {minutes} minute|minutes after|from [departure]", expect)

	frequency := func(i int) func(c captured) string {
		return func(c captured) string {
			f := c.values[i].(av.Frequency)
			if f == 0 {
				return "SAYAGAIN/FREQUENCY"
			}
			return fmt.Sprintf("%s/%d", map[bool]string{false: "DF", true: "FF"}[c.d.aircraft.VFR], int(f))
		}
	}
	p.orSayAgain(p.command("departure [frequency] [is|on] [will] [be] {ground_frequency}", frequency(0)).in(categoryContact),
		"FREQUENCY")
	p.command("departure [frequency] [with] [{facility_word}] [approach|departure] [is|on] {ground_frequency}",
		frequency(1)).in(categoryContact)
	p.command("[contact] [{facility_word}] approach|departure [on] {ground_frequency}", frequency(1)).in(categoryContact)
	p.command("for flight following [contact] [{facility_word}] [approach|departure] [on] {ground_frequency}", func(c captured) string {
		return strings.Replace(frequency(1)(c), "DF/", "FF/", 1)
	}).in(categoryContact)
	p.remark(kindInformational, "[when|once] airborne")
	p.remark(kindInformational, "[for] [vfr] flight following")
	p.remark(kindInformational, "frequency")

	p.orSayAgain(p.command("squawk [code] {squawk}", func(c captured) string { return "SQ" + c.str(0) }), "SQUAWK")
	p.command("[transponder|beacon] code {squawk}", func(c captured) string { return "SQ" + c.str(0) })
	p.command("squawk vfr", constantly("SQ1200"))

	p.command("readback [is|was] correct", constantly("RBC"))
	p.command("read back [is|was] correct", constantly("RBC"))
	p.command("that is|was correct", constantly("RBC"))

	p.command("[are] [you] ready to copy", constantly("RTC"))
	p.command("[i] have your [ifr] clearance", constantly("RTC"))
	p.command("[your] [ifr] clearance [is] available", constantly("RTC"))
	p.command("[advise] [when] ready to copy", constantly("RTC"))
	p.command("[your] [ifr] clearance [is] on request", constantly("STBY"))
	p.command("standby|stand by", constantly("STBY"))
	p.command("go ahead", constantly("GA"))
	p.command("say request|intentions", constantly("GA"))
	p.command("say again [your] [request|last]", constantly("GA"))

	// Sorting out what is wrong with a flight plan.
	p.command("[are] [you] rvsm [capable|approved|equipped|certified|compliant]", constantly("RVSM"))
	p.command("r v s m [capable|approved|equipped]", constantly("RVSM"))
	offer := func(c captured) string { return fmt.Sprintf("AM%d", c.int(0)) }
	for _, words := range []string{"can|could you accept|take|do|fly|use", "are you able [to] [accept|take|do]",
		"would you like|accept|prefer", "are you okay|ok with", "how about", "will you accept|take",
		"[i] [will] amend|amending|change|changing [your] [filed] [cruise|cruising] [altitude] [to]", "is"} {
		p.command(words+" {altitude_fl} [okay|ok|acceptable|instead]", offer).in(categoryAltitude)
	}
	p.remark(kindInformational, "wrong|incorrect|invalid [altitude] [for] [your|the] [direction] [of] [flight]")
	p.remark(kindInformational, "[due] [to] [your] direction of flight")
	p.remark(kindInformational, "[your] filed altitude [is]")
}

func (p *phraseology) defineTaxiRules() {
	runway := func(cmd string) func(c captured) string { return func(c captured) string { return cmd + c.str(0) } }
	p.orSayAgain(p.command("runway {runway_id}", runway("RW")), "RUNWAY")
	p.command("taxi [to] {runway_id}", func(c captured) string {
		// "Taxi to two one": but "taxi two" is half of something else.
		if len(c.str(0)) < 2 {
			return ""
		}
		return "RW" + c.str(0)
	})
	via := func(c captured) string { return "TX/" + c.str(0) }
	p.orSayAgain(p.command("via [taxiway|taxiways] {taxiways}", via), "ROUTE")
	p.command("taxi [via|on] {taxiways}", via)
	p.remark(kindInformational, "taxi [to]")
	place := "parking|terminal|ramp|apron|gate|fbo|park"
	p.command("taxi [to] [the] [ga|general|main] [aviation] "+place+" [spot|area|ramp]", constantly("PARK"))
	p.command("to [the] [ga|general|main] [aviation] "+place, constantly("PARK")).scaled(0.8)

	p.command("hold short [of] runway {runway_id}", runway("HS/"))
	p.command("hold|holding short [of] {runway_id}", runway("HS/"))
	p.orSayAgain(p.command("hold|holding short [of] [taxiway] {taxiway}", runway("HS/")), "HOLD")
	p.command("cross runway {runway_id} [at] [{taxiway}]", runway("X"))
	p.command("cross {runway_id}", runway("X"))

	p.command("hold [your] position", constantly("HP"))
	p.command("stop [there|taxi|right]", constantly("HP"))
	p.command("hold it there", constantly("HP"))
	p.command("continue|resume [your] [taxi|taxiing]", constantly("CT"))

	traffic := func(cmd string) func(c captured) string {
		return func(c captured) string { return cmd + "/" + c.str(0) }
	}
	for _, words := range []string{"give way to", "yield to", "wait for", "pass behind", "give way", "hold for"} {
		p.orSayAgain(p.command(words+" [the] {ground_traffic}", traffic("GW")), "TRAFFIC").in(categoryTraffic)
	}
	p.orSayAgain(p.command("follow [the] {ground_traffic}", traffic("FOL")), "TRAFFIC").in(categoryTraffic)
	p.command("behind [the] {ground_traffic}", traffic("FOL")).in(categoryTraffic)

	for dir, cmd := range map[string]string{"left": "TL", "right": "TR"} {
		onto := func(c captured) string { return cmd + "/" + c.str(0) }
		p.command("turn|make|take [a|the] [next|first] "+dir+" [turn] [on|onto] [taxiway] {taxiway}", onto)
		p.command("turn|make|take [a|the] [next|first] "+dir+" [turn]", constantly(cmd))
		p.command("next|first "+dir+" [turn]", constantly(cmd))
	}
	p.command("make|do [a] 180", constantly("TA"))
	p.command("make|do [a] one eighty", constantly("TA"))
	p.command("[make|do] [a] u turn", constantly("TA"))
	p.command("turn around", constantly("TA"))
	p.command("reverse course", constantly("TA"))
	p.remark(kindInformational, "[this] [will] [be] progressive [taxi] [instructions]")

	p.command("push|pushback [back] [and] [start] approved", constantly("PB"))
	p.command("push|pushback [back] [and] [start] [is] [at] [your] discretion", constantly("PB"))
	p.command("[engine] start [up] approved", constantly("PB"))

	tower := func(i int) func(c captured) string {
		return func(c captured) string {
			if !c.has(i) {
				return "TO"
			}
			if f := c.values[i].(av.Frequency); f != 0 {
				return fmt.Sprintf("TO/%d", int(f))
			}
			return "SAYAGAIN/FREQUENCY"
		}
	}
	p.command("contact|monitor|switch [to] tower [on] [{ground_frequency}]", tower(0)).in(categoryContact)
	p.command("contact|monitor [{facility_word}] [{facility_word}] tower [on] [{ground_frequency}]", tower(2)).in(categoryContact)
	p.command("tower [on] {ground_frequency}", tower(0)).in(categoryContact)

	p.command("say|state [your] position|location", constantly("POS"))
	p.command("where are you [parked|parking]", constantly("POS"))
	p.command("say [your] parking [spot|location]", constantly("POS"))
}

func (p *phraseology) defineGroundDiscourse() {
	atis := func(c captured) string { return "ATIS/" + c.str(0) }
	p.command("information {letter} [is] [current]", atis)
	p.command("advise [you] have [information] {letter}", atis)
	p.command("{letter} [is] [now] current", atis)
	p.remark(kindInformational, "altimeter {altimeter}")
	p.remark(kindInformational, "wind|winds [is] [{heading}] [at] [calm]")

	p.remark(kindDisregard, "disregard")
	p.remark(kindCorrection, "correction")
	p.remark(kindAcknowledgment, "roger|wilco|copy|affirm|affirmative|approved")
	// What follows corrects a readback.
	p.command("negative", constantly("NEG"))
	p.remark(kindAcknowledgment, "thank you|thanks")
	p.remark(kindAcknowledgment, "hello|hey|hi|howdy")
	p.remark(kindAcknowledgment, "good morning|afternoon|evening")
	p.remark(kindSignOff, "have [a] good|nice|great|safe day|night|evening|one|1|flight")
	p.remark(kindSignOff, "good day|night|flight")
	p.remark(kindAcknowledgment, "caution|use [wake] [turbulence] [caution]")
	p.remark(kindPositionID, "[{facility_word}] [{facility_word}] ground|delivery|clearance").production.build = func(c captured) any {
		if c.start-c.d.start > positionIDWithin {
			return nil
		}
		return ""
	}
}

///////////////////////////////////////////////////////////////////////////
// Readers

func (d *decoding) readDestination(pos int) []match {
	if d.aircraft == nil || d.aircraft.Ground == nil {
		return nil
	}
	return d.readName(pos, makeNames(d.aircraft.Ground.Airports, 1))
}

// readTaxiway reads the name of a taxiway: "alpha", "alpha six", "A6". It
// also reads the exact name of one that the airport doesn't have, which the
// pilot will ask about.
func (d *decoding) readTaxiway(pos int) []match {
	if d.aircraft == nil || d.aircraft.Ground == nil {
		return nil
	}
	letter, end, evidence, ok := d.letterAt(pos)
	if !ok {
		return nil
	}
	known := func(name string) bool { return slices.Contains(d.aircraft.Ground.Taxiways, name) }
	prefix := slices.ContainsFunc(d.aircraft.Ground.Taxiways, func(t string) bool { return strings.HasPrefix(t, letter) })
	if !prefix && !slices.Contains(speech.SpellingAlphabet[:], d.text(pos)) {
		return nil
	}
	// A lone letter "a" is usually the article, except after words that a
	// taxiway follows.
	if d.text(pos) == "a" && !slices.Contains([]string{"via", "taxiway", "taxiways", "of", "onto", "on", "and", "short"}, d.text(pos-1)) &&
		(pos+1 >= len(d.tokens) || !known("A"+d.text(pos+1))) {
		return nil
	}
	evidence = max(evidence, 1.5)

	var ms []match
	if known(letter) || !prefix {
		ms = append(ms, match{end: end, evidence: evidence, values: []any{letter}})
	}
	next := d.text(end)
	if isStopword(next) && (next != "for" || slices.Contains([]string{"runway", "the", "parking", "departure"}, d.text(end+1))) {
		return ms // "alpha and" isn't "alpha one"
	}
	for _, r := range d.readNumbers(end) {
		if name := letter + strings.TrimLeft(r.digits, "0"); known(name) {
			ms = append(ms, match{end: r.end, evidence: evidence + r.evidence, values: []any{name}})
		}
	}
	return ms
}

// readTaxiways reads a taxi route, as "A,A6".
func (d *decoding) readTaxiways(pos int) []match {
	var ms []match
	var names []string
	var evidence float32
	for p := pos; p < len(d.tokens); {
		best := match{end: -1}
		for _, m := range d.readTaxiway(p) {
			if m.end > best.end {
				best = m
			}
		}
		if best.end == -1 {
			if t := d.text(p); len(names) > 0 && slices.Contains([]string{"and", "then", "to", "uh", "um", "taxiway", "on"}, t) {
				p++
				continue
			}
			break
		}
		if name := best.values[0].(string); len(names) == 0 || names[len(names)-1] != name {
			names = append(names, name)
		}
		evidence += best.evidence
		p = best.end
		ms = append(ms, match{end: p, evidence: evidence, values: []any{strings.Join(names, ",")}})
	}
	return ms
}

// readGroundTraffic reads the callsign of another aircraft on the ground, or
// its type if there is only one of that.
func (d *decoding) readGroundTraffic(pos int) []match {
	if d.aircraft == nil || d.aircraft.Ground == nil || pos >= len(d.tokens) {
		return nil
	}
	traffic := d.aircraft.Ground.Traffic
	aircraft := make(map[string]Aircraft)
	byType := make(map[string][]string)
	for spoken, t := range traffic {
		ac := Aircraft{Callsign: t.Callsign, AircraftType: t.Type}
		base, short := strings.CutSuffix(t.Callsign, "/T")
		if short {
			ac.AddressingForm = sim.AddressingFormTypeTrailing3
		} else {
			for _, say := range speech.GetACTypePronunciations(t.Type) {
				for name := range strings.FieldsSeq(strings.ToLower(say)) {
					if len(name) > 3 && !slices.Contains(byType[name], base) {
						byType[name] = append(byType[name], base)
					}
				}
			}
		}
		aircraft[spoken] = ac
	}

	var ms []match
	sub := newDecoding(d.phraseology, d.tokens[pos:], nil)
	for _, m := range sub.matchCallsigns(makeAddressees(aircraft)) {
		if m.start <= 1 && m.certain() {
			ms = append(ms, match{end: pos + m.end, evidence: m.evidence,
				values: []any{strings.TrimSuffix(m.addressee.aircraft.Callsign, "/T")}})
			break
		}
	}
	for _, name := range slices.Sorted(maps.Keys(byType)) {
		if d.text(pos) == name && len(byType[name]) == 1 {
			ms = append(ms, match{end: pos + 1, evidence: d.tokens[pos].sounds.weight(), values: []any{byType[name][0]}})
		}
	}
	return ms
}

// readGroundFrequency reads a frequency with up to three decimals, which may
// be said without "point". Ones that no controller uses have the value 0.
func (d *decoding) readGroundFrequency(pos int) []match {
	var ms []match
	add := func(whole, frac string, end int, evidence float32) {
		khz := 0
		if len(whole) == 3 && len(frac) >= 1 && len(frac) <= 3 {
			fmt.Sscanf(whole+(frac + "00")[:3], "%d", &khz)
		} else if len(whole) == 2 && len(frac) >= 1 && len(frac) <= 3 {
			fmt.Sscanf("1"+whole+(frac + "00")[:3], "%d", &khz)
		}
		if khz < 118000 || khz > 137000 {
			khz = 0
		}
		ms = append(ms, match{end: end, evidence: evidence, values: []any{av.Frequency(khz)}})
	}
	for _, whole := range d.readNumbers(pos) {
		if t := d.text(whole.end); t == "point" || t == "decimal" {
			for _, frac := range d.readNumbers(whole.end + 1) {
				add(whole.digits, frac.digits, frac.end, whole.evidence+frac.evidence)
			}
		} else if n := len(whole.digits); n >= 4 && whole.digits[0] == '1' && whole.digits[1] <= '3' {
			if whole.digits[:3] >= "118" && whole.digits[:3] <= "136" {
				add(whole.digits[:3], whole.digits[3:], whole.end, whole.evidence*0.9)
			}
		}
	}
	return ms
}

///////////////////////////////////////////////////////////////////////////
// Context

// genericAirportWords are words of airports' names that say nothing about
// which one it is.
var genericAirportWords = []string{"international", "regional", "municipal", "executive", "airport", "county", "national",
	"field", "metro", "metropolitan", "intercontinental", "saint", "north", "south", "east", "west", "city"}

// airportNameVariants returns what a controller may call an airport.
func airportNameVariants(icao string) []string {
	names := speech.GetAirportTelephonyVariants(icao)
	if db.DB != nil {
		if ap, ok := db.DB.Airports[av.ICAOAirportCode(icao)]; ok {
			names = append(slices.Clone(names), strings.Split(ap.Name, "/")...)
		}
	}
	variants := []string{strings.ToLower(icao)} // if typed
	for _, n := range names {
		n = strings.ToLower(strings.Map(func(r rune) rune {
			if r == '\'' || r == '.' {
				return -1
			} else if r == '-' || r == '(' || r == ')' || r == ',' {
				return ' '
			}
			return r
		}, n))
		words := strings.Fields(n)
		for len(words) > 1 && slices.Contains(genericAirportWords, words[len(words)-1]) {
			words = words[:len(words)-1]
		}
		if len(words) == 0 {
			continue
		}
		variants = append(variants, strings.Join(words, " "))
		for _, w := range words {
			if len(w) >= 5 && !slices.Contains(genericAirportWords, w) {
				variants = append(variants, w)
			}
		}
	}
	slices.Sort(variants)
	return slices.Compact(variants)
}

// makeGround returns the ground context of the aircraft with the given
// callsign.
func makeGround(state *sim.UserState, callsign av.ADSBCallsign) *Ground {
	g := &Ground{Airports: make(map[string]string), Traffic: make(map[string]GroundTraffic)}
	for _, t := range state.Ground.Map.Taxiways {
		if !slices.Contains(g.Taxiways, t.Name) {
			g.Taxiways = append(g.Taxiways, t.Name)
		}
	}
	var own string
	for i := range state.GroundTracks {
		gt := &state.GroundTracks[i]
		if gt.ADSBCallsign == callsign {
			own = string(gt.ArrivalAirport)
			continue
		}
		for _, name := range airportNameVariants(string(gt.ArrivalAirport)) {
			g.Airports[name] = string(gt.ArrivalAirport)
		}
		cs := string(gt.ADSBCallsign)
		g.Traffic[speech.GetCallsignSpoken(cs, db.DB.AircraftPerformance[gt.AircraftType].Category.CWT)] = GroundTraffic{Callsign: cs, Type: gt.AircraftType}
		for _, address := range typeAddresses(cs, gt.AircraftType) {
			g.Traffic[address] = GroundTraffic{Callsign: cs + "/T", Type: gt.AircraftType}
		}
	}
	// What two airports are called is this flight's.
	for _, name := range airportNameVariants(own) {
		g.Airports[name] = own
	}
	return g
}
