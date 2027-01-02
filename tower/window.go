// tower/window.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package tower

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	av "github.com/mmp/vice/aviation"
	"github.com/mmp/vice/client"
	"github.com/mmp/vice/gui"
	"github.com/mmp/vice/scope"
	"github.com/mmp/vice/sim"

	"github.com/AllenDang/cimgui-go/imgui"
)

// flightPlanEditor is an open flight plan window. It looks and works like
// CRC's Flight Plan Editor.
type flightPlanEditor struct {
	callsign av.ADSBCallsign
	values   planValues
	// edited is set while the values differ from the flight plan because the
	// user is changing them.
	edited bool
	err    string
}

// planValues are the fields of a flight plan as they are typed.
type planValues struct {
	actype, equipment, speed, altitude, route, remarks string
}

func makePlanValues(gt *sim.GroundTrack) planValues {
	v := planValues{actype: gt.AircraftType, equipment: gt.EquipmentSuffix, route: gt.Route, remarks: gt.Remarks}
	if gt.FiledType != "" {
		v.actype = gt.FiledType
	}
	if gt.CruiseSpeed != 0 {
		v.speed = strconv.Itoa(gt.CruiseSpeed)
	}
	if gt.Rules == av.FlightRulesVFR {
		v.altitude = "VFR"
	}
	if gt.CruiseAltitude != 0 {
		if v.altitude != "" {
			v.altitude += "/"
		}
		v.altitude += fmt.Sprintf("%03d", gt.CruiseAltitude/100)
	}
	return v
}

// amendment returns the change to the flight plan that the values make.
func (v planValues) amendment(callsign av.ADSBCallsign) (sim.GroundPlanAmendment, error) {
	hundreds := strings.TrimPrefix(strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(v.altitude)), "VFR/"), "FL")
	alt, err := strconv.Atoi(hundreds)
	if err != nil {
		return sim.GroundPlanAmendment{}, fmt.Errorf("ALT: use hundreds of feet, like 350")
	}
	if alt >= 1000 { // typed in feet
		alt /= 100
	}
	speed := 0
	if s := strings.TrimSpace(v.speed); s != "" {
		if speed, err = strconv.Atoi(s); err != nil {
			return sim.GroundPlanAmendment{}, fmt.Errorf("SPD: use knots, like 450")
		}
	}
	return sim.GroundPlanAmendment{
		Callsign:     callsign,
		AircraftType: strings.TrimSpace(v.actype),
		Equipment:    strings.Trim(v.equipment, " /"),
		Altitude:     100 * alt,
		Speed:        speed,
		Route:        strings.TrimSpace(v.route),
		Remarks:      strings.TrimSpace(v.remarks),
	}, nil
}

// toggleFlightPlan opens the flight's flight plan window, or closes it.
func (s *Scope) toggleFlightPlan(callsign av.ADSBCallsign) {
	if i := slices.IndexFunc(s.flightPlans, func(e *flightPlanEditor) bool { return e.callsign == callsign }); i != -1 {
		s.flightPlans = slices.Delete(s.flightPlans, i, i+1)
	} else {
		s.flightPlans = append(s.flightPlans, &flightPlanEditor{callsign: callsign})
	}
}

// drawFlightPlans draws the open flight plan windows.
func (s *Scope) drawFlightPlans(ctx *scope.Context, tracks []sim.GroundTrack) {
	if len(s.flightPlans) == 0 {
		return
	}
	gui.PushFont(gui.GetFont(gui.Fonts.RobotoMono, flightPlanFontSize))
	defer gui.PopFont()

	s.flightPlans = slices.DeleteFunc(s.flightPlans, func(e *flightPlanEditor) bool {
		i := slices.IndexFunc(tracks, func(gt sim.GroundTrack) bool { return gt.ADSBCallsign == e.callsign })
		if i == -1 {
			return true // it has left
		}
		return !e.draw(&tracks[i], ctx.Client)
	})
}

// draw draws the window and returns whether it stays open.
func (e *flightPlanEditor) draw(gt *sim.GroundTrack, c *client.ControlClient) bool {
	if !e.edited {
		e.values = makePlanValues(gt)
	}

	open := true
	// It opens beside the mouse, on the side with more room.
	pos, pivot := imgui.MousePos(), imgui.Vec2{}
	offset := 2 * imgui.FontSize()
	view := imgui.MainViewport()
	if center := view.Center(); pos.X > center.X {
		pos.X, pivot.X = pos.X-offset, 1
	} else {
		pos.X += offset
	}
	if pos.Y > view.Center().Y {
		pos.Y, pivot.Y = pos.Y-offset, 1
	} else {
		pos.Y += offset
	}
	imgui.SetNextWindowPosV(pos, imgui.CondAppearing, pivot)
	imgui.PushStyleColorVec4(imgui.ColWindowBg, imgui.Vec4{X: .07, Y: .07, Z: .07, W: 1})
	imgui.PushStyleColorVec4(imgui.ColFrameBg, imgui.Vec4{X: 0, Y: 0, Z: 0, W: 1})
	imgui.PushStyleColorVec4(imgui.ColBorder, imgui.Vec4{X: .3, Y: .3, Z: .3, W: 1})
	imgui.PushStyleVarFloat(imgui.StyleVarFrameBorderSize, 1)
	defer func() {
		imgui.PopStyleVar()
		imgui.PopStyleColorV(3)
	}()

	flags := imgui.WindowFlagsNoCollapse | imgui.WindowFlagsNoResize | imgui.WindowFlagsAlwaysAutoResize |
		imgui.WindowFlagsNoSavedSettings
	if !imgui.BeginV(string(gt.ADSBCallsign)+" - Flight Plan###fp"+string(gt.ADSBCallsign), &open, flags) {
		imgui.End()
		return open
	}
	defer imgui.End()

	valueColor := imgui.Vec4{X: .5, Y: .73, Z: 1, W: 1}
	char := imgui.CalcTextSizeV("0", false, -1).X
	padding := 2 * imgui.CurrentStyle().FramePadding().X
	canAmend := gt.HasFlightPlan
	submitted := false

	label := func(text string, width float32) {
		imgui.SetCursorPosX(imgui.CursorPosX() + max(0, (width-imgui.CalcTextSizeV(text, false, -1).X)/2))
		imgui.TextUnformatted(text)
	}
	// plain is a value that can't be changed.
	plain := func(name, value string, chars float32) {
		width := chars*char + padding
		imgui.BeginGroup()
		label(name, width)
		imgui.PushStyleColorVec4(imgui.ColText, valueColor)
		imgui.AlignTextToFramePadding()
		x := imgui.CursorPosX()
		label(value, width)
		imgui.PopStyleColor()
		imgui.SetCursorPosX(x)
		imgui.Dummy(imgui.Vec2{X: width})
		imgui.EndGroup()
		imgui.SameLine()
	}
	field := func(name string, value *string, width float32) {
		imgui.SetNextItemWidth(width)
		imgui.PushStyleColorVec4(imgui.ColText, valueColor)
		flags := imgui.InputTextFlagsCharsUppercase
		if !canAmend {
			flags |= imgui.InputTextFlagsReadOnly
		}
		if imgui.InputTextWithHint("##"+name, "", value, flags, nil) {
			e.edited, e.err = true, ""
		}
		if imgui.IsItemDeactivatedAfterEdit() && (imgui.IsKeyPressedBool(imgui.KeyEnter) || imgui.IsKeyPressedBool(imgui.KeyKeypadEnter)) {
			submitted = true
		}
		imgui.PopStyleColor()
	}
	box := func(name string, value *string, chars float32) {
		width := chars*char + padding
		imgui.BeginGroup()
		label(name, width)
		field(name, value, width)
		imgui.EndGroup()
		imgui.SameLine()
	}

	left := imgui.CursorPosX()
	imgui.AlignTextToFramePadding() // like the fields with boxes
	plain("AID", string(gt.ADSBCallsign), 8)
	plain("CID", gt.CID, 4)
	beacon := ""
	if gt.Squawk != 0 {
		beacon = gt.Squawk.String()
	}
	plain("BCN", beacon, 5)
	imgui.BeginGroup()
	imgui.TextUnformatted("")
	imgui.BeginDisabledV(!canAmend)
	if imgui.Button(gui.Icons.Redo) {
		c.AssignGroundSquawk(gt.ADSBCallsign, func(err error) { e.setError(err) })
	}
	imgui.EndDisabled()
	if imgui.IsItemHovered() {
		imgui.SetTooltip("Assign a squawk code")
	}
	imgui.EndGroup()
	imgui.SameLine()
	box("TYP", &e.values.actype, 5)
	box("EQ", &e.values.equipment, 2)
	plain("DEP", string(gt.DepartureAirport), 5)
	plain("DEST", string(gt.ArrivalAirport), 5)
	box("SPD", &e.values.speed, 4)
	box("ALT", &e.values.altitude, 7)

	imgui.BeginGroup()
	imgui.BeginDisabledV(!canAmend || !e.edited)
	if imgui.ButtonV("Amend", imgui.Vec2{X: 7 * char, Y: imgui.FrameHeight() + imgui.TextLineHeightWithSpacing()}) {
		submitted = true
	}
	imgui.EndDisabled()
	imgui.EndGroup()
	imgui.SameLine()
	right := imgui.CursorPosX() - imgui.CurrentStyle().ItemSpacing().X
	imgui.NewLine()

	for _, row := range []struct {
		name  string
		value *string
	}{{"RTE", &e.values.route}, {"RMK", &e.values.remarks}} {
		imgui.SetCursorPosX(left)
		imgui.AlignTextToFramePadding()
		imgui.TextUnformatted(row.name)
		imgui.SameLine()
		field(row.name, row.value, right-imgui.CursorPosX())
	}
	if e.err != "" {
		imgui.TextColored(imgui.Vec4{X: 1, Y: .4, Z: .3, W: 1}, e.err)
	}

	if submitted && canAmend && e.edited {
		if a, err := e.values.amendment(gt.ADSBCallsign); err != nil {
			e.setError(err)
		} else {
			c.AmendGroundFlightPlan(a, func(err error) {
				if e.setError(err); err == nil {
					e.edited = false
				}
			})
		}
	}
	return open
}

func (e *flightPlanEditor) setError(err error) {
	e.err = ""
	if err != nil {
		e.err = err.Error()
	}
}

// commandLine is where the user types what to say to a pilot, for when voice
// isn't working. As in CRC, Tab or Ctrl+M opens it.
type commandLine struct {
	open, focus bool
	text, err   string
	history     []string
	at          int // in history
}

func (s *Scope) drawCommandLine(ctx *scope.Context) {
	l := &s.commandLine
	if !l.open {
		if ctx.Keyboard != nil && (ctx.Keyboard.WasPressed(imgui.KeyTab) ||
			imgui.CurrentIO().KeyCtrl() && ctx.Keyboard.WasPressed(imgui.KeyM)) {
			*l = commandLine{open: true, focus: true, history: l.history, at: len(l.history)}
		}
		return
	}

	gui.PushFont(gui.GetFont(gui.Fonts.RobotoMono, flightPlanFontSize))
	defer gui.PopFont()
	display := ctx.Platform.DisplaySize()
	width := min(60*imgui.FontSize(), .8*display[0])
	bottom := imgui.MainViewport().Pos()
	bottom.X, bottom.Y = bottom.X+display[0]/2, bottom.Y+display[1]-imgui.FontSize()
	imgui.SetNextWindowPosV(bottom, imgui.CondAlways,
		imgui.Vec2{X: .5, Y: 1})
	imgui.SetNextWindowSize(imgui.Vec2{X: width})
	flags := imgui.WindowFlagsNoDecoration | imgui.WindowFlagsAlwaysAutoResize | imgui.WindowFlagsNoSavedSettings
	if imgui.BeginV("##towercommand", nil, flags) {
		if l.focus {
			imgui.SetKeyboardFocusHere()
			l.focus = false
		}
		imgui.SetNextItemWidth(-1)
		entered := imgui.InputTextWithHint("##command", "Callsign and what you would say: ENY7104, readback correct", &l.text,
			imgui.InputTextFlagsEnterReturnsTrue, nil)
		if l.err != "" {
			imgui.TextColored(imgui.Vec4{X: 1, Y: .4, Z: .3, W: 1}, l.err)
		}
		if step := map[bool]int{true: 1}[imgui.IsKeyPressedBool(imgui.KeyDownArrow)] -
			map[bool]int{true: 1}[imgui.IsKeyPressedBool(imgui.KeyUpArrow)]; step != 0 && len(l.history) > 0 {
			l.at = min(max(l.at+step, 0), len(l.history)-1)
			l.text = l.history[l.at]
		}
		if entered {
			if text := strings.TrimSpace(l.text); text == "" {
				l.open = false
			} else {
				l.history = append(l.history, text)
				l.at = len(l.history)
				l.err = ""
				ctx.Client.SendTyped(text, func(err error) {
					if err != nil {
						l.err = err.Error()
					} else {
						l.text = ""
					}
				})
				l.focus = true
			}
		}
		if imgui.IsKeyPressedBool(imgui.KeyEscape) {
			l.open = false
		}
	}
	imgui.End()
}
