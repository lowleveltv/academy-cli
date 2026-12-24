package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// LabID names a lab (or, for status/doctor, a course): a v1 module or course
// id, which is a positive whole number, or a v2 lab's UUID, which the server
// derives from the course and lesson. The server sends the first as a JSON
// number and the second as a string; both decode into a LabID.
type LabID string

var (
	uuidRE = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	slugRE = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
)

// parseLabID accepts a positive number or a UUID, and nothing else: the id
// goes into API paths, so anything that could change the path is refused.
func parseLabID(raw string) (LabID, bool) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if n, err := strconv.Atoi(raw); err == nil && n > 0 && strconv.Itoa(n) == raw {
		return LabID(raw), true
	}
	if uuidRE.MatchString(raw) {
		return LabID(raw), true
	}
	return "", false
}

// parseCourseID is parseLabID plus a v2 course's slug (computer-fundamentals),
// which `academy status` and `academy doctor` also accept.
func parseCourseID(raw string) (LabID, bool) {
	if id, ok := parseLabID(raw); ok {
		return id, true
	}
	if raw = strings.TrimSpace(raw); slugRE.MatchString(raw) {
		return LabID(raw), true
	}
	return "", false
}

func (id *LabID) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*id = ""
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(data, &n); err == nil {
		if n.String() == "0" {
			*id = ""
		} else {
			*id = LabID(n.String())
		}
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return fmt.Errorf("lab id must be a number or a string, got %s", data)
	}
	*id = LabID(s)
	return nil
}

// MarshalJSON writes number ids as numbers, so a workspace file this CLI
// writes for a v1 lab still reads in an older CLI.
func (id LabID) MarshalJSON() ([]byte, error) {
	if n, err := strconv.Atoi(string(id)); err == nil && n > 0 {
		return []byte(string(id)), nil
	}
	return json.Marshal(string(id))
}
