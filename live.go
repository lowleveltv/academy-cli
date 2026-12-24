package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// liveReporter sends a run's progress to the server as it happens, so the
// module page in the browser can show each step finishing. It is best
// effort: events go out from a background goroutine, in order, and a slow or
// failing server never delays or fails the run. The run's result is still
// recorded only by the final POST to runs/.
type liveReporter struct {
	client   *Client
	path     string
	base     map[string]any
	events   chan map[string]any
	done     chan struct{}
	disabled bool
}

func newRunID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("t%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func newLiveReporter(client *Client, moduleID LabID, version int, mode, runID string) *liveReporter {
	// A separate client with a short timeout: a hung request must not hold up
	// the final submit, which waits for the queue to drain.
	c := *client
	c.HTTP = &http.Client{Timeout: 10 * time.Second}
	l := &liveReporter{
		client: &c,
		path:   fmt.Sprintf("modules/%s/runs/live/", moduleID),
		base:   map[string]any{"run_id": runID, "version": version, "mode": mode},
		events: make(chan map[string]any, 64),
		done:   make(chan struct{}),
	}
	go l.loop()
	return l
}

func (l *liveReporter) loop() {
	defer close(l.done)
	for event := range l.events {
		if l.disabled {
			continue
		}
		body := make(map[string]any, len(l.base)+len(event))
		for k, v := range l.base {
			body[k] = v
		}
		for k, v := range event {
			body[k] = v
		}
		err := l.client.do("POST", l.path, body, nil)
		var apiErr *APIError
		// A 4xx won't get better for later events (an older server without
		// the endpoint, a check edited mid-run); stop sending.
		if errors.As(err, &apiErr) && apiErr.Status >= 400 && apiErr.Status < 500 {
			l.disabled = true
		}
	}
}

// send queues an event, dropping it if the queue is full rather than blocking.
func (l *liveReporter) send(event map[string]any) {
	select {
	case l.events <- event:
	default:
	}
}

func (l *liveReporter) started() { l.send(map[string]any{"event": "started"}) }
func (l *liveReporter) stepStarted(name string) {
	l.send(map[string]any{"event": "step_started", "name": name})
}
func (l *liveReporter) stepFinished(result StepResult) {
	l.send(map[string]any{"event": "step_finished", "name": result.Name, "result": result})
}

// close waits briefly for queued events, so the page sees the last step
// before the run's final result.
func (l *liveReporter) close(wait time.Duration) {
	close(l.events)
	select {
	case <-l.done:
	case <-time.After(wait):
	}
}
