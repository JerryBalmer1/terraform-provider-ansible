package container

import (
	"bufio"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeDocker is a minimal Docker Engine API served over HTTP, so the container target runs
// through the real moby client without Docker installed. It implements only the endpoints the
// target calls: ping, version, image inspect and pull, container create, attach (a hijacked
// connection carrying stdcopy frames), start, wait, kill, stop, remove and list.
type fakeDocker struct {
	t   *testing.T
	srv *httptest.Server

	mu         sync.Mutex
	calls      []fakeCall
	images     map[string]bool
	containers map[string]*fakeContainer
	nextID     int

	// Behaviour knobs, set before the test calls the target.
	pullStatus int // non-zero: image pull answers with this status
	// pullMessage replaces the default failure text of a failed pull and of a failed distribution inspect.
	pullMessage string
	distStatus  int // non-zero: distribution inspect answers with this status (0 = 200)
	// The engine's self-description in the version response. The default is what Docker Desktop
	// 4.78.0 reports (measured): a platform name and an "Engine" component.
	versionPlatform   string   // "" = "Docker Desktop 4.78.0 (229452)"
	versionComponents []string // nil = ["Engine"]; Podman reports "Podman Engine"
	versionStatus     int      // non-zero: the version call answers with this status
	// pullEchoAuth makes a failed pull put the decoded X-Registry-Auth in its message, the way
	// a careless registry could, so a test can prove the target does not pass it on.
	pullEchoAuth bool
	pullAuth     []pullAuthSeen // one entry per image pull request
	createStatus int            // non-zero: container create answers with this status
	startStatus  int            // non-zero: container start answers with this status
	listStatus   int            // non-zero: container list answers with this status
	stopStatus   int            // non-zero: container stop answers with this status
	removeStatus int            // non-zero: container remove answers with this status
	exitCode     int            // the worker's exit code
	stdout       string         // written to the worker's stdout before the exit
	stderr       string         // written to the worker's stderr before the exit
	echoStdin    bool           // copy stdin to stdout until stdin ends, then exit
	hold         bool           // keep running until killed or stopped
	// attachGap pauses the attach handler right after it sends the 101 reply, the way a busy
	// CI runner can delay that goroutine between the reply and its next statement.
	attachGap time.Duration
}

// pullAuthSeen is what one image pull request carried in X-Registry-Auth.
type pullAuthSeen struct {
	Present bool
	Raw     string
	Decoded registryAuthBody
}

// registryAuthBody is the JSON the engine API expects inside X-Registry-Auth.
type registryAuthBody struct {
	Username      string `json:"username"`
	Password      string `json:"password"`
	ServerAddress string `json:"serveraddress"`
}

// pullAuths returns a copy of what each pull request carried.
func (f *fakeDocker) pullAuths() []pullAuthSeen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]pullAuthSeen(nil), f.pullAuth...)
}

type fakeCall struct {
	Method string
	Path   string // without the /vX.Y prefix
	Query  string
}

func (c fakeCall) String() string { return c.Method + " " + c.Path }

// fakeCreate is the part of the create request the tests assert on.
type fakeCreate struct {
	Image       string            `json:"Image"`
	Cmd         []string          `json:"Cmd"`
	Env         []string          `json:"Env"`
	Labels      map[string]string `json:"Labels"`
	AttachStdin bool              `json:"AttachStdin"`
	OpenStdin   bool              `json:"OpenStdin"`
	StdinOnce   bool              `json:"StdinOnce"`
	Tty         bool              `json:"Tty"`
	HostConfig  struct {
		NetworkMode string `json:"NetworkMode"`
	} `json:"HostConfig"`
}

type fakeContainer struct {
	id       string
	create   fakeCreate
	started  chan struct{}
	killed   chan struct{} // closed by kill or stop
	exited   chan struct{}
	stdinEnd chan struct{} // closed when the client closes its write half
	exit     int

	attached net.Conn
	// What the tests read back.
	stdin   strings.Builder
	didKill bool
	didStop bool
	stopT   string
	rmQuery string
	removed bool
}

var versionPrefix = regexp.MustCompile(`^/v[0-9]+\.[0-9]+`)

func newFakeDocker(t *testing.T) *fakeDocker {
	t.Helper()
	f := &fakeDocker{t: t, images: map[string]bool{}, containers: map[string]*fakeContainer{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	// Runs before srv.Close: a failed test can leave a held worker whose wait request would
	// otherwise block the server shutdown.
	t.Cleanup(func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, c := range f.containers {
			f.release(c)
		}
	})
	// A developer's own Docker settings must not leak into the client.
	t.Setenv("DOCKER_TLS_VERIFY", "")
	t.Setenv("DOCKER_CERT_PATH", "")
	t.Setenv("DOCKER_API_VERSION", "")
	return f
}

// host is the value for RunOpts.EngineHost or Target.EngineHost.
func (f *fakeDocker) host() string { return "tcp://" + f.srv.Listener.Addr().String() }

// addContainer puts a container in the engine, as if an earlier Run had created it.
func (f *fakeDocker) addContainer(labels map[string]string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.newContainerLocked(fakeCreate{Labels: labels}).id
}

func (f *fakeDocker) newContainerLocked(c fakeCreate) *fakeContainer {
	f.nextID++
	ctr := &fakeContainer{
		id:       fmt.Sprintf("fake%04d", f.nextID),
		create:   c,
		started:  make(chan struct{}),
		killed:   make(chan struct{}),
		exited:   make(chan struct{}),
		stdinEnd: make(chan struct{}),
	}
	f.containers[ctr.id] = ctr
	return ctr
}

func (f *fakeDocker) callPaths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.calls))
	for i, c := range f.calls {
		out[i] = c.String()
	}
	return out
}

// count reports how many calls matched "METHOD /path" (the path is a prefix match).
func (f *fakeDocker) count(prefix string) int {
	n := 0
	for _, c := range f.callPaths() {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

// index returns the position of the first call that starts with prefix, or -1.
func (f *fakeDocker) index(prefix string) int {
	for i, c := range f.callPaths() {
		if strings.HasPrefix(c, prefix) {
			return i
		}
	}
	return -1
}

func (f *fakeDocker) container(id string) *fakeContainer {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.containers[id]
}

func (f *fakeDocker) liveIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ids []string
	for id, c := range f.containers {
		if !c.removed {
			ids = append(ids, id)
		}
	}
	return ids
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"message": msg})
}

func (f *fakeDocker) serve(w http.ResponseWriter, r *http.Request) {
	path := versionPrefix.ReplaceAllString(r.URL.Path, "")
	if path != "/_ping" {
		f.mu.Lock()
		f.calls = append(f.calls, fakeCall{r.Method, path, r.URL.RawQuery})
		f.mu.Unlock()
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")

	switch {
	case path == "/_ping":
		w.Header().Set("API-Version", "1.50")
		w.Header().Set("OSType", "linux")
		w.WriteHeader(http.StatusOK)
	case path == "/version" && r.Method == http.MethodGet:
		if f.versionStatus != 0 {
			writeErr(w, f.versionStatus, "version unavailable")
			return
		}
		platform, names := f.versionPlatform, f.versionComponents
		if platform == "" {
			platform = "Docker Desktop 4.78.0 (229452)"
		}
		if names == nil {
			names = []string{"Engine"}
		}
		comps := make([]map[string]string, 0, len(names))
		for _, n := range names {
			comps = append(comps, map[string]string{"Name": n, "Version": "27.0.1"})
		}
		writeJSON(w, 200, map[string]any{"Version": "27.0.1", "ApiVersion": "1.50", "Os": "linux", "Arch": "amd64",
			"Platform": map[string]string{"Name": platform}, "Components": comps})

	case len(parts) >= 3 && parts[0] == "images" && parts[len(parts)-1] == "json" && r.Method == http.MethodGet:
		ref := strings.Join(parts[1:len(parts)-1], "/")
		f.mu.Lock()
		ok := f.images[ref]
		f.mu.Unlock()
		if !ok {
			writeErr(w, 404, "No such image: "+ref)
			return
		}
		writeJSON(w, 200, map[string]string{"Id": "sha256:feed"})
	case len(parts) >= 3 && parts[0] == "distribution" && parts[len(parts)-1] == "json" && r.Method == http.MethodGet:
		if f.distStatus != 0 {
			msg := "registry refused"
			if f.pullMessage != "" {
				msg = f.pullMessage
			}
			writeErr(w, f.distStatus, msg)
			return
		}
		writeJSON(w, 200, map[string]any{"Descriptor": map[string]any{"mediaType": "application/vnd.oci.image.index.v1+json", "digest": "sha256:feed", "size": 1}, "Platforms": []any{}})
	case path == "/images/create" && r.Method == http.MethodPost:
		seen := pullAuthSeen{}
		if vals := r.Header.Values("X-Registry-Auth"); len(vals) > 0 {
			seen.Present, seen.Raw = true, vals[0]
			if raw, err := base64.URLEncoding.DecodeString(vals[0]); err == nil {
				_ = json.Unmarshal(raw, &seen.Decoded)
			}
		}
		f.mu.Lock()
		f.pullAuth = append(f.pullAuth, seen)
		f.mu.Unlock()
		if f.pullStatus != 0 {
			msg := "pull access denied"
			if f.pullMessage != "" {
				msg = f.pullMessage
			}
			if f.pullEchoAuth {
				msg += " for " + seen.Decoded.Username + ":" + seen.Decoded.Password + " (" + seen.Raw + ")"
			}
			writeErr(w, f.pullStatus, msg)
			return
		}
		ref := r.URL.Query().Get("fromImage")
		if tag := r.URL.Query().Get("tag"); tag != "" && !strings.Contains(ref, ":") {
			ref += ":" + tag
		}
		f.mu.Lock()
		f.images[ref] = true
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"Pulling from library/x"}`+"\n"+`{"status":"Download complete"}`+"\n")

	case path == "/containers/create" && r.Method == http.MethodPost:
		if f.createStatus != 0 {
			writeErr(w, f.createStatus, "create refused")
			return
		}
		var body fakeCreate
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		f.mu.Lock()
		ctr := f.newContainerLocked(body)
		f.mu.Unlock()
		writeJSON(w, 201, map[string]any{"Id": ctr.id, "Warnings": []string{}})

	case path == "/containers/json" && r.Method == http.MethodGet:
		if f.listStatus != 0 {
			writeErr(w, f.listStatus, "list refused")
			return
		}
		f.list(w, r)

	case len(parts) == 3 && parts[0] == "containers":
		f.containerOp(w, r, parts[1], parts[2])
	case len(parts) == 2 && parts[0] == "containers" && r.Method == http.MethodDelete:
		f.remove(w, r, parts[1])
	default:
		writeErr(w, 404, "fake engine: unhandled "+r.Method+" "+path)
	}
}

func (f *fakeDocker) list(w http.ResponseWriter, r *http.Request) {
	var filters map[string]map[string]bool
	if raw := r.URL.Query().Get("filters"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &filters); err != nil {
			writeErr(w, 400, "bad filters: "+err.Error())
			return
		}
	}
	all := r.URL.Query().Get("all")
	items := []map[string]any{}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.containers {
		if c.removed {
			continue
		}
		running := false
		select {
		case <-c.started:
			select {
			case <-c.exited:
			default:
				running = true
			}
		default:
		}
		if !running && all != "1" && all != "true" {
			continue
		}
		if !matchLabels(c.create.Labels, filters["label"]) {
			continue
		}
		items = append(items, map[string]any{"Id": c.id, "Labels": c.create.Labels})
	}
	writeJSON(w, 200, items)
}

// matchLabels applies Docker's label filter: every "k" or "k=v" must match.
func matchLabels(have map[string]string, want map[string]bool) bool {
	for w := range want {
		k, v, hasV := strings.Cut(w, "=")
		got, ok := have[k]
		if !ok || (hasV && got != v) {
			return false
		}
	}
	return true
}

func (f *fakeDocker) containerOp(w http.ResponseWriter, r *http.Request, id, op string) {
	f.mu.Lock()
	ctr := f.containers[id]
	if ctr != nil && ctr.removed {
		ctr = nil
	}
	f.mu.Unlock()
	if ctr == nil {
		writeErr(w, 404, "No such container: "+id)
		return
	}
	switch op {
	case "attach":
		f.attach(w, ctr)
	case "start":
		if f.startStatus != 0 {
			writeErr(w, f.startStatus, "start refused")
			return
		}
		close(ctr.started)
		go f.runWorker(ctr)
		w.WriteHeader(http.StatusNoContent)
	case "wait":
		// Like the engine, send the headers at once: the client's ContainerWait does not
		// return until it has them, and the body follows when the container exits.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		select {
		case <-ctr.exited:
		case <-r.Context().Done():
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]int{"StatusCode": ctr.exit})
	case "kill":
		f.mu.Lock()
		ctr.didKill = true
		f.mu.Unlock()
		f.release(ctr)
		w.WriteHeader(http.StatusNoContent)
	case "stop":
		f.mu.Lock()
		ctr.didStop = true
		ctr.stopT = r.URL.Query().Get("t")
		status := f.stopStatus
		f.mu.Unlock()
		if status != 0 {
			writeErr(w, status, "stop refused")
			return
		}
		f.release(ctr)
		w.WriteHeader(http.StatusNoContent)
	default:
		writeErr(w, 404, "fake engine: unhandled container op "+op)
	}
}

func (f *fakeDocker) release(c *fakeContainer) {
	select {
	case <-c.killed:
	default:
		close(c.killed)
	}
}

func (f *fakeDocker) remove(w http.ResponseWriter, r *http.Request, id string) {
	f.mu.Lock()
	status := f.removeStatus
	ctr := f.containers[id]
	if status == 0 && (ctr == nil || ctr.removed) {
		status = 404
	}
	if status == 0 {
		ctr.removed = true
		ctr.rmQuery = r.URL.RawQuery
	}
	f.mu.Unlock()
	if status != 0 {
		writeErr(w, status, "remove: "+http.StatusText(status))
		return
	}
	f.release(ctr)
	w.WriteHeader(http.StatusNoContent)
}

// attach hijacks the connection and answers 101, the way the engine does, so the client reads
// the multiplexed output from the raw stream afterwards.
func (f *fakeDocker) attach(w http.ResponseWriter, ctr *fakeContainer) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		writeErr(w, 500, "no hijack")
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	// Publish the connection before the 101 reply: the client may start the container the moment
	// it has the reply, and runWorker must then find the connection to write to and close.
	f.mu.Lock()
	ctr.attached = conn
	f.mu.Unlock()
	_, _ = rw.WriteString("HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
	_ = rw.Flush()
	time.Sleep(f.attachGap)
	// Ownership of rw's buffered reader matters when the client already sent stdin.
	go f.readStdin(ctr, rw.Reader)
}

func (f *fakeDocker) readStdin(ctr *fakeContainer, r *bufio.Reader) {
	buf := make([]byte, 4096)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			f.mu.Lock()
			ctr.stdin.Write(buf[:n])
			f.mu.Unlock()
			if f.echoStdin {
				f.mu.Lock()
				conn := ctr.attached
				f.mu.Unlock()
				_, _ = writeFrame(conn, 1, buf[:n])
			}
		}
		if err != nil {
			close(ctr.stdinEnd)
			return
		}
	}
}

// runWorker plays the container after start: it writes the configured output, then either holds
// until killed, waits for stdin to end (echo mode), or exits at once.
func (f *fakeDocker) runWorker(ctr *fakeContainer) {
	f.mu.Lock()
	conn := ctr.attached
	f.mu.Unlock()
	if conn != nil {
		if f.stdout != "" {
			_, _ = writeFrame(conn, 1, []byte(f.stdout))
		}
		if f.stderr != "" {
			_, _ = writeFrame(conn, 2, []byte(f.stderr))
		}
	}
	switch {
	case f.hold:
		<-ctr.killed
		ctr.exit = 137
	case f.echoStdin:
		select {
		case <-ctr.stdinEnd:
			ctr.exit = f.exitCode
		case <-ctr.killed:
			ctr.exit = 137
		}
	default:
		ctr.exit = f.exitCode
	}
	if conn != nil {
		_ = conn.Close()
	}
	close(ctr.exited)
}

// writeFrame writes one stdcopy frame: stream 1 is stdout, 2 is stderr.
func writeFrame(w io.Writer, stream byte, p []byte) (int, error) {
	hdr := [8]byte{stream}
	binary.BigEndian.PutUint32(hdr[4:], uint32(len(p)))
	if _, err := w.Write(append(hdr[:], p...)); err != nil {
		return 0, err
	}
	return len(p), nil
}
