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

// Who may host: members of this Discord server with this role. Logins go
// through this Discord application. None of these are secret.
const (
	DiscordClientID = "1588588021991874662"
	DiscordServerID = "1298723213597085696"
	DiscordRoleID   = "1311423099761201282"

	discordAPI       = "https://discord.com/api/v10"
	discordUserAgent = "radar-training-sim/1.0"
)

// errLogin starts the relay's reply to a token that Discord doesn't accept, for
// which logging in again helps.
const errLogin = "Your Discord login has expired"

// errNoPermission starts the reply to a user who may not host.
const errNoPermission = "You can't host: "

// CheckDiscordRole returns the user that a Discord access token is for if they
// may host. Otherwise, the error is one to show them.
func CheckDiscordRole(ctx context.Context, token string) (User, error) {
	errUnavailable := errors.New("Unable to check your role with Discord. Try again in a minute.")

	// A token that the user gave to some other application doesn't count.
	var auth struct {
		Application struct{ ID string }
		User        struct{ ID, Username string }
	}
	status, err := getDiscord(ctx, "/oauth2/@me", token, &auth)
	if err != nil {
		return User{}, errUnavailable
	} else if status == http.StatusUnauthorized {
		return User{}, errors.New(errLogin)
	} else if status != http.StatusOK {
		return User{}, errUnavailable
	}
	user := User{ID: auth.User.ID, Name: auth.User.Username}
	if auth.Application.ID != DiscordClientID || user.ID == "" {
		return user, errors.New(errLogin)
	}

	var member struct{ Roles []string }
	status, err = getDiscord(ctx, "/users/@me/guilds/"+DiscordServerID+"/member", token, &member)
	if err != nil {
		return user, errUnavailable
	}
	switch status {
	case http.StatusOK:
	case http.StatusNotFound:
		return user, fmt.Errorf(errNoPermission+"%s isn't in the Discord server", user.Name)
	case http.StatusUnauthorized, http.StatusForbidden:
		return user, errors.New(errLogin)
	default:
		return user, errUnavailable
	}
	if !slices.Contains(member.Roles, DiscordRoleID) {
		return user, fmt.Errorf(errNoPermission+"%s doesn't have the host role in the Discord server", user.Name)
	}
	return user, nil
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
