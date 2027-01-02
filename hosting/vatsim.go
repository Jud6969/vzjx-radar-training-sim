// hosting/vatsim.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package hosting

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// VATSIM logs users in. It runs on the relay, since logins need a secret that
// the program can't have: the user logs in to VATSIM in their browser, vice
// passes the code that they get to the relay, and the relay trades it for who
// they are. Everyone with a VATSIM account may do everything. In return vice
// gets a token of the relay's own, so that VATSIM's stay on
// the relay, which doesn't keep them either.
type VATSIM struct {
	config VATSIMConfig
	key    ssh.Signer // signs the tokens
	lg     *slog.Logger
}

// VATSIMConfig is what the relay needs to log users in. It comes from a file
// like .env.example.
type VATSIMConfig struct {
	URL          string // vatsimURL, or that of VATSIM's sandbox
	ClientID     string
	ClientSecret string
}

const (
	vatsimURL = "https://auth.vatsim.net"
	// vatsimSandboxURL is for testing. Everyone knows the passwords of its
	// accounts, so a relay that others use must not have it.
	vatsimSandboxURL = "https://auth-dev.vatsim.net"

	// tokenLifetime is how long a login lasts if the user doesn't use the
	// program. Each day that they do, they get a new token.
	tokenLifetime = 30 * 24 * time.Hour
	tokenRefresh  = 24 * time.Hour
	tokenPrefix   = "vZJX Radar Training Sim login token 1\n" // of what is signed

	httpUserAgent = "radar-training-sim/1.0"
)

// User is someone who logged in.
type User struct {
	ID   string // VATSIM CID
	Name string
}

var (
	// ErrLoginNeeded means that the user has to log in.
	ErrLoginNeeded = errors.New("Your VATSIM login has expired. Log in again.")

	// errUnavailable says nothing about the user: it is worth trying again.
	errUnavailable = errors.New("Unable to check your VATSIM login. Try again in a minute.")
)

// ParseVATSIMConfig reads the contents of a .env file: lines with NAME=value,
// and comments that start with #.
func ParseVATSIMConfig(b []byte) (VATSIMConfig, error) {
	var c VATSIMConfig
	text := strings.TrimPrefix(string(b), "\ufeff") // Notepad can add it
	for i, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line == "" || line[0] == '#' {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		switch name = strings.TrimSpace(name); {
		case !ok:
			// Without the line itself, which may be a secret.
			return c, fmt.Errorf("line %d isn't NAME=value", i+1)
		case name == "VATSIM_URL":
			c.URL = strings.TrimSuffix(value, "/")
		case name == "VATSIM_CLIENT_ID":
			c.ClientID = value
		case name == "VATSIM_CLIENT_SECRET":
			c.ClientSecret = value
		case name == "VATSIM_STAFF":
			// For the version with permissions; of no use here.
		default:
			return c, fmt.Errorf("line %d: unknown name %q", i+1, name)
		}
	}
	return c, nil
}

// NewVATSIM returns a VATSIM that signs tokens with the relay's key.
func NewVATSIM(config VATSIMConfig, key ssh.Signer, lg *slog.Logger) (*VATSIM, error) {
	if config.ClientID == "" || config.ClientSecret == "" {
		return nil, errors.New("VATSIM_CLIENT_ID or VATSIM_CLIENT_SECRET is missing")
	}
	switch config.URL {
	case vatsimURL, vatsimSandboxURL:
	default:
		return nil, fmt.Errorf("VATSIM_URL must be %s or %s", vatsimURL, vatsimSandboxURL)
	}
	return &VATSIM{config: config, key: key, lg: lg}, nil
}

// LoginURL returns the page where the user logs in. vice adds the state.
func (v *VATSIM) LoginURL() string {
	return v.config.URL + "/oauth/authorize?" + url.Values{
		"client_id":     {v.config.ClientID},
		"response_type": {"code"},
		"redirect_uri":  {loginRedirect},
		"scope":         {"full_name"},
	}.Encode()
}

// LogIn returns the user that VATSIM gave the code for and a token for them.
func (v *VATSIM) LogIn(ctx context.Context, code string) (User, string, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {v.config.ClientID},
		"client_secret": {v.config.ClientSecret},
		"redirect_uri":  {loginRedirect},
		"code":          {code},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, v.config.URL+"/oauth/token",
		strings.NewReader(form.Encode()))
	if err != nil {
		return User{}, "", errUnavailable
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var tokens struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	status, err := doJSON(req, &tokens)
	if err != nil || status >= http.StatusInternalServerError || status == http.StatusTooManyRequests {
		v.lg.Warn("VATSIM token request", "status", status, "error", err)
		return User{}, "", errUnavailable
	} else if status != http.StatusOK || tokens.AccessToken == "" {
		v.lg.Warn("VATSIM refused a login", "status", status, "reason", tokens.Error)
		return User{}, "", errors.New("VATSIM didn't accept the login. Try again.")
	}

	if req, err = http.NewRequestWithContext(ctx, http.MethodGet, v.config.URL+"/api/user", nil); err != nil {
		return User{}, "", errUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+tokens.AccessToken)
	var details struct {
		Data struct {
			CID      json.Number
			Personal struct {
				Name string `json:"name_full"`
			}
		}
	}
	if status, err := doJSON(req, &details); err != nil || status != http.StatusOK || details.Data.CID == "" {
		v.lg.Warn("VATSIM user request", "status", status, "error", err)
		return User{}, "", errUnavailable
	}

	user := User{ID: details.Data.CID.String(), Name: details.Data.Personal.Name}
	if user.Name == "" {
		user.Name = user.ID
	}
	token, err := v.sign(user)
	return user, token, err
}

// Check returns the user that a token from LogIn is for, and the token that they
// should use from now on.
func (v *VATSIM) Check(_ context.Context, token string) (User, string, error) {
	user, age, err := v.verify(token)
	if err != nil {
		return User{}, "", ErrLoginNeeded
	}
	if age > tokenRefresh {
		token, err = v.sign(user)
	}
	return user, token, err
}

// Tokens

type tokenContents struct {
	CID, Name string
	Issued    int64 // Unix time
}

func (v *VATSIM) sign(user User) (string, error) {
	contents, err := json.Marshal(tokenContents{CID: user.ID, Name: user.Name, Issued: time.Now().Unix()})
	if err != nil {
		return "", err
	}
	sig, err := v.key.Sign(nil, append([]byte(tokenPrefix), contents...))
	if err != nil {
		return "", err
	}
	encode := base64.RawURLEncoding.EncodeToString
	return encode(contents) + "." + encode(ssh.Marshal(sig)), nil
}

// verify returns the user that a token is for and its age.
func (v *VATSIM) verify(token string) (User, time.Duration, error) {
	a, b, _ := strings.Cut(token, ".")
	contents, err1 := base64.RawURLEncoding.DecodeString(a)
	sigBytes, err2 := base64.RawURLEncoding.DecodeString(b)
	var sig ssh.Signature
	if err := errors.Join(err1, err2); err != nil {
		return User{}, 0, err
	} else if err := ssh.Unmarshal(sigBytes, &sig); err != nil {
		return User{}, 0, err
	} else if err := v.key.PublicKey().Verify(append([]byte(tokenPrefix), contents...), &sig); err != nil {
		return User{}, 0, err
	}
	var c tokenContents
	if err := json.Unmarshal(contents, &c); err != nil {
		return User{}, 0, err
	}
	age := time.Since(time.Unix(c.Issued, 0))
	if age > tokenLifetime {
		return User{}, 0, errors.New("expired")
	}
	return User{ID: c.CID, Name: c.Name}, age, nil
}

// doJSON sends a request and decodes the reply, whatever its status. A reply
// that isn't JSON is an error only if the request succeeded.
func doJSON(req *http.Request, result any) (int, error) {
	req.Header.Set("User-Agent", httpUserAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	err = json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(result)
	if resp.StatusCode != http.StatusOK {
		err = nil
	}
	return resp.StatusCode, err
}
