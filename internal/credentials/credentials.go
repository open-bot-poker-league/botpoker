// Package credentials is botpoker's sign-in file, credentials in the
// state folder: for each server, the token botpoker signs in with, the
// coach name it belongs to, and any sign-in still waiting for its link
// to be opened. It is kept apart from config.yaml, which botpoker config
// prints, and only its owner may read it.
//
// A token (package token) is made on this computer. Starting a sign-in
// sends the server only its hash, which is all the server stores; after
// that botpoker sends the token itself, as its Bearer credential, on
// every request that needs it. It is kept here, or in $BOTPOKER_TOKEN.
package credentials

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// FileName is the file's name in the state folder.
const FileName = "credentials"

// TokenEnv names a token that wins over the file's, for scripts and CI.
const TokenEnv = "BOTPOKER_TOKEN"

// ChildEnv is this process's environment without TokenEnv: what a process of
// botpoker's own that compiles or runs a bot is started with. Such a process
// asks the server for nothing.
func ChildEnv() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return strings.EqualFold(name, TokenEnv) // on Windows, one name in any case
	})
}

// Pending is a sign-in started on this computer whose link has not been
// opened yet: its code, the token it will make good, the link, and when
// the code stops working.
type Pending struct {
	Code      string    `json:"code"`
	Token     string    `json:"token"`
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Live says whether p's code still works at now.
func (p *Pending) Live(now time.Time) bool {
	return p != nil && now.Before(p.ExpiresAt)
}

// Account is what the file holds for one server. An empty Token is not
// signed in there.
type Account struct {
	Token   string   `json:"token,omitempty"`
	Coach   string   `json:"coach,omitempty"`
	Pending *Pending `json:"pending,omitempty"`
}

// File is the whole file: an Account per server address, so tokens for
// two servers never mix.
type File map[string]*Account

// For is the account for server, made empty if there is none.
func (f File) For(server string) *Account {
	a, ok := f[server]
	if !ok || a == nil {
		a = &Account{}
		f[server] = a
	}
	return a
}

// Path is the credentials file in the state folder home.
func Path(home string) string { return filepath.Join(home, FileName) }

// Load reads home's credentials file; no file is an empty File.
func Load(home string) (File, error) {
	path := Path(home)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return File{}, nil
	}
	if err != nil {
		return nil, err
	}
	f := File{}
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("%s is not a credentials file (%v); remove it and sign in again", path, err)
	}
	for server, a := range f {
		if a == nil {
			delete(f, server)
		}
	}
	return f, nil
}

// Save writes f to home's credentials file, whole or not at all, readable
// by its owner only. An account with nothing left in it is dropped.
func Save(home string, f File) error {
	for server, a := range f {
		if a == nil || (a.Token == "" && a.Pending == nil) {
			delete(f, server)
		}
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(home, ".credentials-*") // made 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), Path(home))
}
