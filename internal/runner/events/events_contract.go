// Package events models ansible-runner job events and status messages as
// they appear in the worker output stream and in artifacts/<ident>/job_events.
//
// CONTRACT FILE (owned by Lane A). Other lanes code against these types.
// Lane B adds typed event_data structs in other files of this package.
package events

import "encoding/json"

// Event is one job_event line. EventData stays raw here; typed accessors for
// each event type (playbook_on_start, runner_on_ok, ...) live in Lane B files.
type Event struct {
	UUID        string          `json:"uuid"`
	Counter     int             `json:"counter"`
	Stdout      string          `json:"stdout"`
	StartLine   int             `json:"start_line"`
	EndLine     int             `json:"end_line"`
	RunnerIdent string          `json:"runner_ident"`
	Event       string          `json:"event"`
	PID         int             `json:"pid"`
	Created     string          `json:"created"`
	ParentUUID  string          `json:"parent_uuid,omitempty"`
	EventData   json.RawMessage `json:"event_data,omitempty"`
}

// Status is a runner status message ({"status": "starting"|"running"|
// "successful"|"failed"|"timeout"|"canceled"|"error", ...}). Raw keeps the full
// object; it may contain env and command for "starting", so callers must never
// persist Raw.
type Status struct {
	Status      string          `json:"status"`
	RunnerIdent string          `json:"runner_ident"`
	Raw         json.RawMessage `json:"-"`
}

// EventSink receives events and status changes in stream order. Returning an
// error aborts decoding.
type EventSink interface {
	Event(ev Event) error
	Status(st Status) error
}
