// cmd/vice/login.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package main

import (
	"context"
	"errors"
	"time"

	"github.com/mmp/vice/gui"
	"github.com/mmp/vice/hosting"
	"github.com/mmp/vice/log"
	"github.com/mmp/vice/platform"
	"github.com/mmp/vice/renderer"
	"github.com/mmp/vice/util"

	"github.com/AllenDang/cimgui-go/imgui"
	"github.com/pkg/browser"
)

// logIn shows the login window until the user has logged in to VATSIM with an
// account that may use the program, and returns what they may do. It returns
// nil if they quit instead. With otherAccount, VATSIM asks which account to use
// even if the browser is logged in there.
func logIn(relayAddress string, otherAccount bool, p platform.Platform, r renderer.Renderer,
	lg *log.Logger) *hosting.Pass {
	c := &LoginModalClient{relayAddress: relayAddress, otherAccount: otherAccount, lg: lg, cancel: func() {}}
	d := gui.NewModalDialog(c, p)
	gui.RunDialogEventLoop(p, ui.font, d, func() bool {
		// Clear what was there before, such as the radar after logging out.
		cb := renderer.GetCommandBuffer(lg)
		defer renderer.ReturnCommandBuffer(cb)
		cb.ClearRGB(renderer.RGB{})
		r.RenderCommandBuffer(cb)
		return d.Closed() || p.ShouldStop()
	})
	c.cancel()
	if !d.Closed() {
		return nil
	}
	return c.pass
}

// loggedInAs describes the user who is logged in.
func loggedInAs() string {
	return "Logged in as " + ui.user.Name + " (" + ui.user.ID + ")" +
		util.Select(ui.user.Staff, ", Training Staff", "")
}

// leaveSession sets flag, which is ui.quit or ui.logOut, after asking the user
// if that is the end of a session that matters.
func leaveSession(title string, flag *bool, ask bool, p platform.Platform) {
	if !ask {
		*flag = true
		return
	}
	uiShowModalDialog(gui.NewModalDialog(&YesOrNoModalClient{
		title: title,
		query: "This closes the session you are in. If you are hosting it, it ends for everyone.",
		ok:    func() { *flag = true },
	}, p), true)
}

type loginState int

const (
	loginChecking  loginState = iota // the saved login
	loginNeeded                      // waiting for a click on "Log in"
	loginInBrowser                   // waiting for the user to log in there
	loginCanceling                   // until the login in the browser ends
	loginRefused                     // the account may not use the program
	loginFailed                      // e.g. since the relay is down
)

type loginResult struct {
	pass hosting.Pass
	err  error
}

// LoginModalClient is the login window.
type LoginModalClient struct {
	relayAddress string
	otherAccount bool
	lg           *log.Logger
	state        loginState
	err          error // for loginNeeded, loginRefused, and loginFailed; may be nil
	cancel       context.CancelFunc
	result       chan loginResult
	pass         *hosting.Pass
}

func (l *LoginModalClient) Title() string { return "vZJX Radar Training Sim" }

func (l *LoginModalClient) Opening() { l.check() }

// check checks the roles of the user who last logged in.
func (l *LoginModalClient) check() {
	l.run(loginChecking, 45*time.Second, func(ctx context.Context) (hosting.Pass, error) {
		return hosting.CheckLogin(ctx, l.relayAddress)
	})
}

func (l *LoginModalClient) logIn(otherAccount bool) {
	l.run(loginInBrowser, 10*time.Minute, func(ctx context.Context) (hosting.Pass, error) {
		return hosting.Login(ctx, l.relayAddress, otherAccount, browser.OpenURL)
	})
}

func (l *LoginModalClient) run(state loginState, timeout time.Duration,
	f func(context.Context) (hosting.Pass, error)) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	result := make(chan loginResult, 1)
	l.state, l.err, l.cancel, l.result = state, nil, cancel, result
	go func() {
		defer l.lg.CatchAndReportCrash()
		pass, err := f(ctx)
		result <- loginResult{pass, err}
	}()
}

// update goes to the next state if the check or the login is done.
func (l *LoginModalClient) update() {
	var r loginResult
	select {
	case r = <-l.result:
	default:
		return
	}
	l.cancel()

	canceled := l.state == loginCanceling
	l.err = r.err
	switch {
	case r.err == nil:
		l.pass = &r.pass
		l.lg.Info("logged in", "staff", r.pass.User.Staff)
	case canceled, errors.Is(r.err, hosting.ErrLoginNeeded):
		l.state, l.err = loginNeeded, nil
	case errors.As(r.err, new(hosting.NotAllowedError)):
		l.state = loginRefused
	case l.state == loginChecking:
		l.state = loginFailed
	default:
		l.state = loginNeeded
	}
}

func (l *LoginModalClient) Buttons() []gui.DialogButton {
	quit := gui.DialogButton{Text: "Quit"} // closes the window without a pass
	again := func(text string, f func()) gui.DialogButton {
		return gui.DialogButton{Text: text, Action: func() bool { f(); return false }}
	}

	if l.pass != nil {
		return []gui.DialogButton{quit, {Text: "Continue"}}
	}
	switch l.state {
	case loginNeeded:
		return []gui.DialogButton{quit, again("Log in with VATSIM", func() { l.logIn(l.otherAccount) })}
	case loginInBrowser:
		return []gui.DialogButton{quit, again("Cancel", func() {
			l.cancel()
			l.state = loginCanceling
		})}
	case loginRefused:
		return []gui.DialogButton{quit, again("Try another account", func() { l.logIn(true) })}
	case loginFailed:
		return []gui.DialogButton{quit, again("Try again", l.check)}
	default:
		return []gui.DialogButton{quit}
	}
}

func (l *LoginModalClient) Draw() int {
	if l.pass == nil {
		l.update()
	}
	if l.pass != nil {
		return 1 // go on without waiting for a click
	}

	imgui.Text("You must be a vZJX home or visiting controller to use this software.")
	imgui.Text("You must be part of the vZJX Training Staff to start a session, solo or multi-controller.")
	imgui.Text("")

	if l.err != nil {
		imgui.PushStyleColorVec4(imgui.ColText, imgui.Vec4{1, .5, .5, 1})
		imgui.Text(l.err.Error())
		imgui.PopStyleColor()
	}
	switch l.state {
	case loginChecking:
		imgui.Text("Checking your VATSIM login...")
	case loginNeeded:
		imgui.Text("Log in with your VATSIM account to continue.")
	case loginInBrowser:
		imgui.Text("Log in with VATSIM in your browser, then come back here.")
	case loginCanceling:
		imgui.Text("Canceling...")
	}
	return -1
}
