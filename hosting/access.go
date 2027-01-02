// hosting/access.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package hosting

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// onlyStaffStartSessions is whether controllers who aren't Training Staff can
// only join sessions and not start any, not even for themselves.
const onlyStaffStartSessions = true

// passLifetime is how long the last check of the user's roles counts if
// Discord can't be reached.
const passLifetime = 24 * time.Hour

// ErrLoginNeeded means that the user has to log in to Discord.
var ErrLoginNeeded = errors.New("Log in with Discord")

// Pass is what a user may do, which depends on their Discord roles.
type Pass struct {
	Name    string    `json:"name"`
	Staff   bool      `json:"staff"`
	Checked time.Time `json:"checked"`
}

// MayStartSessions reports whether the user may start sessions, for themselves
// or for others to join. Everyone with a pass may join them.
func (p Pass) MayStartSessions() bool {
	return p.Staff || !onlyStaffStartSessions
}

// NotAllowedError is why a user who logged in may not use the program.
type NotAllowedError string

func (e NotAllowedError) Error() string { return string(e) }

// CheckLogin checks the roles of the user who last logged in. It returns
// ErrLoginNeeded if they have to log in, and a NotAllowedError if they don't
// have the roles to use the program. After any other error, which means that
// Discord is unavailable, it is worth trying again.
func CheckLogin(ctx context.Context) (Pass, error) {
	token, err := savedToken(ctx)
	if err == nil {
		if token == "" {
			return Pass{}, ErrLoginNeeded
		}
		var pass Pass
		if pass, err = checkToken(ctx, token); err == nil {
			return pass, nil
		}
	}
	if errors.Is(err, errDiscordUnavailable) {
		if t := savedLogin(); t != nil && t.Pass != nil {
			if age := time.Since(t.Pass.Checked); age >= 0 && age < passLifetime {
				return *t.Pass, nil
			}
		}
	}
	return Pass{}, err
}

// Login has the user log in to Discord in their browser and then checks their
// roles. Its errors are those of CheckLogin and of the login.
func Login(ctx context.Context, openBrowser func(url string) error) (Pass, error) {
	token, err := login(ctx, openBrowser)
	if err != nil {
		return Pass{}, err
	}
	return checkToken(ctx, token)
}

func checkToken(ctx context.Context, token string) (Pass, error) {
	user, roles, err := discordRoles(ctx, token)
	if errors.Is(err, errNotMember) {
		// Keeping the login would only bring the user here again.
		forgetLogin()
		return Pass{}, NotAllowedError(user.Name + " isn't in the vZJX Discord server.")
	} else if errors.Is(err, errDiscordUnavailable) {
		return Pass{}, err
	} else if err != nil {
		if strings.HasPrefix(err.Error(), errLogin) {
			forgetLogin()
			return Pass{}, ErrLoginNeeded
		}
		return Pass{}, err
	}

	pass := Pass{Name: user.Name, Staff: slices.Contains(roles, staffRoleID), Checked: time.Now()}
	if !pass.Staff && !slices.Contains(roles, homeRoleID) && !slices.Contains(roles, visitingRoleID) {
		forgetLogin()
		return Pass{}, NotAllowedError(fmt.Sprintf(
			"%s isn't a home or visiting controller in the vZJX Discord server.", user.Name))
	}
	if t := savedLogin(); t != nil {
		t.Pass = &pass
		t.save()
	}
	return pass, nil
}
