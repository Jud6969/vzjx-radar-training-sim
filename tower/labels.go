// tower/labels.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package tower

import (
	"github.com/mmp/vice/gui"
	"github.com/mmp/vice/math"
	"github.com/mmp/vice/renderer"

	"github.com/AllenDang/cimgui-go/imgui"
)

// labels draws text on the view, above what the renderer draws and below the
// windows. Its positions are the scope's window coordinates, with y upward.
type labels struct {
	list   *imgui.DrawList
	origin imgui.Vec2 // the scope's (0,0) on the screen
	height float32    // of a line of text
}

// beginLabels returns the labels of a frame drawn with the given font. The
// caller must call end on them.
func beginLabels(font *gui.Font) *labels {
	gui.PushFont(font)
	viewport := imgui.MainViewport()
	pos, size := viewport.Pos(), viewport.Size()
	return &labels{
		list:   imgui.BackgroundDrawListV(viewport),
		origin: imgui.Vec2{X: pos.X, Y: pos.Y + size.Y},
		height: imgui.TextLineHeight(),
	}
}

func (l *labels) end() { gui.PopFont() }

func (l *labels) size(text string) [2]float32 {
	sz := imgui.CalcTextSizeV(text, false, -1)
	return [2]float32{sz.X, sz.Y}
}

func (l *labels) screen(p [2]float32) imgui.Vec2 {
	return imgui.Vec2{X: math.Floor(l.origin.X + p[0]), Y: math.Floor(l.origin.Y - p[1])}
}

func rgba(c renderer.RGB, alpha float32) uint32 {
	return imgui.ColorU32Vec4(imgui.Vec4{X: c.R, Y: c.G, Z: c.B, W: alpha})
}

// fill fills the rectangle with the given upper-left and lower-right corners.
func (l *labels) fill(p0, p1 [2]float32, color renderer.RGB, opacity float32) {
	l.list.AddRectFilledV(l.screen(p0), l.screen(p1), rgba(color, opacity), 0, imgui.DrawFlagsNone)
}

// add draws the text with its upper-left corner at p, over a background of
// the given opacity.
func (l *labels) add(text string, p [2]float32, color, background renderer.RGB, opacity float32) {
	if opacity > 0 {
		const border = 2
		sz := l.size(text)
		l.fill([2]float32{p[0] - border, p[1]}, [2]float32{p[0] + sz[0] + border, p[1] - sz[1]}, background, opacity)
	}
	l.list.AddTextVec2(l.screen(p), rgba(color, 1), text)
}

// center draws the text centered at p.
func (l *labels) center(text string, p [2]float32, color, background renderer.RGB, opacity float32) {
	sz := l.size(text)
	l.add(text, [2]float32{p[0] - sz[0]/2, p[1] + sz[1]/2}, color, background, opacity)
}
