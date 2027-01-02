// cmd/vicerelay/main.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

// vicerelay connects controllers to the people hosting multi-controller sims;
// see package hosting. It runs on a small server that everyone can reach.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"

	"github.com/mmp/vice/hosting"

	"golang.org/x/crypto/ssh"
)

func main() {
	address := flag.String("listen", ":47400", "`address` to listen on")
	keyPath := flag.String("key", "host_key", "private key `file`; made if it doesn't exist")
	loginPath := flag.String("login", "login.json", "`file` with a hosting.VATSIMConfig as JSON")
	flag.Parse()

	lg := slog.New(slog.NewTextHandler(os.Stdout, nil))
	if err := run(*address, *keyPath, *loginPath, lg); err != nil {
		lg.Error("exiting", "error", err)
		os.Exit(1)
	}
}

func run(address, keyPath, loginPath string, lg *slog.Logger) error {
	key, err := loadKey(keyPath)
	if err != nil {
		return fmt.Errorf("%s: %w", keyPath, err)
	}
	b, err := os.ReadFile(loginPath)
	if err != nil {
		return err
	}
	var login hosting.VATSIMConfig
	if err := json.Unmarshal(b, &login); err != nil {
		return fmt.Errorf("%s: %w", loginPath, err)
	}
	auth, err := hosting.NewVATSIM(login, key, lg)
	if err != nil {
		return fmt.Errorf("%s: %w", loginPath, err)
	}
	l, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	lg.Info("listening", "address", address, "key", string(ssh.MarshalAuthorizedKey(key.PublicKey())))
	return hosting.NewRelay(key, auth, lg).Serve(l)
}

func loadKey(path string) (ssh.Signer, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		_, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		block, err := ssh.MarshalPrivateKey(private, "vicerelay")
		if err != nil {
			return nil, err
		}
		b = pem.EncodeToMemory(block)
		if err := os.WriteFile(path, b, 0o600); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	return ssh.ParsePrivateKey(b)
}
