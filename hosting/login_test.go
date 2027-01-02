// hosting/login_test.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package hosting

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// makeVATSIM returns a VATSIM for the sandbox with a key of its own.
func makeVATSIM(t *testing.T) *VATSIM {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	v, err := NewVATSIM(VATSIMConfig{URL: vatsimSandboxURL, ClientID: "1", ClientSecret: "s"}, key,
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestTokens(t *testing.T) {
	v := makeVATSIM(t)
	sign := func(v *VATSIM, rating string) string {
		token, err := v.sign(User{ID: "1", Name: "Kennedy Steve", rating: rating})
		if err != nil {
			t.Fatal(err)
		}
		return token
	}

	for rating, want := range map[string]struct{ allowed, staff bool }{
		"SUS": {false, false}, "": {false, false}, "OBS": {true, false}, "C1": {true, false}, "I1": {true, true},
	} {
		user, _, err := v.Check(t.Context(), sign(v, rating))
		if !want.allowed {
			if !errors.As(err, new(NotAllowedError)) {
				t.Errorf("%q: %v", rating, err)
			}
		} else if err != nil || user.ID != "1" || user.Staff != want.staff {
			t.Errorf("%q: %+v, %v", rating, user, err)
		}
	}

	staff, student := sign(v, "I1"), sign(v, "S1")
	contents, sig, _ := strings.Cut(staff, ".")
	studentContents, studentSig, _ := strings.Cut(student, ".")
	for _, bad := range []string{"", ".", "x", contents, contents + ".", contents + "." + studentSig,
		studentContents + "." + sig, sign(makeVATSIM(t), "I1")} {
		if _, _, err := v.Check(t.Context(), bad); !errors.Is(err, ErrLoginNeeded) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestRoster(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"data": [
			{"cid": 1, "membership": "home", "roles": []},
			{"cid": 2, "membership": "visit", "roles": [{"facility": "ZMA", "role": "INS"}]},
			{"cid": 3, "membership": "home", "roles": [{"facility": "ZJX", "role": "MTR"}]},
			{"cid": 4, "membership": "home", "roles": [{"facility": "ZJX", "role": "ATM"}, {"facility": "ZJX", "role": "INS"}]},
			{"cid": 5, "membership": "home", "roles": [{"facility": "ZJX", "role": "WM"}]}]}`)
	}))
	defer srv.Close()
	v := makeVATSIM(t)
	v.config.URL, v.config.Staff, v.roster.url = vatsimURL, []string{"5", "6"}, srv.URL

	for id, want := range map[string]User{
		"1": {Position: "Home Controller"},
		"2": {Position: "Visiting Controller"},
		"3": {Position: "Mentor", Staff: true},
		"4": {Position: "Instructor", Staff: true},
		"5": {Position: "Home Controller", Staff: true},
	} {
		user := User{ID: id}
		if err := v.checkRoster(t.Context(), &user); err != nil || user.Position != want.Position || user.Staff != want.Staff {
			t.Errorf("%+v, %v", user, err)
		}
	}
	if err := v.checkRoster(t.Context(), &User{ID: "6"}); !errors.As(err, new(NotAllowedError)) {
		t.Errorf("not on the roster: %v", err)
	}
}

// useConfigDir has the package keep its login in an empty directory.
func useConfigDir(t *testing.T) {
	dir := t.TempDir()
	for _, v := range []string{"APPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(v, dir)
	}
}

// fakeBrowser logs in with the given code.
func fakeBrowser(t *testing.T, code string) func(string) error {
	return func(link string) error {
		u, err := url.Parse(link)
		if err != nil {
			return err
		}
		get := func(state string) int {
			resp, err := http.Get(loginRedirect + "?" + url.Values{"code": {code}, "state": {state}}.Encode())
			if err != nil {
				t.Error(err)
				return 0
			}
			resp.Body.Close()
			return resp.StatusCode
		}
		if s := get("guess"); s != http.StatusNotFound {
			t.Errorf("wrong state: status %d", s)
		}
		go get(u.Query().Get("state"))
		return nil
	}
}

func TestLogin(t *testing.T) {
	useConfigDir(t)
	address := startRelay(t)
	if _, err := CheckLogin(t.Context(), address); !errors.Is(err, ErrLoginNeeded) {
		t.Fatalf("no login: %v", err)
	}
	if _, err := Login(t.Context(), address, false, fakeBrowser(t, "stranger")); !errors.As(err, new(NotAllowedError)) {
		t.Errorf("stranger: %v", err)
	}
	pass, err := Login(t.Context(), address, false, fakeBrowser(t, "ok1"))
	if err != nil || pass.User.ID != "ok1" || !pass.MayStartSessions() {
		t.Fatalf("%+v, %v", pass, err)
	}

	// Each check can bring a new token.
	for _, want := range []string{"ok1+", "ok1++"} {
		if _, err := CheckLogin(t.Context(), address); err != nil {
			t.Fatal(err)
		}
		if l := loadLogin(); l == nil || l.Token != want {
			t.Errorf("saved %+v, want token %s", l, want)
		}
	}

	(&savedLogin{Token: "ok student"}).save()
	if pass, err := CheckLogin(t.Context(), address); err != nil || pass.MayStartSessions() {
		t.Errorf("student: %+v, %v", pass, err)
	}
	(&savedLogin{Token: "expired", Pass: Pass{Checked: time.Now()}}).save()
	if _, err := CheckLogin(t.Context(), address); !errors.Is(err, ErrLoginNeeded) || loadLogin() != nil {
		t.Errorf("expired: %v, still saved: %v", err, loadLogin() != nil)
	}
}

// If the relay is down, a check from the last day counts.
func TestCheckLoginRelayDown(t *testing.T) {
	useConfigDir(t)
	for _, tc := range []struct {
		age time.Duration
		ok  bool
	}{{time.Hour, true}, {25 * time.Hour, false}, {-time.Hour, false}} {
		(&savedLogin{Token: "ok", Pass: Pass{User: User{Staff: true}, Checked: time.Now().Add(-tc.age)}}).save()
		pass, err := CheckLogin(t.Context(), "127.0.0.1:1")
		if (err == nil) != tc.ok || pass.User.Staff != tc.ok {
			t.Errorf("checked %v ago: %+v, %v", tc.age, pass, err)
		}
		if loadLogin() == nil {
			t.Errorf("checked %v ago: lost the login", tc.age)
		}
	}
}

func TestLoginCanceled(t *testing.T) {
	useConfigDir(t)
	address := startRelay(t)
	ctx, cancel := context.WithCancel(t.Context())
	_, err := Login(ctx, address, false, func(string) error { cancel(); return nil })
	if !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	// The next one can start right away.
	if _, err := Login(t.Context(), address, true, fakeBrowser(t, "ok")); err != nil {
		t.Error(err)
	}
}

func TestParseVATSIMConfig(t *testing.T) {
	c, err := ParseVATSIMConfig([]byte("\ufeff# comment\r\nVATSIM_URL=https://auth.vatsim.net/\r\n\r\n" +
		"VATSIM_CLIENT_ID = 12\r\nVATSIM_CLIENT_SECRET=\"a=b#c\"\r\nVATSIM_STAFF=1, 2,3\r\n"))
	if err != nil || c.URL != vatsimURL || c.ClientID != "12" || c.ClientSecret != "a=b#c" ||
		strings.Join(c.Staff, " ") != "1 2 3" {
		t.Errorf("%+v, %v", c, err)
	}
	for _, bad := range []string{"my-secret", "VATSIM_CLIENTID=1"} {
		if _, err := ParseVATSIMConfig([]byte(bad)); err == nil || strings.Contains(err.Error(), "my-secret") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}
