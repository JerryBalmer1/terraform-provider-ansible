package events

import (
	"encoding/json"
	"fmt"
)

// Event type names emitted by ansible-runner's awx_display callback
// (ansible-runner 2.4.3) plus the worker-only keepalive. Types marked
// "observed" appear in testdata/*/worker.bin.
const (
	PlaybookOnStart            = "playbook_on_start"      // observed
	PlaybookOnPlayStart        = "playbook_on_play_start" // observed
	PlaybookOnTaskStart        = "playbook_on_task_start" // observed (also handlers, is_conditional=true)
	PlaybookOnHandlerTaskStart = "playbook_on_handler_task_start"
	PlaybookOnCleanupTaskStart = "playbook_on_cleanup_task_start"
	PlaybookOnVarsPrompt       = "playbook_on_vars_prompt"
	PlaybookOnInclude          = "playbook_on_include"
	PlaybookOnNotify           = "playbook_on_notify"           // observed
	PlaybookOnNoHostsMatched   = "playbook_on_no_hosts_matched" // observed
	PlaybookOnNoHostsRemaining = "playbook_on_no_hosts_remaining"
	PlaybookOnStats            = "playbook_on_stats" // observed
	PlaybookOnImportForHost    = "playbook_on_import_for_host"
	PlaybookOnNotImportForHost = "playbook_on_not_import_for_host"
	PlaybookOnSetup            = "playbook_on_setup"

	RunnerOnStart       = "runner_on_start"       // observed
	RunnerOnOK          = "runner_on_ok"          // observed
	RunnerOnFailed      = "runner_on_failed"      // observed
	RunnerOnSkipped     = "runner_on_skipped"     // observed
	RunnerOnUnreachable = "runner_on_unreachable" // observed
	RunnerOnNoHosts     = "runner_on_no_hosts"
	RunnerOnAsyncPoll   = "runner_on_async_poll"
	RunnerOnAsyncOK     = "runner_on_async_ok"
	RunnerOnAsyncFailed = "runner_on_async_failed"
	RunnerOnFileDiff    = "runner_on_file_diff"
	RunnerItemOnOK      = "runner_item_on_ok" // observed
	RunnerItemOnFailed  = "runner_item_on_failed"
	RunnerItemOnSkipped = "runner_item_on_skipped"
	RunnerRetry         = "runner_retry"

	Verbose       = "verbose" // observed (no event_data, no pid)
	Debug         = "debug"
	Deprecated    = "deprecated"
	Warning       = "warning" // observed
	SystemWarning = "system_warning"
	Error         = "error"

	Keepalive = "keepalive" // worker stream only; Decode drops it
)

// Context is the global context merged into every event_data while in
// scope (playbook, play, task). Fields are empty when out of scope.
type Context struct {
	UUID           string `json:"uuid,omitempty"`
	Playbook       string `json:"playbook,omitempty"`
	PlaybookUUID   string `json:"playbook_uuid,omitempty"`
	Play           string `json:"play,omitempty"`
	PlayUUID       string `json:"play_uuid,omitempty"`
	PlayPattern    string `json:"play_pattern,omitempty"`
	Task           string `json:"task,omitempty"`
	TaskUUID       string `json:"task_uuid,omitempty"`
	TaskAction     string `json:"task_action,omitempty"`
	ResolvedAction string `json:"resolved_action,omitempty"`
	// TaskArgs is "k=v, ..." only when DISPLAY_ARGS_TO_STDOUT, else "".
	TaskArgs     string `json:"task_args,omitempty"`
	TaskPath     string `json:"task_path,omitempty"`
	Role         string `json:"role,omitempty"`
	ResolvedRole string `json:"resolved_role,omitempty"`
}

// HostResult is shared by the per-host runner_on_* results.
type HostResult struct {
	Context
	Host       string `json:"host"`
	RemoteAddr string `json:"remote_addr,omitempty"`
	// Res is the module result. It is {"censored": "..."} for no_log tasks
	// and absent when larger than MAX_EVENT_RES.
	Res      json.RawMessage `json:"res,omitempty"`
	Start    string          `json:"start,omitempty"`
	End      string          `json:"end,omitempty"`
	Duration float64         `json:"duration,omitempty"`
	// EventLoop is the task's loop_with ("items", ...) or nil.
	EventLoop *string `json:"event_loop,omitempty"`
}

// PlaybookOnStartData is playbook_on_start (uuid = playbook_uuid).
type PlaybookOnStartData struct{ Context }

// PlaybookOnPlayStartData is playbook_on_play_start.
type PlaybookOnPlayStartData struct {
	Context
	Name    string `json:"name"`
	Pattern string `json:"pattern"`
}

// PlaybookOnTaskStartData is playbook_on_task_start (also emitted for
// handlers and cleanup tasks with IsConditional true) and the
// handler/cleanup variants.
type PlaybookOnTaskStartData struct {
	Context
	Name          string `json:"name"`
	IsConditional bool   `json:"is_conditional"`
}

// PlaybookOnVarsPromptData is playbook_on_vars_prompt.
type PlaybookOnVarsPromptData struct {
	Context
	VarName  string          `json:"varname"`
	Private  bool            `json:"private"`
	Prompt   string          `json:"prompt"`
	Encrypt  json.RawMessage `json:"encrypt,omitempty"`
	Confirm  bool            `json:"confirm"`
	SaltSize json.RawMessage `json:"salt_size,omitempty"`
	Salt     json.RawMessage `json:"salt,omitempty"`
	Default  json.RawMessage `json:"default,omitempty"`
	Unsafe   json.RawMessage `json:"unsafe,omitempty"`
}

// PlaybookOnIncludeData is playbook_on_include.
type PlaybookOnIncludeData struct {
	Context
	IncludedFile string `json:"included_file"`
}

// PlaybookOnNotifyData is playbook_on_notify.
type PlaybookOnNotifyData struct {
	Context
	Host    string `json:"host"`
	Handler string `json:"handler"`
}

// HostCounts maps host name to a count.
type HostCounts map[string]int

// PlaybookOnStatsData is playbook_on_stats: the PLAY RECAP per host.
type PlaybookOnStatsData struct {
	Context
	OK        HostCounts `json:"ok"`
	Changed   HostCounts `json:"changed"`
	Failures  HostCounts `json:"failures"`
	Dark      HostCounts `json:"dark"` // unreachable
	Skipped   HostCounts `json:"skipped"`
	Rescued   HostCounts `json:"rescued"`
	Ignored   HostCounts `json:"ignored"`
	Processed HostCounts `json:"processed"`
	// ArtifactData is the aggregated set_stats data.
	ArtifactData map[string]json.RawMessage `json:"artifact_data,omitempty"`
}

// HostStats is one host's row of PlaybookOnStatsData.
type HostStats struct {
	OK, Changed, Failures, Dark, Skipped, Rescued, Ignored, Processed int
}

// Hosts returns the per-host stats, one entry for every host in any map.
func (s PlaybookOnStatsData) Hosts() map[string]HostStats {
	out := map[string]HostStats{}
	add := func(m HostCounts, f func(*HostStats, int)) {
		for h, n := range m {
			hs := out[h]
			f(&hs, n)
			out[h] = hs
		}
	}
	add(s.OK, func(h *HostStats, n int) { h.OK = n })
	add(s.Changed, func(h *HostStats, n int) { h.Changed = n })
	add(s.Failures, func(h *HostStats, n int) { h.Failures = n })
	add(s.Dark, func(h *HostStats, n int) { h.Dark = n })
	add(s.Skipped, func(h *HostStats, n int) { h.Skipped = n })
	add(s.Rescued, func(h *HostStats, n int) { h.Rescued = n })
	add(s.Ignored, func(h *HostStats, n int) { h.Ignored = n })
	add(s.Processed, func(h *HostStats, n int) { h.Processed = n })
	return out
}

// RunnerOnStartData is runner_on_start.
type RunnerOnStartData struct {
	Context
	Host string `json:"host"`
}

// RunnerOnOKData is runner_on_ok.
type RunnerOnOKData struct{ HostResult }

// RunnerOnFailedData is runner_on_failed.
type RunnerOnFailedData struct {
	HostResult
	IgnoreErrors bool `json:"ignore_errors"`
}

// RunnerOnSkippedData is runner_on_skipped (no res).
type RunnerOnSkippedData struct{ HostResult }

// RunnerOnUnreachableData is runner_on_unreachable.
type RunnerOnUnreachableData struct{ HostResult }

// RunnerOnAsyncData is runner_on_async_poll/ok/failed.
type RunnerOnAsyncData struct {
	Context
	Host string          `json:"host"`
	Res  json.RawMessage `json:"res,omitempty"`
	JID  string          `json:"jid,omitempty"`
}

// RunnerOnFileDiffData is runner_on_file_diff.
type RunnerOnFileDiffData struct {
	Context
	Host string          `json:"host"`
	Diff json.RawMessage `json:"diff,omitempty"`
}

// RunnerItemData is runner_item_on_ok/failed/skipped and runner_retry.
type RunnerItemData struct {
	Context
	Host string          `json:"host"`
	Res  json.RawMessage `json:"res,omitempty"`
}

// DisplayData is verbose/debug/deprecated/warning/system_warning/error and
// other display-only events. For warning, Warning is true; most have no
// specific keys and the text is Event.Stdout.
type DisplayData struct {
	Context
	Warning    bool `json:"warning,omitempty"`
	Deprecated bool `json:"deprecated,omitempty"`
}

// HostOnlyData is the legacy events that carry at most a host.
type HostOnlyData struct {
	Context
	Host string `json:"host,omitempty"`
}

// UnknownData is returned for event types this package does not model.
type UnknownData struct {
	Context
	Fields map[string]json.RawMessage
}

// ParseEventData decodes ev.EventData into the typed struct for ev.Event and
// returns a pointer to it (for example *RunnerOnOKData). Unmodelled types
// yield *UnknownData. Missing event_data (verbose) decodes as zero values.
func ParseEventData(ev Event) (any, error) {
	var v any
	switch ev.Event {
	case PlaybookOnStart:
		v = &PlaybookOnStartData{}
	case PlaybookOnPlayStart:
		v = &PlaybookOnPlayStartData{}
	case PlaybookOnTaskStart, PlaybookOnHandlerTaskStart, PlaybookOnCleanupTaskStart:
		v = &PlaybookOnTaskStartData{}
	case PlaybookOnVarsPrompt:
		v = &PlaybookOnVarsPromptData{}
	case PlaybookOnInclude:
		v = &PlaybookOnIncludeData{}
	case PlaybookOnNotify:
		v = &PlaybookOnNotifyData{}
	case PlaybookOnStats:
		v = &PlaybookOnStatsData{}
	case PlaybookOnNoHostsMatched, PlaybookOnNoHostsRemaining,
		PlaybookOnImportForHost, PlaybookOnNotImportForHost, PlaybookOnSetup, RunnerOnNoHosts:
		v = &HostOnlyData{}
	case RunnerOnStart:
		v = &RunnerOnStartData{}
	case RunnerOnOK:
		v = &RunnerOnOKData{}
	case RunnerOnFailed:
		v = &RunnerOnFailedData{}
	case RunnerOnSkipped:
		v = &RunnerOnSkippedData{}
	case RunnerOnUnreachable:
		v = &RunnerOnUnreachableData{}
	case RunnerOnAsyncPoll, RunnerOnAsyncOK, RunnerOnAsyncFailed:
		v = &RunnerOnAsyncData{}
	case RunnerOnFileDiff:
		v = &RunnerOnFileDiffData{}
	case RunnerItemOnOK, RunnerItemOnFailed, RunnerItemOnSkipped, RunnerRetry:
		v = &RunnerItemData{}
	case Verbose, Debug, Deprecated, Warning, SystemWarning, Error:
		v = &DisplayData{}
	default:
		u := &UnknownData{}
		if len(ev.EventData) > 0 {
			if err := json.Unmarshal(ev.EventData, &u.Context); err != nil {
				return nil, fmt.Errorf("events: %s event_data: %w", ev.Event, err)
			}
			if err := json.Unmarshal(ev.EventData, &u.Fields); err != nil {
				return nil, fmt.Errorf("events: %s event_data: %w", ev.Event, err)
			}
		}
		return u, nil
	}
	if len(ev.EventData) > 0 && string(ev.EventData) != "null" {
		if err := json.Unmarshal(ev.EventData, v); err != nil {
			return nil, fmt.Errorf("events: %s event_data: %w", ev.Event, err)
		}
	}
	return v, nil
}
