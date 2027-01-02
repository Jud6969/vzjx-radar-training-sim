// scenario/ground.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package scenario

import (
	"io/fs"

	av "github.com/mmp/vice/aviation"
	"github.com/mmp/vice/ground"
	"github.com/mmp/vice/util"
)

// loadGround loads the airport maps of the group's ground scenarios and adds
// their control positions to the facility's.
func (sg *Group) loadGround(resources fs.FS, e *util.ErrorLogger) {
	for name, s := range util.SortedMap(sg.Scenarios) {
		gc := s.Ground
		if gc == nil {
			continue
		}
		e.Push("File " + sg.SourceFile)
		e.Push("Scenario " + name)
		e.Push(`"ground"`)

		if _, ok := sg.Airports[gc.Airport]; !ok {
			e.ErrorString(`"airport": %q isn't one of the group's airports`, gc.Airport)
		}
		if gc.Position == "" || gc.Controller == nil {
			e.ErrorString(`"position" and "controller" are required`)
		} else if other, ok := sg.FacilityConfig.ControlPositions[gc.Position]; ok && other.Callsign != gc.Controller.Callsign {
			e.ErrorString(`"position": %q is %s already`, gc.Position, other.Callsign)
		} else {
			sg.FacilityConfig.ControlPositions[gc.Position] = gc.Controller
		}

		var err error
		if gc.Map, err = ground.Load(resources, gc.Airport); err != nil {
			e.Error(err)
			s.Ground = nil // there is nothing to work with
		} else {
			gc.Finalize(sg.FacilityConfig.ControlPositions, e)
			for _, rwy := range s.DepartureRunways {
				if _, ok := gc.Map.RunwayEnd(av.RunwayID(rwy.Runway)); rwy.Airport == gc.Airport && !ok {
					e.ErrorString(`"departure_runways": the airport's map has no runway %s`, rwy.Runway)
				}
			}
		}

		e.Pop()
		e.Pop()
		e.Pop()
	}
}
