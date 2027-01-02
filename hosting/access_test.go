// hosting/access_test.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package hosting

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// fakeDiscord stands in for Discord, where the user has the given roles.
type fakeDiscord struct {
	roles     string // JSON list; "" if the user isn't in the server
	down      bool
	signedOut bool // it accepts no saved login
	renewed   int
}

func (f *fakeDiscord) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case f.down:
		w.WriteHeader(http.StatusServiceUnavailable)
	case f.signedOut:
		w.WriteHeader(http.StatusUnauthorized)
	case r.URL.Path == "/oauth2/token":
		f.renewed++
		fmt.Fprint(w, `{"access_token": "new", "refresh_token": "r2", "expires_in": 604800}`)
	case r.URL.Path == "/oauth2/@me":
		fmt.Fprintf(w, `{"application": {"id": %q}, "user": {"id": "1", "username": "someone"}}`, DiscordClientID)
	case f.roles == "":
		w.WriteHeader(http.StatusNotFound)
	default:
		fmt.Fprintf(w, `{"roles": %s}`, f.roles)
	}
}

// startDiscord has the package use a fakeDiscord and an empty configuration
// directory.
func startDiscord(t *testing.T) *fakeDiscord {
	dir := t.TempDir()
	for _, v := range []string{"APPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(v, dir)
	}
	f := &fakeDiscord{}
	srv := httptest.NewServer(f)
	prev := discordAPI
	discordAPI = srv.URL
	t.Cleanup(func() {
		discordAPI = prev
		srv.Close()
	})
	return f
}

func saveLogin(t *testing.T, expires time.Duration, pass *Pass) {
	t.Helper()
	tokens := discordTokens{AccessToken: "a", RefreshToken: "r", Expires: time.Now().Add(expires), Pass: pass}
	if err := tokens.save(); err != nil {
		t.Fatal(err)
	}
}

func TestCheckLoginRoles(t *testing.T) {
	f := startDiscord(t)
	if _, err := CheckLogin(t.Context()); !errors.Is(err, ErrLoginNeeded) {
		t.Fatalf("no saved login: %v, want %v", err, ErrLoginNeeded)
	}

	for _, tc := range []struct {
		name, roles    string
		allowed, staff bool
	}{
		{"home", `["5", "` + homeRoleID + `"]`, true, false},
		{"visiting", `["` + visitingRoleID + `"]`, true, false},
		{"only staff", `["` + staffRoleID + `"]`, true, true},
		{"home and staff", `["` + homeRoleID + `", "` + staffRoleID + `"]`, true, true},
		{"other roles", `["5"]`, false, false},
		{"no roles", `[]`, false, false},
		{"not in the server", "", false, false},
	} {
		saveLogin(t, 72*time.Hour, nil)
		f.roles = tc.roles
		pass, err := CheckLogin(t.Context())
		if !tc.allowed {
			if !errors.As(err, new(NotAllowedError)) {
				t.Errorf("%s: %v, want a NotAllowedError", tc.name, err)
			}
			if savedLogin() != nil {
				t.Errorf("%s: kept a login that can't be used", tc.name)
			}
			continue
		}
		if err != nil || pass.Staff != tc.staff || pass.MayStartSessions() != tc.staff || pass.Name != "someone" {
			t.Errorf("%s: %+v, %v", tc.name, pass, err)
		}
	}
}

// If Discord is down, a check from the last day counts.
func TestCheckLoginDiscordDown(t *testing.T) {
	f := startDiscord(t)
	f.down = true
	for _, tc := range []struct {
		age     time.Duration
		expires time.Duration
		allowed bool
	}{
		{time.Hour, 72 * time.Hour, true},
		{time.Hour, time.Hour, true},  // the login has to be renewed
		{time.Hour, -time.Hour, true}, // it has expired
		{25 * time.Hour, 72 * time.Hour, false},
		{-time.Hour, 72 * time.Hour, false}, // someone changed the clock
	} {
		saveLogin(t, tc.expires, &Pass{Name: "someone", Staff: true, Checked: time.Now().Add(-tc.age)})
		pass, err := CheckLogin(t.Context())
		if tc.allowed && (err != nil || !pass.Staff) {
			t.Errorf("%+v: %+v, %v", tc, pass, err)
		} else if !tc.allowed && !errors.Is(err, errDiscordUnavailable) {
			t.Errorf("%+v: %v, want %v", tc, err, errDiscordUnavailable)
		}
		if savedLogin() == nil {
			t.Errorf("%+v: lost the login", tc)
		}
	}

	saveLogin(t, 72*time.Hour, nil)
	if _, err := CheckLogin(t.Context()); !errors.Is(err, errDiscordUnavailable) {
		t.Errorf("no earlier check: %v, want %v", err, errDiscordUnavailable)
	}
}

func TestCheckLoginRenews(t *testing.T) {
	f := startDiscord(t)
	f.roles = `["` + homeRoleID + `"]`
	saveLogin(t, time.Hour, nil)
	if _, err := CheckLogin(t.Context()); err != nil || f.renewed != 1 {
		t.Fatalf("renewed %d times: %v", f.renewed, err)
	}
	l := savedLogin()
	if l == nil || l.AccessToken != "new" || time.Until(l.Expires) < 6*24*time.Hour || l.Pass == nil {
		t.Fatalf("saved %+v", l)
	}

	// A login that Discord no longer accepts doesn't count, whatever its pass.
	f.signedOut = true
	for _, expires := range []time.Duration{72 * time.Hour, time.Hour} {
		saveLogin(t, expires, l.Pass)
		if _, err := CheckLogin(t.Context()); !errors.Is(err, ErrLoginNeeded) {
			t.Errorf("signed out: %v, want %v", err, ErrLoginNeeded)
		}
	}
}
