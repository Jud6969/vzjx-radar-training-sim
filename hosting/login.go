// hosting/login.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package hosting

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mmp/vice/log"
)

const (
	// VATSIM allows only this redirect, which is set for the client there.
	loginPort     = "47480"
	loginRedirect = "http://localhost:" + loginPort + "/callback"
	loginTimeout  = 5 * time.Minute

	loginFileName = "vatsim-login.json"

	// onlyStaffStartSessions is whether controllers who aren't Training Staff
	// can only join sessions and not start any, not even for themselves. The
	// relay requires Training Staff for shared ones either way.
	onlyStaffStartSessions = true

	// passLifetime is how long the last check of a login counts if the relay,
	// or a server that it asks, can't be reached.
	passLifetime = 24 * time.Hour
)

// Pass is the result of checking a user's login.
type Pass struct {
	User    User
	Checked time.Time
}

// MayStartSessions reports whether the user may start sessions, for themselves
// or for others to join. Everyone with a pass may join them.
func (p Pass) MayStartSessions() bool {
	return p.User.Staff || !onlyStaffStartSessions
}

// savedLogin is the user's last login, as vice keeps it in a file.
type savedLogin struct {
	Token string
	Pass  Pass
}

func loginFile() (string, error) {
	dir, err := log.ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, loginFileName), nil
}

func (l *savedLogin) save() error {
	path, err := loginFile()
	if err != nil {
		return err
	}
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

// loadLogin returns the last login, or nil if there is none.
func loadLogin() *savedLogin {
	path, err := loginFile()
	if err != nil {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var l savedLogin
	if json.Unmarshal(b, &l) != nil || l.Token == "" {
		return nil
	}
	return &l
}

// LogOut forgets the user's login on this PC.
func LogOut() { forgetLogin() }

func forgetLogin() {
	if path, err := loginFile(); err == nil {
		os.Remove(path)
	}
}

// CheckLogin has the relay at address check the user's last login. It returns
// ErrLoginNeeded if they have to log in, and a NotAllowedError if they may not
// use the program. After any other error it is worth trying again.
func CheckLogin(ctx context.Context, address string) (Pass, error) {
	l := loadLogin()
	if l == nil {
		return Pass{}, ErrLoginNeeded
	}
	pass, err := askForPass(ctx, address, checkRequest, l.Token)
	switch {
	case err == nil:
		return pass, nil
	case errors.Is(err, ErrLoginNeeded), errors.As(err, new(NotAllowedError)):
		forgetLogin()
	default:
		if age := time.Since(l.Pass.Checked); age >= 0 && age < passLifetime {
			return l.Pass, nil
		}
	}
	return Pass{}, err
}

// Login has the user log in to VATSIM in their browser, with the relay at
// address checking them. VATSIM's page doesn't ask them anything if they are
// logged in there already, unless otherAccount is set. The errors are those of
// CheckLogin and of the login.
func Login(ctx context.Context, address string, otherAccount bool, openBrowser func(url string) error) (Pass, error) {
	link, err := request(ctx, address, loginURLRequest, "")
	if err != nil {
		return Pass{}, err
	}
	if otherAccount {
		link += "&prompt=login"
	}
	code, err := codeFromBrowser(ctx, link, openBrowser)
	if err != nil {
		return Pass{}, err
	}
	return askForPass(ctx, address, loginRequest, code)
}

// askForPass sends the relay a request that it answers with a loginReply, and
// saves the login.
func askForPass(ctx context.Context, address, name, payload string) (Pass, error) {
	b, err := request(ctx, address, name, payload)
	if err != nil {
		return Pass{}, err
	}
	var reply loginReply
	if err := json.Unmarshal([]byte(b), &reply); err != nil || reply.Token == "" {
		return Pass{}, errUnavailable
	}
	l := savedLogin{Token: reply.Token, Pass: Pass{User: reply.User, Checked: time.Now()}}
	// Without the file, the user only has to log in again next time.
	l.save()
	return l.Pass, nil
}

// request sends the relay one request and returns the reply.
func request(ctx context.Context, address, name, payload string) (string, error) {
	c, err := Dial(ctx, address)
	if err != nil {
		return "", err
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(ctx, 2*checkTimeout)
	defer cancel()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	reply, err := c.request(name, payload)
	if ctx.Err() == context.Canceled {
		err = ctx.Err()
	}
	return reply, err
}

// codeFromBrowser has the user log in on the page at link, which then sends
// their browser to this PC with a code, and returns the code.
func codeFromBrowser(ctx context.Context, link string, openBrowser func(url string) error) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()

	// The relay's word is not enough to open just anything.
	if !strings.HasPrefix(link, vatsimURL+"/") && !strings.HasPrefix(link, vatsimSandboxURL+"/") {
		return "", errUnavailable
	}

	l, err := net.Listen("tcp4", "127.0.0.1:"+loginPort)
	if err != nil {
		return "", errors.New("Unable to log in: another copy of the sim on this PC may be waiting for a login")
	}
	listeners := []net.Listener{l}
	// Browsers may take localhost to be this one. Not every PC has it.
	if l, err := net.Listen("tcp6", "[::1]:"+loginPort); err == nil {
		listeners = append(listeners, l)
	}

	var b [32]byte
	rand.Read(b[:])
	state := base64.RawURLEncoding.EncodeToString(b[:])
	type result struct {
		code string
		err  error
	}
	results := make(chan result, 1)
	srv := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			// Only the browser that came from our login link knows state.
			if r.URL.Path != "/callback" || q.Get("state") != state {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			res := result{code: q.Get("code")}
			if res.code == "" {
				res.err = errors.New("The VATSIM login was canceled")
				io.WriteString(w, "<title>vZJX Radar Training Sim</title><p>The login was canceled. You can close this page.")
			} else {
				io.WriteString(w, "<title>vZJX Radar Training Sim</title><p>Thanks! You can close this page and go back to the sim.")
			}
			select {
			case results <- res:
			default:
			}
		}),
	}
	for _, l := range listeners {
		go srv.Serve(l)
	}
	defer func() {
		// Let the page finish loading, but don't wait on an idle browser.
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if srv.Shutdown(ctx) != nil {
			srv.Close()
		}
	}()

	if err := openBrowser(link + "&state=" + url.QueryEscape(state)); err != nil {
		return "", fmt.Errorf("Unable to open the browser: %w", err)
	}
	select {
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", errors.New("The VATSIM login timed out")
		}
		return "", ctx.Err()
	case res := <-results:
		return res.code, res.err
	}
}
