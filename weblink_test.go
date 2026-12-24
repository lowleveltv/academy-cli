package main

import "testing"

func TestWebLink(t *testing.T) {
	const prodLogin = "https://lowlevel.academy/cli/activate?code=BCDF-GHJK"
	cases := []struct {
		name, webEnv, api, link, want string
	}{
		{"production keeps the server's link", "", defaultAPIURL, prodLogin, prodLogin},
		{"production with a trailing slash", "", defaultAPIURL + "/", prodLogin, prodLogin},
		{"a local API sends links to its own origin", "", "http://localhost:5173", prodLogin, "http://localhost:5173/cli/activate?code=BCDF-GHJK"},
		{"staging", "", "https://staging.lowlevel.academy", "https://lowlevel.academy/v2/courses/x", "https://staging.lowlevel.academy/v2/courses/x"},
		{"ACADEMY_WEB_URL wins", "http://localhost:5173/", "http://localhost:8000", prodLogin, "http://localhost:5173/cli/activate?code=BCDF-GHJK"},
		{"ACADEMY_WEB_URL applies in production too", "https://preview.example", defaultAPIURL, prodLogin, "https://preview.example/cli/activate?code=BCDF-GHJK"},
		{"an empty link stays empty", "", "http://localhost:5173", "", ""},
		{"a relative link is left alone", "", "http://localhost:5173", "/pricing", "/pricing"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("ACADEMY_WEB_URL", c.webEnv)
			if got := webLink(c.api, c.link); got != c.want {
				t.Fatalf("webLink(%q, %q) = %q, want %q", c.api, c.link, got, c.want)
			}
		})
	}
}
