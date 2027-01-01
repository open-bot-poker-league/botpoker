// Package config is botpoker's settings file, config.yaml in the state
// folder: the server it talks to. A flag wins over the environment, the
// environment over the file, the file over the built-in default.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

// FileName is the settings file's name in the state folder.
const FileName = "config.yaml"

// ServerEnv names the server's base URL when set.
const ServerEnv = "BOTPOKER_SERVER"

// DefaultServer is the server without a flag, $BOTPOKER_SERVER or a saved one:
// the league's own address.
const DefaultServer = "https://openbotpokerleague.org"

// Repo is where the SDK is, with botpoker and the Starter Bots.
const Repo = "https://github.com/open-bot-poker-league/botpoker"

// Config is what config.yaml holds. An empty field is unset.
type Config struct {
	Server string `yaml:"server,omitempty"`
	// OldCoach is a coach name saved by a botpoker from before sign-in.
	// It is read, so the file still loads, and otherwise ignored: the
	// coach name comes from the league account. Save drops it.
	OldCoach string `yaml:"coach,omitempty"`
}

// OldCoachNote is the one line said about a config.yaml that still names
// a coach.
const OldCoachNote = "config.yaml's coach setting is no longer used: your coach name comes from your league account (botpoker whoami)"

// Keys are the settings botpoker config set takes, in the order shown.
var Keys = []string{"server"}

// Path is config.yaml in the state folder home.
func Path(home string) string { return filepath.Join(home, FileName) }

// Load reads home's config.yaml; no file is an empty Config. A key it
// doesn't know is an error naming it, so a typo isn't silently ignored,
// and so is a second YAML document after the settings.
func Load(home string) (Config, error) {
	b, err := os.ReadFile(Path(home))
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, err
	}
	return parse(home, b)
}

// parse is the settings in b, home's config.yaml, read as Load reads it.
func parse(home string, b []byte) (Config, error) {
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, fmt.Errorf("%s: %w", Path(home), err)
	}
	var more yaml.Node
	if err := dec.Decode(&more); !errors.Is(err, io.EOF) {
		return Config{}, fmt.Errorf("%s holds more than one YAML document; it is one list of settings", Path(home))
	}
	return c, nil
}

// Save writes c to home's config.yaml, whole or not at all.
func Save(home string, c Config) error {
	c.OldCoach = ""
	b, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	return write(home, b)
}

// DropOldCoach takes a coach setting (OldCoach, whatever its value) out
// of home's config.yaml and says whether there was one. The rest of the
// file stays as it was, its comments too, though YAML may lay it out
// anew; a file without the setting is not written, nor one whose other
// settings would read differently without it (an error says so).
func DropOldCoach(home string) (bool, error) {
	b, err := os.ReadFile(Path(home))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return false, fmt.Errorf("%s: %w", Path(home), err)
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return false, nil
	}
	m := doc.Content[0]
	at := -1
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == "coach" {
			at = i
		}
	}
	if at < 0 {
		return false, nil
	}
	// Comments around the setting are the coach's own words: they move to
	// the next setting, or after the last; only the setting's own line
	// (and any comment on that line) goes.
	var kept []string
	for _, n := range m.Content[at : at+2] {
		for _, c := range []string{n.HeadComment, n.FootComment} {
			if c != "" {
				kept = append(kept, c)
			}
		}
	}
	m.Content = append(m.Content[:at], m.Content[at+2:]...)
	if len(kept) > 0 {
		if at < len(m.Content) {
			next := m.Content[at]
			next.HeadComment = strings.Join(append(kept, nonEmpty(next.HeadComment)...), "\n")
		} else {
			m.FootComment = strings.Join(append(kept, nonEmpty(m.FootComment)...), "\n")
		}
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return false, err
	}
	if err := enc.Close(); err != nil {
		return false, err
	}
	was, err := parse(home, b)
	if err != nil {
		return false, err
	}
	b = out.Bytes()
	if len(m.Content) == 0 && strings.TrimSpace(string(b)) == "{}" {
		b = nil // nothing left: an empty file, not "{}"
	}
	// The file without the setting must read back as the same settings
	// (a YAML alias elsewhere may refer to the setting's value): if not,
	// the file is left as it was.
	was.OldCoach = ""
	if now, err := parse(home, b); err != nil || now != was {
		return false, fmt.Errorf("taking it out would change the other settings (a YAML alias may refer to it); remove the coach line by hand")
	}
	return true, write(home, b)
}

// nonEmpty is s alone, or nothing if s is "".
func nonEmpty(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}

// write replaces home's config.yaml with b, whole or not at all.
func write(home string, b []byte) error {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(home, ".config-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), Path(home))
}

// CheckHTTP refuses plain HTTP to a server on another computer. Only the
// literal loopback addresses and localhost are for local development.
func CheckHTTP(u *url.URL) error {
	host := u.Hostname()
	ip, _ := netip.ParseAddr(host)
	if u.Scheme == "http" && !strings.EqualFold(host, "localhost") &&
		!(ip.Zone() == "" && ip.IsLoopback() && (ip.Is4() || ip == netip.IPv6Loopback())) {
		return fmt.Errorf("%q won't work: use https:// instead. http:// is only for a server on this computer", u.Scheme+"://"+u.Host)
	}
	return nil
}

// Set sets key to value in c.
func (c *Config) Set(key, value string) error {
	switch key {
	case "server":
		u, err := url.Parse(value)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			return fmt.Errorf("server %q is not an http:// or https:// address", value)
		}
		if err := CheckHTTP(u); err != nil {
			return err
		}
		c.Server = strings.TrimRight(value, "/")
	case "coach":
		return errors.New("no setting \"coach\": your coach name comes from your league account; botpoker login signs in, botpoker whoami shows it")
	default:
		return fmt.Errorf("no setting %q (settings: %s)", key, strings.Join(Keys, ", "))
	}
	return nil
}

// A Value is one setting's value and where it came from.
type Value struct {
	Key, Value string
	From       string // "flag", "env BOTPOKER_SERVER", "config", "default" or "" (unset)
}

// ServerURL is the server's base URL: flag if given, else $BOTPOKER_SERVER
// (read through getenv), else c's, else DefaultServer.
func (c Config) ServerURL(flag string, getenv func(string) string) Value {
	v := Value{Key: "server"}
	switch {
	case flag != "":
		v.Value, v.From = flag, "flag"
	case getenv(ServerEnv) != "":
		v.Value, v.From = getenv(ServerEnv), "env "+ServerEnv
	case c.Server != "":
		v.Value, v.From = c.Server, "config"
	default:
		v.Value, v.From = DefaultServer, "default"
	}
	v.Value = strings.TrimRight(v.Value, "/")
	return v
}

// Values are every setting as a command without flags would resolve it,
// in the order of Keys.
func (c Config) Values(getenv func(string) string) []Value {
	return []Value{c.ServerURL("", getenv)}
}
