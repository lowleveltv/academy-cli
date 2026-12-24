package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Client talks to the Low Level Academy API under /api/cli/.
type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

func newClient(cfg *Config) *Client {
	return &Client{
		BaseURL: strings.TrimRight(cfg.apiURL(), "/"),
		Token:   cfg.Token,
		HTTP:    &http.Client{Timeout: 60 * time.Second},
	}
}

// APIError is a non-2xx response. Code carries the RFC 8628 error string for
// the device-login endpoints and the message otherwise.
type APIError struct {
	Status int
	Code   string
	Body   map[string]any
}

func (e *APIError) Error() string {
	switch e.Status {
	case http.StatusUnauthorized:
		return "not logged in or token revoked; run `academy login`"
	}
	if e.Code != "" {
		return e.Code
	}
	return fmt.Sprintf("server returned %d", e.Status)
}

var errNotLoggedIn = errors.New("not logged in; run `academy login` first")

func (c *Client) do(method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, c.BaseURL+"/api/cli/"+strings.TrimLeft(path, "/"), reader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	c.setHeaders(req)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("could not reach %s: %w", c.BaseURL, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}

	if resp.StatusCode >= 300 {
		return newAPIError(resp.StatusCode, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("unexpected response from server: %w", err)
		}
	}
	return nil
}

// features is what this CLI tells the server it can do, so the server can
// refuse a lab an older CLI would get wrong instead of half-running it.
const features = "file-downloads"

func (c *Client) setHeaders(req *http.Request) {
	req.Header.Set("User-Agent", "academy/"+version)
	req.Header.Set("X-Academy-Features", features)
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
}

func newAPIError(status int, data []byte) *APIError {
	apiErr := &APIError{Status: status}
	var payload map[string]any
	if json.Unmarshal(data, &payload) == nil {
		apiErr.Body = payload
		if v, ok := payload["error"].(string); ok {
			apiErr.Code = v
		}
		if apiErr.Code == "" {
			if detail, ok := payload["detail"].(string); ok {
				apiErr.Code = detail
			}
		}
	}
	return apiErr
}

// download streams an API file into w, reading at most limit bytes, and
// returns how many it read. An error response is returned as an *APIError.
func (c *Client) download(path string, w io.Writer, limit int64) (int64, error) {
	req, err := http.NewRequest("GET", c.BaseURL+"/api/cli/"+strings.TrimLeft(path, "/"), nil)
	if err != nil {
		return 0, err
	}
	c.setHeaders(req)
	// Never follow a redirect with the token attached; the file route
	// doesn't redirect, so a 3xx is reported as an error instead.
	noRedirects := *c.HTTP
	noRedirects.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	// The usual 60s covers the whole body, too short for a large file on a
	// slow connection.
	noRedirects.Timeout = 10 * time.Minute
	resp, err := noRedirects.Do(req)
	if err != nil {
		return 0, fmt.Errorf("could not reach %s: %w", c.BaseURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		return 0, newAPIError(resp.StatusCode, data)
	}
	return io.Copy(w, io.LimitReader(resp.Body, limit))
}

func (c *Client) requireAuth() error {
	if c.Token == "" {
		return errNotLoggedIn
	}
	return nil
}

// --- Response shapes ------------------------------------------------------

type DeviceStart struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	Interval                int    `json:"interval"`
	ExpiresIn               int    `json:"expires_in"`
}

type DeviceToken struct {
	Token    string `json:"token"`
	Username string `json:"username"`
}

type WhoAmIResponse struct {
	Username string `json:"username"`
	XP       int    `json:"xp"`
	Paid     bool   `json:"paid"`
	Staff    bool   `json:"staff"`
}

type ModuleSummary struct {
	ID       LabID  `json:"id"`
	Section  int    `json:"section"`
	Number   int    `json:"number"`
	Title    string `json:"title"`
	Type     string `json:"type"`
	HasCheck bool   `json:"has_check"`
	Complete bool   `json:"complete"`
	Locked   bool   `json:"locked"`
}

type CourseProgress struct {
	Course struct {
		ID    LabID  `json:"id"`
		Title string `json:"title"`
	} `json:"course"`
	HasToolchain bool            `json:"has_toolchain"`
	Modules      []ModuleSummary `json:"modules"`
}

// CheckFile is a file `academy init` writes: from Content, or, when URL is
// set, downloaded from the API and checked against Size and SHA256.
type CheckFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Mode    string `json:"mode"`
	URL     string `json:"url"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
}

type CheckStep struct {
	Name    string `json:"name"`
	Run     string `json:"run"`
	Timeout int    `json:"timeout"`
}

type ModuleCheck struct {
	Module struct {
		ID          LabID  `json:"id"`
		Title       string `json:"title"`
		Section     int    `json:"section"`
		Number      int    `json:"number"`
		CourseID    LabID  `json:"course_id"`
		CourseTitle string `json:"course_title"`
		URL         string `json:"url"`
	} `json:"module"`
	Version  int  `json:"version"`
	Complete bool `json:"complete"`
	// UsesShell: some checks look at the commands you ran, recorded by
	// `academy shell`.
	UsesShell bool `json:"uses_shell"`
	// Workspace, if set, is the folder name the lab uses in the browser
	// terminal (its hints say ~/<workspace>), so init uses the same.
	Workspace string      `json:"workspace"`
	Files     []CheckFile `json:"files"`
	Steps     []CheckStep `json:"steps"`
}

// StepResult is what the CLI reports for each command it ran.
type StepResult struct {
	Name       string `json:"name"`
	ExitCode   int    `json:"exit_code"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	TimedOut   bool   `json:"timed_out"`
	Error      string `json:"error,omitempty"`
	DurationMS int    `json:"duration_ms"`
}

type EvaluatedStep struct {
	Name     string         `json:"name"`
	Status   string         `json:"status"`
	Failures []string       `json:"failures"`
	Hint     string         `json:"hint"`
	Metrics  map[string]any `json:"metrics"`
}

type NextModule struct {
	ID       LabID  `json:"id"`
	Title    string `json:"title"`
	Section  int    `json:"section"`
	Number   int    `json:"number"`
	Type     string `json:"type"`
	HasCheck bool   `json:"has_check"`
}

type RunResponse struct {
	Passed          bool            `json:"passed"`
	Mode            string          `json:"mode"`
	Steps           []EvaluatedStep `json:"steps"`
	Metrics         map[string]any  `json:"metrics"`
	Completed       bool            `json:"completed"`
	AlreadyComplete bool            `json:"already_complete"`
	XP              int             `json:"xp"`
	XPAwarded       int             `json:"xp_awarded"`
	NextModule      *NextModule     `json:"next_module"`
}

type Toolchain struct {
	Course struct {
		ID    LabID  `json:"id"`
		Title string `json:"title"`
	} `json:"course"`
	Tools []struct {
		Name    string `json:"name"`
		Command string `json:"command"`
	} `json:"tools"`
}

type ToolStatus struct {
	Name        string `json:"name"`
	Required    bool   `json:"required"`
	OK          bool   `json:"ok"`
	Version     string `json:"version"`
	Problem     string `json:"problem"`
	InstallHint string `json:"install_hint"`
}

type DoctorResponse struct {
	OK    bool         `json:"ok"`
	Tools []ToolStatus `json:"tools"`
}

func clientInfo() map[string]string {
	return map[string]string{"cli_version": version, "os": goos(), "arch": goarch()}
}
