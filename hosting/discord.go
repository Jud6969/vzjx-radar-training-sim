// hosting/discord.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package hosting

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
)

// Logins go through this Discord application, and what a user may do depends on
// their roles in this Discord server. None of these are secret.
const (
	DiscordClientID = "1588588021991874662"
	DiscordServerID = "1298723213597085696"

	homeRoleID     = "1311423099761201282"
	visitingRoleID = "1311421420827312258"
	staffRoleID    = "1311420865711444002"

	// DiscordRoleID is the role that the relay requires of hosts.
	DiscordRoleID = homeRoleID

	discordUserAgent = "radar-training-sim/1.0"
)

var discordAPI = "https://discord.com/api/v10" // tests replace it

// errDiscordUnavailable says nothing about the user: it is worth trying again.
var errDiscordUnavailable = errors.New("Unable to check your role with Discord. Try again in a minute.")

// errLogin starts the relay's reply to a token that Discord doesn't accept, for
// which logging in again helps.
const errLogin = "Your Discord login has expired"

// errNoPermission starts the reply to a user who may not host.
const errNoPermission = "You can't host: "

// CheckDiscordRole returns the user that a Discord access token is for if they
// may host. Otherwise, the error is one to show them.
func CheckDiscordRole(ctx context.Context, token string) (User, error) {
	user, roles, err := discordRoles(ctx, token)
	if errors.Is(err, errNotMember) {
		return user, fmt.Errorf(errNoPermission+"%s isn't in the Discord server", user.Name)
	} else if err != nil {
		return user, err
	}
	if !slices.Contains(roles, DiscordRoleID) {
		return user, fmt.Errorf(errNoPermission+"%s doesn't have the host role in the Discord server", user.Name)
	}
	return user, nil
}

var errNotMember = errors.New("not in the Discord server")

// discordRoles returns the user that a Discord access token is for and their
// roles in the Discord server. The error is errNotMember, errDiscordUnavailable,
// or errLogin.
func discordRoles(ctx context.Context, token string) (User, []string, error) {
	// A token that the user gave to some other application doesn't count.
	var auth struct {
		Application struct{ ID string }
		User        struct{ ID, Username string }
	}
	status, err := getDiscord(ctx, "/oauth2/@me", token, &auth)
	if err != nil {
		return User{}, nil, errDiscordUnavailable
	} else if status == http.StatusUnauthorized {
		return User{}, nil, errors.New(errLogin)
	} else if status != http.StatusOK {
		return User{}, nil, errDiscordUnavailable
	}
	user := User{ID: auth.User.ID, Name: auth.User.Username}
	if auth.Application.ID != DiscordClientID || user.ID == "" {
		return user, nil, errors.New(errLogin)
	}

	var member struct{ Roles []string }
	status, err = getDiscord(ctx, "/users/@me/guilds/"+DiscordServerID+"/member", token, &member)
	if err != nil {
		return user, nil, errDiscordUnavailable
	}
	switch status {
	case http.StatusOK:
	case http.StatusNotFound:
		return user, nil, errNotMember
	case http.StatusUnauthorized, http.StatusForbidden:
		return user, nil, errors.New(errLogin)
	default:
		return user, nil, errDiscordUnavailable
	}
	return user, member.Roles, nil
}

func getDiscord(ctx context.Context, path, token string, result any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discordAPI+path, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", discordUserAgent)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, nil
	}
	return resp.StatusCode, json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(result)
}
