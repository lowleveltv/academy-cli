package main

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const defaultAPIURL = "https://api.lowlevel.academy"

// Config is what `academy login` stores, in the user's config directory with
// owner-only permissions since it holds a bearer token.
type Config struct {
	APIURL   string `json:"api_url,omitempty"`
	Token    string `json:"token,omitempty"`
	Username string `json:"username,omitempty"`
	// Module id -> check version whose commands the user agreed to run, so
	// they are asked again only when the commands change.
	Approved map[string]int `json:"approved,omitempty"`
}

func configPath() (string, error) {
	if p := os.Getenv("ACADEMY_CONFIG"); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "academy", "config.json"), nil
}

func loadConfig() (*Config, error) {
	cfg := &Config{}
	path, err := configPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, cfg); err != nil {
			return nil, errors.New("config file " + path + " is corrupt; delete it and run `academy login`")
		}
	}
	if cfg.Approved == nil {
		cfg.Approved = map[string]int{}
	}
	return cfg, nil
}

func (c *Config) save() error {
	path, err := configPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// apiURL resolves the server: ACADEMY_API_URL, then the URL saved at login, then
// production.
func (c *Config) apiURL() string {
	if u := os.Getenv("ACADEMY_API_URL"); u != "" {
		return u
	}
	if c.APIURL != "" {
		return c.APIURL
	}
	return defaultAPIURL
}

func (c *Config) approvedVersion(moduleID LabID) int {
	return c.Approved[string(moduleID)]
}

func (c *Config) approve(moduleID LabID, version int) {
	c.Approved[string(moduleID)] = version
}

// Workspace marks a directory created by `academy init`, so `academy run` inside it
// knows which module it belongs to.
type Workspace struct {
	ModuleID LabID  `json:"module_id"`
	Title    string `json:"title"`
}

const workspaceFile = ".academy.json"

func loadWorkspace(dir string) (*Workspace, error) {
	data, err := os.ReadFile(filepath.Join(dir, workspaceFile))
	if err != nil {
		return nil, err
	}
	ws := &Workspace{}
	if err := json.Unmarshal(data, ws); err != nil {
		return nil, err
	}
	return ws, nil
}

func (w *Workspace) save(dir string) error {
	data, err := json.MarshalIndent(w, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, workspaceFile), append(data, '\n'), 0o644)
}

// webLink points a browser link from the server (the device login page, a
// module's page, pricing) at the site the CLI is actually using. The server
// builds links from its own FRONTEND_URL, which is the production site even
// for a local backend. In order:
//
//   - ACADEMY_WEB_URL, if set: an explicit web app location.
//   - The API URL, if it isn't the production default: a local web app (the
//     Vite dev server) serves the site and proxies /api on the same origin.
//   - Otherwise the link as the server sent it.
//
// The link keeps its path and query; only scheme and host change.
func webLink(apiURL, link string) string {
	base := strings.TrimRight(os.Getenv("ACADEMY_WEB_URL"), "/")
	if base == "" && strings.TrimRight(apiURL, "/") != defaultAPIURL {
		base = apiURL
	}
	if base == "" || link == "" {
		return link
	}
	target, err := url.Parse(link)
	if err != nil || target.Host == "" {
		return link
	}
	site, err := url.Parse(base)
	if err != nil || site.Host == "" {
		return link
	}
	target.Scheme, target.Host = site.Scheme, site.Host
	return target.String()
}
