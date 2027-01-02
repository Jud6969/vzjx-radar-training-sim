// tower/window.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package tower

import (
	"slices"
	"strconv"

	av "github.com/mmp/vice/aviation"
	"github.com/mmp/vice/gui"
	"github.com/mmp/vice/sim"

	"github.com/AllenDang/cimgui-go/imgui"
)

// flightPlanField is one of the boxes of the flight plan window: a label over
// a value. Its width is in characters; 0 takes the rest of the line.
type flightPlanField struct {
	label, value string
	width        float32
}

// flightPlanFields returns the lines of the flight plan window. The fields
// are those of CRC's Flight Plan Editor.
func flightPlanFields(gt *sim.GroundTrack) [][]flightPlanField {
	var beacon, speed, altitude string
	if gt.Squawk != 0 {
		beacon = gt.Squawk.String()
	}
	if gt.CruiseSpeed != 0 {
		speed = strconv.Itoa(gt.CruiseSpeed)
	}
	if gt.Rules == av.FlightRulesVFR {
		altitude = "VFR"
	}
	if gt.CruiseAltitude != 0 {
		if altitude != "" {
			altitude += "/"
		}
		altitude += leadingZeros(gt.CruiseAltitude / 100)
	}
	return [][]flightPlanField{
		{
			{"AID", string(gt.ADSBCallsign), 8},
			{"BCN", beacon, 5},
			{"TYP", gt.AircraftType, 5},
			{"EQ", gt.EquipmentSuffix, 3},
			{"DEP", string(gt.DepartureAirport), 5},
			{"DEST", string(gt.ArrivalAirport), 5},
			{"SPD", speed, 4},
			{"ALT", altitude, 7},
		},
		{{"RTE", gt.Route, 0}},
	}
}

func leadingZeros(hundreds int) string {
	s := strconv.Itoa(hundreds)
	for len(s) < 3 {
		s = "0" + s
	}
	return s
}

// toggleFlightPlan opens the flight's flight plan window, or closes it.
func (s *Scope) toggleFlightPlan(callsign av.ADSBCallsign) {
	if i := slices.Index(s.flightPlans, callsign); i != -1 {
		s.flightPlans = slices.Delete(s.flightPlans, i, i+1)
	} else {
		s.flightPlans = append(s.flightPlans, callsign)
	}
}

// drawFlightPlans draws the open flight plan windows.
func (s *Scope) drawFlightPlans(tracks []sim.GroundTrack) {
	if len(s.flightPlans) == 0 {
		return
	}
	gui.PushFont(gui.GetFont(gui.Fonts.RobotoMono, flightPlanFontSize))
	defer gui.PopFont()

	s.flightPlans = slices.DeleteFunc(s.flightPlans, func(callsign av.ADSBCallsign) bool {
		i := slices.IndexFunc(tracks, func(gt sim.GroundTrack) bool { return gt.ADSBCallsign == callsign })
		if i == -1 {
			return true // it has left
		}
		return !drawFlightPlan(&tracks[i])
	})
}

// drawFlightPlan draws a flight's flight plan window and returns whether it
// stays open.
func drawFlightPlan(gt *sim.GroundTrack) bool {
	open := true
	mouse := imgui.MousePos()
	em := imgui.FontSize()
	imgui.SetNextWindowPosV(imgui.Vec2{X: mouse.X + 2*em, Y: mouse.Y + 2*em}, imgui.CondAppearing, imgui.Vec2{})
	flags := imgui.WindowFlagsNoCollapse | imgui.WindowFlagsNoResize | imgui.WindowFlagsAlwaysAutoResize |
		imgui.WindowFlagsNoSavedSettings
	if imgui.BeginV("Flight Plan - "+string(gt.ADSBCallsign), &open, flags) {
		char := imgui.CalcTextSizeV("0", false, -1).X
		spacing := imgui.CurrentStyle().ItemSpacing().X
		padding := 2 * imgui.CurrentStyle().FramePadding().X
		var total float32
		for _, line := range flightPlanFields(gt) {
			for i, f := range line {
				if i > 0 {
					imgui.SameLine()
				}
				width := f.width*char + padding
				if f.width == 0 {
					width = total
				} else if total += width; i > 0 {
					total += spacing
				}
				imgui.BeginGroup()
				imgui.AlignTextToFramePadding()
				imgui.TextDisabled(f.label)
				if f.width == 0 {
					// As many lines as it needs.
					imgui.PushTextWrapPosV(imgui.CursorPosX() + width)
					imgui.TextUnformatted(f.value)
					imgui.PopTextWrapPos()
				} else {
					value := f.value
					imgui.SetNextItemWidth(width)
					imgui.InputTextWithHint("##"+f.label, "", &value, imgui.InputTextFlagsReadOnly, nil)
				}
				imgui.EndGroup()
			}
		}
	}
	imgui.End()
	return open
}
