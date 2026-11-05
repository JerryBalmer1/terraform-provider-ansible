package events

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// goldenEvents returns the job events of a captured worker stream (lines
// with an "event" key, keepalives excluded).
func goldenEvents(t *testing.T, scenario string) []Event {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "testdata", scenario, "worker.bin"))
	if err != nil {
		t.Fatal(err)
	}
	var out []Event
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var probe map[string]json.RawMessage
		if json.Unmarshal(sc.Bytes(), &probe) != nil {
			continue // base64 payload
		}
		if _, ok := probe["event"]; !ok {
			continue
		}
		var ev Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatal(err)
		}
		out = append(out, ev)
	}
	return out
}

func TestParseEveryGoldenEvent(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range []string{"basic", "secrets"} {
		for _, ev := range goldenEvents(t, s) {
			v, err := ParseEventData(ev)
			if err != nil {
				t.Fatalf("%s #%d: %v", ev.Event, ev.Counter, err)
			}
			if _, unknown := v.(*UnknownData); unknown {
				t.Errorf("observed event type %s is not modelled", ev.Event)
			}
			seen[ev.Event] = true
		}
	}
	for _, typ := range []string{
		PlaybookOnStart, PlaybookOnPlayStart, PlaybookOnTaskStart, RunnerOnStart, RunnerOnOK,
		RunnerOnFailed, RunnerOnSkipped, RunnerOnUnreachable, RunnerItemOnOK, PlaybookOnNotify,
		Warning, PlaybookOnNoHostsMatched, PlaybookOnStats,
		// Verbose: the goldens no longer carry an ssh key, which was what produced
		// one ("Identity added"); stream.TestDockerWorkerSSHKey asserts it instead.
	} {
		if !seen[typ] {
			t.Errorf("expected %s in goldens", typ)
		}
	}
}

func TestTypedFieldsFromGolden(t *testing.T) {
	var stats *PlaybookOnStatsData
	var failed *RunnerOnFailedData
	var unreachable *RunnerOnUnreachableData
	var handler *PlaybookOnTaskStartData
	var notify *PlaybookOnNotifyData
	var warning *DisplayData
	for _, ev := range goldenEvents(t, "basic") {
		v, _ := ParseEventData(ev)
		switch x := v.(type) {
		case *PlaybookOnStatsData:
			stats = x
		case *RunnerOnFailedData:
			failed = x
		case *RunnerOnUnreachableData:
			unreachable = x
		case *PlaybookOnTaskStartData:
			if x.IsConditional {
				handler = x
			}
		case *PlaybookOnNotifyData:
			notify = x
		case *DisplayData:
			if ev.Event == Warning {
				warning = x
			}
		}
	}
	if stats == nil || failed == nil || unreachable == nil || handler == nil || notify == nil || warning == nil {
		t.Fatal("missing typed events")
	}
	wantHosts := map[string]HostStats{
		"localhost":   {OK: 8, Changed: 3, Skipped: 1, Ignored: 1, Processed: 1},
		"unreachable": {OK: 3, Dark: 1, Processed: 1},
	}
	if got := stats.Hosts(); !reflect.DeepEqual(got, wantHosts) {
		t.Errorf("stats hosts %+v", got)
	}
	if string(stats.ArtifactData["tpa_result"]) != "84" {
		t.Errorf("artifact_data %s", stats.ArtifactData["tpa_result"])
	}
	if !failed.IgnoreErrors || failed.Host != "localhost" || failed.Task != "ignored failure" || failed.Duration == 0 || failed.EventLoop != nil {
		t.Errorf("failed %+v", failed)
	}
	var res struct {
		RC int `json:"rc"`
	}
	if json.Unmarshal(failed.Res, &res) != nil || res.RC != 1 {
		t.Errorf("failed res %s", failed.Res)
	}
	if unreachable.Host != "unreachable" || unreachable.PlayPattern != "all" {
		t.Errorf("unreachable %+v", unreachable)
	}
	if handler.Name != "tpa handler" || notify.Handler != "tpa handler" || !warning.Warning {
		t.Errorf("handler %+v notify %+v warning %+v", handler, notify, warning)
	}
}

func TestParseUnknownAndEmpty(t *testing.T) {
	v, err := ParseEventData(Event{Event: "something_new", EventData: json.RawMessage(`{"host": "h", "x": 1, "play": "p"}`)})
	if err != nil {
		t.Fatal(err)
	}
	u := v.(*UnknownData)
	if u.Play != "p" || string(u.Fields["x"]) != "1" {
		t.Errorf("%+v", u)
	}
	if v, err := ParseEventData(Event{Event: Verbose}); err != nil || v.(*DisplayData) == nil {
		t.Errorf("verbose: %v %v", v, err)
	}
	if _, err := ParseEventData(Event{Event: RunnerOnOK, EventData: json.RawMessage(`{"host": 1}`)}); err == nil {
		t.Error("expected type error")
	}
}
