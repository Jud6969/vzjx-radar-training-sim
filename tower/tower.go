// tower/tower.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

// Package tower is the view that ground scenarios are worked from. It follows
// the Tower Cab of CRC, the client that VATSIM's US controllers use.
package tower

import (
	"fmt"
	gomath "math"
	"strings"

	av "github.com/mmp/vice/aviation"
	"github.com/mmp/vice/aviation/db"
	"github.com/mmp/vice/client"
	"github.com/mmp/vice/ground"
	"github.com/mmp/vice/gui"
	"github.com/mmp/vice/log"
	"github.com/mmp/vice/math"
	"github.com/mmp/vice/platform"
	"github.com/mmp/vice/renderer"
	"github.com/mmp/vice/scope"
	"github.com/mmp/vice/sim"
	"github.com/mmp/vice/wx"

	"github.com/AllenDang/cimgui-go/imgui"
)

// Scope is the tower view. Its exported fields are the user's settings, which
// are saved.
type Scope struct {
	DatablockFontSize int
	StatusFontSize    int
	Brightness        float32 // of the photo
	HideDatablocks    bool
	HideType          bool
	ShowTaxiwayNames  bool
	ShowSpotNames     bool
	FullMETAR         bool

	// The view: center is the surface point in the middle of the map area,
	// scale is in pixels per foot and rotation is clockwise in degrees. A
	// zero scale fits the whole airport.
	center   ground.Point
	scale    float32
	rotation float32

	background *background

	// toggled has the aircraft whose datablocks were clicked on or off, and
	// offsets where datablocks were dragged to, relative to the aircraft.
	toggled  map[av.ADSBCallsign]bool
	offsets  map[av.ADSBCallsign][2]float32
	dragging av.ADSBCallsign

	flightPlans []*flightPlanEditor
	commandLine commandLine
}

const (
	defaultFontSize    = 15
	defaultBrightness  = .8
	flightPlanFontSize = 14
)

func NewScope() *Scope {
	return &Scope{DatablockFontSize: defaultFontSize, StatusFontSize: defaultFontSize, Brightness: defaultBrightness}
}

func (s *Scope) Activate(r renderer.Renderer, p platform.Platform, lg *log.Logger) {
	if s.DatablockFontSize <= 0 {
		s.DatablockFontSize = defaultFontSize
	}
	if s.StatusFontSize <= 0 {
		s.StatusFontSize = defaultFontSize
	}
	if s.Brightness <= 0 {
		s.Brightness = defaultBrightness
	}
}

func (s *Scope) LoadedSim(c *client.ControlClient, p platform.Platform, lg *log.Logger) { s.reset() }

func (s *Scope) ResetSim(c *client.ControlClient, p platform.Platform, lg *log.Logger) { s.reset() }

func (s *Scope) reset() {
	s.scale = 0
	s.toggled = make(map[av.ADSBCallsign]bool)
	s.offsets = make(map[av.ADSBCallsign][2]float32)
	s.dragging = ""
	s.flightPlans = nil
	s.commandLine = commandLine{}
}

func (s *Scope) DisplayName() string { return "Tower Cab" }

func (s *Scope) DrawUI(p platform.Platform, config *platform.Config) {
	fontSize := func(label string, size *int) {
		v := int32(*size)
		if imgui.SliderInt(label, &v, 8, 24) {
			*size = int(v)
		}
	}
	checkbox := func(label string, hide *bool) {
		if show := !*hide; imgui.Checkbox(label, &show) {
			*hide = !show
		}
	}
	checkbox("Show data blocks", &s.HideDatablocks)
	checkbox("Show aircraft type in data block", &s.HideType)
	imgui.Checkbox("Show full METAR", &s.FullMETAR)
	imgui.Checkbox("Show taxiway names", &s.ShowTaxiwayNames)
	imgui.Checkbox("Show parking spot names", &s.ShowSpotNames)
	fontSize("Data block font size", &s.DatablockFontSize)
	fontSize("Status text font size", &s.StatusFontSize)
	imgui.SliderFloatV("Background image brightness", &s.Brightness, .1, 1, "%.1f", 0)
}

var (
	// Without a photo the pavement is drawn.
	grassColor       = renderer.RGB{R: .07, G: .12, B: .08}
	taxiwayColor     = renderer.RGB{R: .27, G: .28, B: .30}
	rampColor        = renderer.RGB{R: .20, G: .21, B: .22}
	runwayColor      = renderer.RGB{R: .13, G: .13, B: .14}
	runwayEdgeColor  = renderer.RGB{R: .75, G: .75, B: .75}
	holdLineColor    = renderer.RGB{R: .99, G: .72, B: .22}
	taxiwayNameColor = renderer.RGB{R: .98, G: .82, B: .25}
	spotNameColor    = renderer.RGB{R: .85, G: .88, B: .9}

	aircraftColor       = renderer.RGB{R: 1, G: 1, B: 1}
	aircraftShadowColor = renderer.RGB{R: .1, G: .1, B: .1}
	datablockColor      = renderer.RGB{R: 0, G: .87, B: 0}
)

// Widths in feet of the pavement; the maps don't have them.
const (
	runwayWidth  = 130
	taxiwayWidth = 60
	rampWidth    = 40
)

func (s *Scope) Draw(ctx *scope.Context, cb *renderer.CommandBuffer) {
	gc := ctx.Client.State.Ground
	if gc == nil {
		return
	}
	cb.ClearRGB(grassColor)
	if s.background == nil || s.background.airport != gc.Airport {
		if s.background != nil {
			s.background.destroy(ctx.Renderer)
		}
		s.background = loadBackground(gc.Airport, ctx.Lg)
	}

	tracks := ctx.Client.State.GroundTracks
	width, height := ctx.DrawExtent.Width(), ctx.DrawExtent.Height()
	s.updateView(ctx, gc.Map, width, height)
	rotate := math.Rotator2f(s.rotation)
	toWindow := func(p ground.Point) [2]float32 {
		v := rotate(math.Scale2f(math.Sub2f(p, s.center), s.scale))
		return [2]float32{width/2 + v[0], height/2 + v[1]}
	}

	ctx.SetWindowCoordinateMatrices(cb)
	s.background.draw(ctx.Renderer, gc.Map, toWindow, s.Brightness, cb)

	triangles := renderer.GetColoredTrianglesDrawBuilder()
	defer renderer.ReturnColoredTrianglesDrawBuilder(triangles)
	lines := renderer.GetColoredLinesDrawBuilder()
	defer renderer.ReturnColoredLinesDrawBuilder(lines)

	text := beginLabels(gui.GetFont(gui.Fonts.RobotoMono, s.DatablockFontSize))
	if !s.background.complete() {
		s.drawPavement(gc.Map, toWindow, triangles, lines)
	}
	s.drawNames(gc.Map, toWindow, text)
	s.drawAircraft(ctx, tracks, toWindow, triangles, lines, text)
	text.end()

	s.drawStatus(ctx, gc.Airport, width, height)

	// The leader lines go under the aircraft.
	cb.LineWidth(1, ctx.DPIScale)
	lines.GenerateCommands(cb)
	triangles.GenerateCommands(cb)

	s.drawFlightPlans(ctx, tracks)
	s.drawCommandLine(ctx)
}

// updateView applies the mouse's panning, zooming and rotating, which are as
// in CRC: dragging with the right button pans, the wheel zooms, at the mouse
// if Alt is held, and rotates if Shift is. Ctrl+Home resets the view.
func (s *Scope) updateView(ctx *scope.Context, ap *ground.Airport, width, height float32) {
	io := imgui.CurrentIO()
	if ctx.Keyboard != nil && io.KeyCtrl() && ctx.Keyboard.WasPressed(imgui.KeyHome) {
		s.scale = 0
	}
	if s.scale == 0 {
		b := ap.Bounds()
		s.center = b.Center()
		s.rotation = 0
		s.scale = 0.88 * min(width/max(b.Width(), 1), height/max(b.Height(), 1))
	}
	if ctx.Mouse == nil {
		return
	}
	// toSurface returns the distance on the surface of a distance in pixels.
	toSurface := func(v [2]float32) [2]float32 {
		return math.Scale2f(math.Rotator2f(-s.rotation)(v), 1/s.scale)
	}
	if ctx.Mouse.Dragging[platform.MouseButtonSecondary] {
		s.center = math.Sub2f(s.center, toSurface(ctx.Mouse.DragDelta))
	}
	wheel := ctx.Mouse.Wheel[1]
	if io.KeyShift() {
		// Some systems turn the wheel sideways for Shift.
		s.rotation = math.Mod(s.rotation+5*(wheel+ctx.Mouse.Wheel[0]), 360)
	} else if wheel != 0 {
		offset := [2]float32{ctx.Mouse.Pos[0] - width/2, ctx.Mouse.Pos[1] - height/2}
		at := math.Add2f(s.center, toSurface(offset))
		s.scale = math.Clamp(s.scale*float32(gomath.Pow(1.15, float64(-wheel))), 0.02, 8)
		if io.KeyAlt() {
			// The point under the mouse stays where it is.
			s.center = math.Sub2f(at, toSurface(offset))
		}
	}
}

// strip draws a strip of pavement along the points.
func strip(points []ground.Point, widthFeet, minPixels, scale float32, toWindow func(ground.Point) [2]float32,
	td *renderer.ColoredTrianglesDrawBuilder, color renderer.RGB, roundEnds bool) {
	half := max(widthFeet*scale, minPixels) / 2
	for i := range points {
		p := toWindow(points[i])
		if roundEnds || i > 0 && i < len(points)-1 {
			td.AddCircle(p, half, 16, color)
		}
		if i == 0 {
			continue
		}
		prev := toWindow(points[i-1])
		if math.Distance2f(p, prev) < .01 {
			continue
		}
		v := math.Scale2f(math.Normalize2f(math.Sub2f(p, prev)), half)
		n := [2]float32{-v[1], v[0]}
		td.AddQuad(math.Add2f(prev, n), math.Add2f(p, n), math.Sub2f(p, n), math.Sub2f(prev, n), color)
	}
}

// drawPavement draws the airport from its map.
func (s *Scope) drawPavement(ap *ground.Airport, toWindow func(ground.Point) [2]float32,
	td *renderer.ColoredTrianglesDrawBuilder, ld *renderer.ColoredLinesDrawBuilder) {
	for _, e := range ap.Edges {
		if e.Way == "" {
			strip([]ground.Point{ap.Nodes[e.Nodes[0]].Location, ap.Nodes[e.Nodes[1]].Location}, rampWidth, 2,
				s.scale, toWindow, td, rampColor, true)
		}
	}
	for _, spot := range ap.ParkingSpots() {
		td.AddCircle(toWindow(spot.Location), max(45*s.scale, 3), 20, rampColor)
	}
	for _, twy := range ap.Taxiways {
		strip(twy.Points, taxiwayWidth, 3, s.scale, toWindow, td, taxiwayColor, true)
	}
	for _, rwy := range ap.Runways {
		strip(rwy.Points, runwayWidth+12, 6, s.scale, toWindow, td, runwayEdgeColor, false)
		strip(rwy.Points, runwayWidth, 4, s.scale, toWindow, td, runwayColor, false)
		for i := range len(rwy.Points) - 1 {
			ld.AddDashedLine(toWindow(rwy.Points[i]), toWindow(rwy.Points[i+1]), max(120*s.scale, 4),
				max(200*s.scale, 8), runwayEdgeColor)
		}
	}

	for _, h := range ap.HoldLines() {
		along := math.Rotator2f(s.rotation)(h.Direction)
		at, v := toWindow(h.Location), math.Scale2f(along, max(taxiwayWidth*s.scale/2, 4))
		n := [2]float32{-v[1], v[0]}
		thick := math.Scale2f(along, max(5*s.scale, 1))
		td.AddQuad(math.Add2f(at, n), math.Add2f(math.Add2f(at, n), thick), math.Add2f(math.Sub2f(at, n), thick),
			math.Sub2f(at, n), holdLineColor)
	}
}

// drawNames writes the names of the taxiways and parking spots, if they are
// turned on.
func (s *Scope) drawNames(ap *ground.Airport, toWindow func(ground.Point) [2]float32, text *labels) {
	if s.ShowTaxiwayNames {
		for _, twy := range ap.Taxiways {
			text.center(twy.Name, toWindow(taxiwayLabel(ap, twy)), taxiwayNameColor, renderer.RGB{}, .8)
		}
	}
	if s.ShowSpotNames {
		for _, spot := range ap.ParkingSpots() {
			text.center(spot.Name, toWindow(spot.Location), spotNameColor, renderer.RGB{}, .6)
		}
	}
}

// taxiwayLabel returns where to write a taxiway's name: in the middle of it,
// or for a long one in the middle of its longest stretch without junctions,
// so that it isn't where the name of another one is.
func taxiwayLabel(ap *ground.Airport, twy ground.Taxiway) ground.Point {
	best, bestLength := twy.Points[len(twy.Points)/2], float32(0)
	for _, e := range ap.Edges {
		if e.Way == twy.Name && e.Length > bestLength {
			best = math.Mid2f(ap.Nodes[e.Nodes[0]].Location, ap.Nodes[e.Nodes[1]].Location)
			bestLength = e.Length
		}
	}
	return best
}

// The outlines of aircraft seen from above, as convex polygons: the nose is at
// +y and the aircraft is one unit long. Each is mirrored to the other side.
var (
	fuselage = [][][2]float32{
		{{0, .5}, {.022, .47}, {.04, .41}, {.045, .34}, {.045, -.2}, {0, -.2}},
		{{0, -.2}, {.045, -.2}, {.03, -.38}, {.012, -.49}, {0, -.5}},
	}
	jetShape = append([][][2]float32{
		{{.03, .14}, {.47, -.15}, {.48, -.2}, {.44, -.2}, {.03, -.07}}, // wing
		{{.14, .14}, {.2, .14}, {.2, 0}, {.14, 0}},                     // engine
		{{.01, -.34}, {.19, -.45}, {.19, -.49}, {.01, -.455}},          // tail
	}, fuselage...)
	smallJetShape = append([][][2]float32{
		{{.03, .08}, {.45, -.1}, {.46, -.15}, {.03, -.1}},
		{{.05, -.16}, {.11, -.16}, {.11, -.31}, {.05, -.31}},
		{{.01, -.37}, {.19, -.45}, {.19, -.49}, {.01, -.465}},
	}, fuselage...)
	twinPropShape = append([][][2]float32{
		{{.03, .15}, {.58, .09}, {.58, .02}, {.03, -.01}},
		{{.15, .27}, {.21, .27}, {.21, .02}, {.15, .02}},
		{{.09, .245}, {.27, .245}, {.27, .255}, {.09, .255}},
		{{.01, -.35}, {.21, -.4}, {.21, -.46}, {.01, -.46}},
	}, fuselage...)
	propShape = append([][][2]float32{
		{{0, .22}, {.6, .19}, {.64, .13}, {.6, .06}, {0, .03}},
		{{0, .49}, {.13, .49}, {.13, .505}, {0, .505}},
		{{.01, -.35}, {.21, -.38}, {.21, -.46}, {.01, -.46}},
	}, fuselage...)
)

// aircraftShape returns the outline of a type of aircraft and roughly how
// long in feet it is.
func aircraftShape(gt *sim.GroundTrack) ([][][2]float32, float32) {
	engine := db.DB.AircraftPerformance[gt.AircraftType].Engine
	if engine.AircraftType != "J" {
		if engine.Number > 1 {
			if gt.WeightClass == "L" {
				return twinPropShape, 75
			}
			return twinPropShape, 42
		}
		return propShape, 29
	}
	switch gt.WeightClass {
	case "H", "J":
		return jetShape, 200
	case "L", "B757":
		return jetShape, 105
	case "S+":
		return smallJetShape, 75
	default:
		return smallJetShape, 52
	}
}

func drawShape(shape [][][2]float32, at [2]float32, size, heading float32, color renderer.RGB,
	td *renderer.ColoredTrianglesDrawBuilder) {
	rotate := math.Rotator2f(heading)
	for _, side := range []float32{-1, 1} {
		for _, polygon := range shape {
			vertex := func(i int) [2]float32 {
				return math.Add2f(at, rotate([2]float32{side * polygon[i][0] * size, polygon[i][1] * size}))
			}
			for i := 2; i < len(polygon); i++ {
				td.AddTriangle(vertex(0), vertex(i-1), vertex(i), color)
			}
		}
	}
}

// drawAircraft draws the aircraft and their datablocks, and handles clicks on
// them: a click on an aircraft turns its datablock on or off, a Ctrl+click
// opens its flight plan, and datablocks can be dragged.
func (s *Scope) drawAircraft(ctx *scope.Context, tracks []sim.GroundTrack, toWindow func(ground.Point) [2]float32,
	td *renderer.ColoredTrianglesDrawBuilder, ld *renderer.ColoredLinesDrawBuilder, text *labels) {
	// Aircraft can still be seen and clicked when zoomed out.
	minSize := 1.3 * text.height

	click := ctx.Mouse != nil && ctx.Mouse.Clicked[platform.MouseButtonPrimary]
	if ctx.Mouse == nil || !ctx.Mouse.Down[platform.MouseButtonPrimary] {
		s.dragging = ""
	}
	onAircraft, onDatablock := av.ADSBCallsign(""), av.ADSBCallsign("")
	for i := range tracks {
		gt := &tracks[i]
		at := toWindow(gt.Location)
		shape, length := aircraftShape(gt)
		size := max(length*s.scale, minSize)
		heading := float32(gt.Heading) + s.rotation
		drawShape(shape, math.Add2f(at, [2]float32{.03 * size, -.03 * size}), size, heading, aircraftShadowColor, td)
		drawShape(shape, at, size, heading, aircraftColor, td)
		if click && math.Distance2f(ctx.Mouse.Pos, at) < size/2 {
			onAircraft = gt.ADSBCallsign
		}

		if s.HideDatablocks != s.toggled[gt.ADSBCallsign] {
			continue
		}
		if s.dragging == gt.ADSBCallsign {
			s.offsets[gt.ADSBCallsign] = math.Add2f(s.offset(gt.ADSBCallsign, text), ctx.Mouse.DragDelta)
		}
		datablock := string(gt.ADSBCallsign)
		if !s.HideType {
			datablock += "\n" + gt.AircraftType
		}
		// The offset is that of the lower-left corner.
		sz := text.size(datablock)
		p0 := math.Add2f(at, s.offset(gt.ADSBCallsign, text))
		box := math.Extent2D{P0: p0, P1: math.Add2f(p0, sz)}
		ld.AddLine(at, box.ClosestPointInBox(at), datablockColor)
		text.add(datablock, [2]float32{box.P0[0], box.P1[1]}, datablockColor, renderer.RGB{}, .6)
		if click && box.Inside(ctx.Mouse.Pos) {
			onDatablock = gt.ADSBCallsign
		}
	}

	switch {
	case !click:
	case imgui.CurrentIO().KeyCtrl():
		if onAircraft == "" {
			onAircraft = onDatablock
		}
		if onAircraft != "" {
			s.toggleFlightPlan(onAircraft)
		}
	case onDatablock != "":
		s.dragging = onDatablock
	case onAircraft != "":
		s.toggled[onAircraft] = !s.toggled[onAircraft]
	}
}

// offset returns where an aircraft's datablock is relative to it: to the
// northeast unless it was dragged.
func (s *Scope) offset(callsign av.ADSBCallsign, text *labels) [2]float32 {
	if v, ok := s.offsets[callsign]; ok {
		return v
	}
	return [2]float32{2 * text.height, 2 * text.height}
}

// weatherColor returns the color that CRC writes a METAR in: green for VFR,
// blue for marginal VFR, red for IFR and pink for low IFR.
func weatherColor(m wx.METAR) renderer.RGB {
	vis, err := m.Visibility()
	if err != nil {
		vis = 10
	}
	ceiling, ok := m.Ceiling()
	if !ok {
		ceiling = 99999
	}
	switch {
	case ceiling < 500 || vis < 1:
		return renderer.RGB{R: 1, G: .4, B: 1}
	case ceiling < 1000 || vis < 3:
		return renderer.RGB{R: 1, G: .15, B: .15}
	case ceiling <= 3000 || vis <= 5:
		return renderer.RGB{R: .35, G: .6, B: 1}
	default:
		return datablockColor
	}
}

// windAndAltimeter returns the parts of a METAR that the status line has,
// e.g. "08006KT  30.02".
func windAndAltimeter(m wx.METAR) string {
	alt := fmt.Sprintf("%.2f", m.Altimeter_inHg())
	for f := range strings.FieldsSeq(m.Observation()) {
		if strings.HasSuffix(f, "KT") {
			return f + "  " + alt
		}
	}
	return alt
}

// drawStatus draws the line along the top with the time and the weather. A
// click on the weather switches between its short form and the whole METAR.
func (s *Scope) drawStatus(ctx *scope.Context, airport av.ICAOAirportCode, width, height float32) {
	text := beginLabels(gui.GetFont(gui.Fonts.RobotoMono, s.StatusFontSize))
	defer text.end()

	text.fill([2]float32{0, height}, [2]float32{width, height - 1.2*text.height}, renderer.RGB{}, .75)
	p := [2]float32{.5 * text.height, height - .1*text.height}
	now := ctx.InterpolatedSimTime.Time().UTC().Format("1504/05")
	text.add(now, p, datablockColor, renderer.RGB{}, 0)
	p[0] += text.size(now)[0] + 2*text.height

	m, ok := ctx.Client.State.METAR[airport]
	if !ok {
		return
	}
	weather := windAndAltimeter(m)
	if s.FullMETAR {
		weather = strings.TrimPrefix(m.Observation(), "METAR ")
	}
	text.add(weather, p, weatherColor(m), renderer.RGB{}, 0)
	sz := text.size(weather)
	box := math.Extent2D{P0: [2]float32{p[0], p[1] - sz[1]}, P1: [2]float32{p[0] + sz[0], p[1]}}
	if ctx.Mouse != nil && ctx.Mouse.Clicked[platform.MouseButtonPrimary] && box.Inside(ctx.Mouse.Pos) {
		s.FullMETAR = !s.FullMETAR
	}
}
