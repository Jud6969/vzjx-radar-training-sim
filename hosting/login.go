// hosting/login.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package hosting

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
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
	// The Discord application allows only this redirect.
	loginAddress  = "127.0.0.1:47480"
	loginRedirect = "http://" + loginAddress + "/callback"
	loginTimeout  = 5 * time.Minute

	loginFileName = "discord-login.json"
)

type discordTokens struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresIn    int       `json:"expires_in,omitempty"`
	Expires      time.Time `json:"expires"`

	// Pass is the result of the last check of the user's roles.
	Pass *Pass `json:"pass,omitempty"`
}

func loginFile() (string, error) {
	dir, err := log.ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, loginFileName), nil
}

func (t *discordTokens) save() error {
	path, err := loginFile()
	if err != nil {
		return err
	}
	b, err := json.Marshal(t)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

// savedLogin returns the last login, or nil if there is none.
func savedLogin() *discordTokens {
	path, err := loginFile()
	if err != nil {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var t discordTokens
	if json.Unmarshal(b, &t) != nil {
		return nil
	}
	return &t
}

// savedToken returns the access token of the last login, renewing it if it is
// about to expire, or "" if the user has to log in. The error is
// errDiscordUnavailable if it isn't known which.
func savedToken(ctx context.Context) (string, error) {
	t := savedLogin()
	if t == nil || t.AccessToken == "" {
		return "", nil
	}
	if time.Until(t.Expires) > 24*time.Hour {
		return t.AccessToken, nil
	}
	renewed, err := requestTokens(ctx, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {t.RefreshToken},
	})
	if errors.Is(err, errDiscordUnavailable) {
		if time.Until(t.Expires) > time.Minute {
			return t.AccessToken, nil
		}
		return "", err
	} else if err != nil {
		return "", nil
	}
	renewed.Pass = t.Pass
	renewed.save()
	return renewed.AccessToken, nil
}

func forgetLogin() {
	if path, err := loginFile(); err == nil {
		os.Remove(path)
	}
}

// login has the user log in to Discord in their browser and returns an access
// token.
func login(ctx context.Context, openBrowser func(url string) error) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()

	l, err := net.Listen("tcp", loginAddress)
	if err != nil {
		return "", errors.New("Unable to log in: another vice on this PC may be waiting for a login")
	}

	state, verifier := randomString(), randomString()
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
				res.err = errors.New("The Discord login was canceled")
				io.WriteString(w, "<title>vZJX Radar Training Sim</title><p>The login was canceled. You can close this page.")
			} else {
				io.WriteString(w, "<title>vZJX Radar Training Sim</title><p>You're logged in. You can close this page and go back to the sim.")
			}
			select {
			case results <- res:
			default:
			}
		}),
	}
	go srv.Serve(l)
	defer func() {
		// Let the page finish loading, but don't wait on an idle browser.
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if srv.Shutdown(ctx) != nil {
			srv.Close()
		}
	}()

	challenge := sha256.Sum256([]byte(verifier))
	link := "https://discord.com/oauth2/authorize?" + url.Values{
		"client_id":             {DiscordClientID},
		"response_type":         {"code"},
		"redirect_uri":          {loginRedirect},
		"scope":                 {"identify guilds.members.read"},
		"state":                 {state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method": {"S256"},
	}.Encode()
	if err := openBrowser(link); err != nil {
		return "", fmt.Errorf("Unable to open the browser: %w", err)
	}

	select {
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", errors.New("The Discord login timed out")
		}
		return "", ctx.Err()
	case res := <-results:
		if res.err != nil {
			return "", res.err
		}
		t, err := requestTokens(ctx, url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {res.code},
			"redirect_uri":  {loginRedirect},
			"code_verifier": {verifier},
		})
		if err != nil {
			return "", err
		}
		// Without the file, the user only has to log in again next time.
		t.save()
		return t.AccessToken, nil
	}
}

func requestTokens(ctx context.Context, form url.Values) (*discordTokens, error) {
	form.Set("client_id", DiscordClientID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, discordAPI+"/oauth2/token",
		strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", discordUserAgent)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, errDiscordUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusInternalServerError || resp.StatusCode == http.StatusTooManyRequests {
		return nil, errDiscordUnavailable
	}
	var t discordTokens
	if resp.StatusCode != http.StatusOK ||
		json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&t) != nil || t.AccessToken == "" {
		return nil, fmt.Errorf("Discord refused the login (%s)", resp.Status)
	}
	t.Expires, t.ExpiresIn = time.Now().Add(time.Duration(t.ExpiresIn)*time.Second), 0
	return &t, nil
}

func randomString() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}
