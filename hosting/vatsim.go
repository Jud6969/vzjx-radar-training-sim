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
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// VATSIM logs users in. It runs on the relay, since logins need a secret that
// the program can't have: the user logs in to VATSIM in their browser, vice
// passes the code that they get to the relay, and the relay trades it for who
// they are. Their place on the facility's VATUSA roster decides what they may
// do. In return vice gets a token of the relay's own, so that VATSIM's stay on
// the relay, which doesn't keep them either.
type VATSIM struct {
	config VATSIMConfig
	key    ssh.Signer // signs the tokens
	roster roster
	lg     *slog.Logger
}

// VATSIMConfig is what the relay needs to log users in. It comes from a file
// like .env.example.
type VATSIMConfig struct {
	URL          string // vatsimURL, or that of VATSIM's sandbox
	ClientID     string
	ClientSecret string

	// Staff are the CIDs of controllers on the roster who count as Training
	// Staff although VATUSA lists no such role for them.
	Staff []string
}

const (
	vatsimURL = "https://auth.vatsim.net"
	// vatsimSandboxURL is for testing. Everyone knows the passwords of its
	// accounts, so a relay that others use must not have it.
	vatsimSandboxURL = "https://auth-dev.vatsim.net"

	facility  = "ZJX"
	rosterURL = "https://api.vatusa.net/v2/facility/" + facility + "/roster/both"

	rosterRefresh = 5 * time.Minute
	// rosterLifetime is how long a roster counts if VATUSA is down.
	rosterLifetime = 24 * time.Hour

	// tokenLifetime is how long a login lasts if the user doesn't use the
	// program. Each day that they do, they get a new token.
	tokenLifetime = 30 * 24 * time.Hour
	tokenRefresh  = 24 * time.Hour
	tokenPrefix   = "vZJX Radar Training Sim login token 1\n" // of what is signed

	httpUserAgent = "radar-training-sim/1.0"
)

// staffRoles are the VATUSA roles at the facility that make a controller
// Training Staff. The position of someone with several is the first of them.
var staffRoles = []struct{ role, position string }{
	{"INS", "Instructor"},
	{"MTR", "Mentor"},
	{"TA", "Training Administrator"},
	{"ATM", "Air Traffic Manager"},
	{"DATM", "Deputy Air Traffic Manager"},
}

// User is someone who logged in and may use the program.
type User struct {
	ID    string // VATSIM CID
	Name  string
	Staff bool // Training Staff

	// Position is what to call them, e.g. "Mentor" or "Visiting Controller".
	// It doesn't decide what they may do.
	Position string

	rating string // of an account in the sandbox
}

var (
	// ErrLoginNeeded means that the user has to log in.
	ErrLoginNeeded = errors.New("Your VATSIM login has expired. Log in again.")

	// errUnavailable says nothing about the user: it is worth trying again.
	errUnavailable = errors.New("Unable to check your VATSIM login. Try again in a minute.")
)

// NotAllowedError is why a user who logged in may not do something.
type NotAllowedError string

func (e NotAllowedError) Error() string { return string(e) }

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
			c.Staff = strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ' ' })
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
	return &VATSIM{config: config, key: key, roster: roster{url: rosterURL}, lg: lg}, nil
}

// LoginURL returns the page where the user logs in. vice adds the state.
func (v *VATSIM) LoginURL() string {
	scope := "full_name"
	if v.config.URL == vatsimSandboxURL {
		scope += " vatsim_details" // for the rating; see checkRoster
	}
	return v.config.URL + "/oauth/authorize?" + url.Values{
		"client_id":     {v.config.ClientID},
		"response_type": {"code"},
		"redirect_uri":  {loginRedirect},
		"scope":         {scope},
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
			VATSIM struct{ Rating struct{ Short string } }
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
	if v.config.URL == vatsimSandboxURL {
		user.rating = details.Data.VATSIM.Rating.Short
	}
	if err := v.checkRoster(ctx, &user); err != nil {
		return user, "", err
	}
	token, err := v.sign(user)
	return user, token, err
}

// Check returns the user that a token from LogIn is for, if they may still use
// the program, and the token that they should use from now on.
func (v *VATSIM) Check(ctx context.Context, token string) (User, string, error) {
	user, age, err := v.verify(token)
	if err != nil {
		return User{}, "", ErrLoginNeeded
	}
	if err := v.checkRoster(ctx, &user); err != nil {
		return user, "", err
	}
	if age > tokenRefresh {
		token, err = v.sign(user)
	}
	return user, token, err
}

// checkRoster sets the user's Staff and Position. It returns a NotAllowedError
// if they aren't on the roster.
func (v *VATSIM) checkRoster(ctx context.Context, user *User) error {
	var onRoster bool
	if v.config.URL == vatsimSandboxURL {
		// Its accounts aren't real, so they aren't on the roster either.
		if slices.Contains([]string{"I1", "I2", "I3", "SUP", "ADM"}, user.rating) {
			onRoster, user.Staff, user.Position = true, true, "Instructor"
		} else if slices.Contains([]string{"OBS", "S1", "S2", "S3", "C1", "C2", "C3"}, user.rating) {
			onRoster, user.Position = true, "Guest Controller"
		}
	} else {
		members, err := v.roster.get(ctx, v.lg)
		if err != nil {
			return err
		}
		var m member
		m, onRoster = members[user.ID]
		user.Staff = m.staff || (onRoster && slices.Contains(v.config.Staff, user.ID))
		user.Position = m.position
	}
	if !onRoster {
		return NotAllowedError(fmt.Sprintf(
			"%s (%s) isn't a home or visiting controller on the v%s roster.", user.Name, user.ID, facility))
	}
	return nil
}

// Tokens

type tokenContents struct {
	CID, Name string
	Issued    int64  // Unix time
	Rating    string `json:",omitempty"`
}

func (v *VATSIM) sign(user User) (string, error) {
	contents, err := json.Marshal(tokenContents{CID: user.ID, Name: user.Name, Issued: time.Now().Unix(), Rating: user.rating})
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

// verify returns the user that a token is for, without Staff and Position, and its age.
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
	return User{ID: c.CID, Name: c.Name, rating: c.Rating}, age, nil
}

// member is a controller on the roster; see User.
type member struct {
	staff    bool
	position string
}

// roster is the facility's home and visiting controllers, from VATUSA.
type roster struct {
	url string

	mu      sync.Mutex
	members map[string]member // by CID
	fetched time.Time         // when members are from
	tried   time.Time
}

// get returns the controllers on the roster, which the caller must not change.
func (r *roster) get(ctx context.Context, lg *slog.Logger) (map[string]member, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if time.Since(r.fetched) > rosterRefresh && time.Since(r.tried) > 10*time.Second {
		r.tried = time.Now()
		if members, err := r.fetch(ctx); err != nil {
			lg.Warn("VATUSA roster", "error", err)
		} else {
			r.members, r.fetched = members, r.tried
		}
	}
	if r.members == nil || time.Since(r.fetched) > rosterLifetime {
		return nil, errUnavailable
	}
	return r.members, nil
}

func (r *roster) fetch(ctx context.Context) (map[string]member, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.url, nil)
	if err != nil {
		return nil, err
	}
	var reply struct {
		Data []struct {
			CID        int
			Membership string // "home" or "visit"
			Roles      []struct{ Facility, Role string }
		}
	}
	if status, err := doJSON(req, &reply); err != nil {
		return nil, err
	} else if status != http.StatusOK {
		return nil, fmt.Errorf("status %d", status)
	}
	members := make(map[string]member)
	for _, c := range reply.Data {
		if c.CID == 0 {
			continue
		}
		m := member{position: "Guest Controller"}
		switch c.Membership {
		case "home":
			m.position = "Home Controller"
		case "visit":
			m.position = "Visiting Controller"
		}
		for _, s := range staffRoles {
			if slices.Contains(c.Roles, struct{ Facility, Role string }{facility, s.role}) {
				m = member{staff: true, position: s.position}
				break
			}
		}
		members[strconv.Itoa(c.CID)] = m
	}
	if len(members) == 0 {
		// Rather than lock everyone out.
		return nil, errors.New("the roster is empty")
	}
	return members, nil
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
