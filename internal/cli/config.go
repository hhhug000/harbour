package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// config is what this user is signed in to. It holds tokens, so only the user
// may read the file.
type config struct {
	Current string            `json:"current"`
	Tokens  map[string]string `json:"tokens"` // by address
}

func configPath() (string, error) {
	dir, err := os.UserConfigDir()
	return filepath.Join(dir, "harbour", "config.json"), err
}

func loadConfig() (config, error) {
	c := config{Tokens: map[string]string{}}
	path, err := configPath()
	if err != nil {
		return c, err
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &c)
	}
	if err != nil {
		return c, fmt.Errorf("cannot read %s: %w", path, err)
	}
	if c.Tokens == nil {
		c.Tokens = map[string]string{}
	}
	return c, nil
}

func (c config) save() error {
	path, err := configPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeJSON(path, c, 0o600)
}

// writeJSON replaces a file in one go, so that it is never half written.
func writeJSON(path string, v any, mode fs.FileMode) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".harbour-*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(append(raw, '\n'))
	if err := errors.Join(err, tmp.Chmod(mode), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// serverURL cleans up an address somebody typed.
func serverURL(v string) (string, error) {
	if v = strings.TrimSpace(v); !strings.Contains(v, "://") {
		v = "https://" + v
	}
	u, err := url.Parse(v)
	if err != nil || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("%q is not an address", v)
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !isLocal(u.Hostname())) {
		return "", errors.New("the address must start with https://")
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), nil
}

func isLocal(host string) bool {
	return host == "localhost" || strings.HasSuffix(host, ".localhost") || host == "127.0.0.1" || host == "::1"
}

// linkFile says which project a folder is. It holds no secrets, so it can be
// committed for others who work on the project.
const linkFile = ".harbour.json"

type link struct {
	URL     string `json:"url"`
	Project string `json:"project"` // ID
	dir     string
}

// findLink looks in the current folder and in those above it, up to the top of
// the git repository. Without a repository it only looks here.
func findLink() (*link, error) {
	here, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	top := here
	for dir := here; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			top = dir
			break
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	for dir := here; ; dir = filepath.Dir(dir) {
		raw, err := os.ReadFile(filepath.Join(dir, linkFile))
		if err == nil {
			l := link{dir: dir}
			if err := json.Unmarshal(raw, &l); err != nil || l.Project == "" {
				return nil, fmt.Errorf("%s is damaged; delete it, then run harbour link", filepath.Join(dir, linkFile))
			}
			return &l, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if dir == top {
			return nil, nil
		}
	}
}

func (l link) save() error { return writeJSON(filepath.Join(l.dir, linkFile), l, 0o644) }
