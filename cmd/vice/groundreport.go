// cmd/vice/groundreport.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/mmp/vice/client"
	"github.com/mmp/vice/gui"
	"github.com/mmp/vice/log"
	"github.com/mmp/vice/platform"
	"github.com/mmp/vice/sim"

	"github.com/AllenDang/cimgui-go/imgui"
)

const (
	defaultGroundSessionMinutes = 60
	maxGroundSessionMinutes     = 120
)

// groundReport is the report of a ground session. It is shown when the
// session's time is up, or when the user asks for it, and is saved on this
// computer only.
type groundReport struct {
	show    bool
	timeUp  bool // and the report was shown for it
	opened  time.Time
	text    string
	message string
}

// update shows the report when the session's time is up. The session is
// paused then, and the user can go on with it.
func (r *groundReport) update(c *client.ControlClient, minutes int, lg *log.Logger) {
	if minutes <= 0 || r.timeUp || c.State.GroundSessionTime < time.Duration(minutes)*time.Minute {
		return
	}
	r.timeUp = true
	if !c.State.Paused {
		c.ToggleSimPause()
	}
	r.open(c, lg)
}

func (r *groundReport) open(c *client.ControlClient, lg *log.Logger) {
	if r.opened.IsZero() {
		r.opened = time.Now()
	}
	r.show, r.text, r.message = true, "", "Making the report..."
	scenario, student := strings.TrimSpace(c.State.SimDescription), ui.user.Name
	c.GroundReport(func(record sim.GroundRecord, err error) {
		if err != nil {
			r.message = "The report isn't available: " + err.Error()
			return
		}
		r.text = record.Text(scenario, student, r.opened)
		dir, err := log.ConfigDir()
		if err == nil {
			dir = filepath.Join(dir, "Reports")
			err = r.save(dir)
		}
		if err != nil {
			lg.Errorf("ground report: %v", err)
			r.message = "The report could not be saved: " + err.Error()
		} else {
			r.message = "Saved on this computer in " + dir
		}
	})
}

var notInFilenameRE = regexp.MustCompile(`[^A-Za-z0-9]+`)

// save writes the report to the directory. One that is opened again during
// the same session replaces the earlier one.
func (r *groundReport) save(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	_, rest, _ := strings.Cut(r.text, "\n")
	scenario, _, _ := strings.Cut(rest, "\n")
	name := r.opened.Format("2006-01-02 1504") + " " + strings.Trim(notInFilenameRE.ReplaceAllString(scenario, " "), " ") + ".txt"
	return os.WriteFile(filepath.Join(dir, name), []byte(r.text), 0o600)
}

func (r *groundReport) draw(p platform.Platform) {
	if !r.show {
		return
	}
	display := p.DisplaySize()
	em := imgui.FontSize()
	imgui.SetNextWindowPosV(imgui.MainViewport().Center(), imgui.CondAppearing, imgui.Vec2{X: .5, Y: .5})
	imgui.SetNextWindowSizeV(imgui.Vec2{X: min(55*em, .9*display[0]), Y: min(42*em, .85*display[1])}, imgui.CondAppearing)
	if imgui.BeginV("Session Report", &r.show, imgui.WindowFlagsNoSavedSettings|imgui.WindowFlagsNoCollapse) {
		footer := 2*imgui.FrameHeightWithSpacing() + imgui.CurrentStyle().ItemSpacing().Y
		if imgui.BeginChildStrV("##report", imgui.Vec2{Y: -footer}, 0, 0) {
			gui.PushFont(gui.GetFont(gui.Fonts.RobotoMono, 14))
			imgui.PushTextWrapPos()
			imgui.TextUnformatted(r.text)
			imgui.PopTextWrapPos()
			gui.PopFont()
		}
		imgui.EndChild()

		imgui.BeginDisabledV(r.text == "")
		if imgui.Button("Save a copy for a mentor") {
			r.message = "Saved a copy in your Downloads folder"
			home, err := os.UserHomeDir()
			if err == nil {
				err = r.save(filepath.Join(home, "Downloads"))
			}
			if err != nil {
				r.message = "The copy could not be saved: " + err.Error()
			}
		}
		imgui.SameLine()
		if imgui.Button("Copy text") {
			imgui.SetClipboardText(r.text)
			r.message = "Copied"
		}
		imgui.EndDisabled()
		imgui.SameLine()
		if imgui.Button("Close") {
			r.show = false
		}
		imgui.TextUnformatted(r.message)
	}
	imgui.End()
}
