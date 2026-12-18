package cuaserver

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/host"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/image"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/smolvm"
)

var bearer = map[string]string{"Authorization": "Bearer " + token}

func decodeVM(t *testing.T, body string) vm {
	t.Helper()
	var v vm
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("not a VM: %v: %s", err, body)
	}
	return v
}

// TestVMLifecycle follows what cua-sandbox's Sandbox.ephemeral and cua-computer's cloud
// provider do: create, poll, connect through the endpoint, stop, start, delete.
func TestVMLifecycle(t *testing.T) {
	rt := newRuntime()
	ts, rec := newServer(t, rt, Options{NamePrefix: "cua-test-"})
	u, _ := url.Parse(ts.URL)
	wantPort, _ := strconv.Atoi(u.Port())

	res, body := request(t, ts, "POST", "/v1/vms", bearer, `{"os":"linux","region":"us-east-1","configuration":"small"}`)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("create: %d %s", res.StatusCode, body)
	}
	created := decodeVM(t, body)
	if !strings.HasPrefix(created.Name, "cua-test-") || len(created.Name) != len("cua-test-")+6 || created.Status != "running" {
		t.Fatalf("created = %+v", created)
	}
	if created.Host != "127.0.0.1" || len(created.Endpoints) != 1 || created.Endpoints[0] != (endpoint{Name: "api", Host: "127.0.0.1", Port: wantPort}) {
		t.Fatalf("created VM does not point back at this server: %+v", created)
	}
	name := created.Name

	_, body = request(t, ts, "GET", "/v1/vms/"+name, bearer, "")
	if got := decodeVM(t, body); got.Name != name || got.Status != "running" || got.OS != "linux" || got.AdfState != "running" {
		t.Fatalf("get = %+v", got)
	}
	_, body = request(t, ts, "GET", "/v1/vms", bearer, "")
	var list []vm
	if err := json.Unmarshal([]byte(body), &list); err != nil || len(list) != 1 || list[0].Name != name {
		t.Fatalf("list = %s", body)
	}

	// cua-sandbox then sends commands to the endpoint, naming the VM in X-Container-Name.
	mustSucceed(t, send(t, ts, "/cmd", map[string]string{"X-API-Key": token, "Authorization": "Bearer " + token, "X-Container-Name": name}, "get_screen_size", nil))

	steps := []struct {
		action string
		code   int
		status string // status the client sees afterwards
		state  string // adf's own state
	}{
		{"stop", http.StatusAccepted, "stopped", "stopped"},
		{"stop", http.StatusAccepted, "stopped", "stopped"}, // stopping a stopped desktop is fine
		{"start", http.StatusNoContent, "running", "running"},
		{"suspend", http.StatusAccepted, "running", "paused"}, // paused desktops wake on the next command
		{"run", http.StatusNoContent, "running", "running"},
		{"restart", http.StatusAccepted, "running", "running"},
	}
	for _, s := range steps {
		res, body := request(t, ts, "POST", "/v1/vms/"+name+"/"+s.action, bearer, "")
		if res.StatusCode != s.code {
			t.Fatalf("%s: %d %s", s.action, res.StatusCode, body)
		}
		_, body = request(t, ts, "GET", "/v1/vms/"+name, bearer, "")
		if got := decodeVM(t, body); got.Status != s.status || got.AdfState != s.state {
			t.Fatalf("after %s: %+v", s.action, got)
		}
	}

	res, body = request(t, ts, "DELETE", "/v1/vms/"+name, bearer, "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("delete: %d %s", res.StatusCode, body)
	}
	if res, _ := request(t, ts, "GET", "/v1/vms/"+name, bearer, ""); res.StatusCode != http.StatusNotFound {
		t.Fatalf("deleted VM: status %d", res.StatusCode)
	}

	var actions []string
	for _, e := range rec.all() {
		if e.Desktop == name && strings.HasSuffix(e.Action, "_desktop") {
			actions = append(actions, e.Action)
		}
	}
	want := "create_desktop stop_desktop stop_desktop start_desktop pause_desktop start_desktop restart_desktop delete_desktop"
	if strings.Join(actions, " ") != want {
		t.Fatalf("recorded %q\nwant     %q", actions, want)
	}
}

func TestCreateVMWithNameAndErrors(t *testing.T) {
	rt := newRuntime("taken")
	ts, _ := newServer(t, rt, Options{})
	res, body := request(t, ts, "POST", "/v1/vms", bearer, `{"name":"cua-test-named"}`)
	if res.StatusCode != http.StatusOK || decodeVM(t, body).Name != "cua-test-named" {
		t.Fatalf("named create: %d %s", res.StatusCode, body)
	}
	res, body = request(t, ts, "POST", "/v1/vms", bearer, "")
	if v := decodeVM(t, body); res.StatusCode != http.StatusOK || !strings.HasPrefix(v.Name, "cua-") {
		t.Fatalf("create with no body: %d %s", res.StatusCode, body)
	}
	cases := []struct {
		method, path, body string
		code               int
		want               string
	}{
		{"POST", "/v1/vms", `{"name":"taken"}`, http.StatusConflict, "already exists"},
		{"POST", "/v1/vms", `{"os":"windows"}`, http.StatusBadRequest, "adf desktops run Linux"},
		{"POST", "/v1/vms", `{"os":"windows"}`, http.StatusBadRequest, "debian, ubuntu"},
		{"POST", "/v1/vms", `{"name":"Bad Name"}`, http.StatusBadRequest, "invalid desktop name"},
		{"POST", "/v1/vms", `{`, http.StatusBadRequest, "Invalid JSON body"},
		{"GET", "/v1/vms/missing", "", http.StatusNotFound, "no desktop named"},
		{"GET", "/v1/vms/Not_Valid", "", http.StatusNotFound, "no desktop named"},
		{"DELETE", "/v1/vms/missing", "", http.StatusNotFound, "no desktop named"},
		{"POST", "/v1/vms/missing/start", "", http.StatusNotFound, "no desktop named"},
		{"POST", "/v1/vms/taken/snapshot", "", http.StatusNotFound, "unknown action"},
	}
	for _, tc := range cases {
		res, body := request(t, ts, tc.method, tc.path, bearer, tc.body)
		if res.StatusCode != tc.code || !strings.Contains(body, tc.want) || !strings.Contains(body, `"detail"`) {
			t.Errorf("%s %s %s: %d %s; want %d with %q", tc.method, tc.path, tc.body, res.StatusCode, body, tc.code, tc.want)
		}
	}
}

func TestCreateVMWithoutRoomIs503(t *testing.T) {
	rt := newRuntime()
	m := fleet.NewManager(rt, nil)
	m.Settle = 0
	m.Host = func() (host.Stats, error) { return host.Stats{AvailableMemBytes: 1 << 20}, nil }
	ts := newServerFor(t, m)
	res, body := request(t, ts, "POST", "/v1/vms", bearer, "{}")
	if res.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, "not enough room") {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
}

func TestVMHostFollowsTheRequest(t *testing.T) {
	ts, _ := newServer(t, newRuntime("a"), Options{})
	// A client that reached the server as desk.example:9000 gets links to that address.
	req, _ := http.NewRequest("GET", ts.URL+"/v1/vms/a", nil)
	req.Host = "desk.example:9000"
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var v vm
	if err := json.NewDecoder(res.Body).Decode(&v); err != nil {
		t.Fatal(err)
	}
	if v.Host != "desk.example" || v.Endpoints[0] != (endpoint{Name: "api", Host: "desk.example", Port: 9000}) {
		t.Fatalf("vm = %+v", v)
	}
}

func TestCreateVMChoosesTheOS(t *testing.T) {
	rt := newRuntime()
	tpl := fleet.TemplateFor("ubuntu")
	rt.Machines[tpl] = &smolvm.Machine{Name: tpl, State: "running", Branchable: true,
		Labels: map[string]string{fleet.LabelRole: fleet.RoleTemplate, fleet.LabelOS: "ubuntu"}}
	next := rt.ExecFunc
	rt.ExecFunc = func(name, stdin string, argv []string) ([]byte, error) {
		if name == tpl && argv[0] == "cat" {
			return []byte(image.Ubuntu.Version), nil
		}
		return next(name, stdin, argv)
	}
	ts, rec := newServer(t, rt, Options{})
	for body, want := range map[string]string{
		`{"name":"cua-l","os":"Linux"}`:  "debian",
		`{"name":"cua-u","os":"ubuntu"}`: "ubuntu",
		`{"name":"cua-n"}`:               "debian",
		`{"name":"cua-c","os":"Ubuntu"}`: "ubuntu",
		`{"os":"ubuntu"}`:                "ubuntu",
	} {
		res, out := request(t, ts, "POST", "/v1/vms", bearer, body)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d %s", body, res.StatusCode, out)
		}
		v := decodeVM(t, out)
		if got := rt.Machines[fleet.DesktopPrefix+v.Name].Labels[fleet.LabelOS]; got != want || v.OS != "linux" {
			t.Fatalf("%s: adf.os = %q, VM os = %q; want %q and linux", body, got, v.OS, want)
		}
	}
	found := false
	for _, e := range rec.all() {
		if e.Action == "create_desktop" && e.Desktop == "cua-u" {
			found = true
			if e.Detail != "ubuntu" {
				t.Fatalf("create event detail = %q, want ubuntu", e.Detail)
			}
		}
	}
	if !found {
		t.Fatal("no create_desktop event for cua-u")
	}
}

func TestCreateVMChecksTheNameBeforeBuildingATemplate(t *testing.T) {
	rt := newRuntime()
	ts, _ := newServer(t, rt, Options{})
	res, out := request(t, ts, "POST", "/v1/vms", bearer, `{"name":"Bad Name","os":"ubuntu"}`)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d %s, want 400", res.StatusCode, out)
	}
	if _, ok := rt.Machines[fleet.TemplateFor("ubuntu")]; ok {
		t.Fatal("the ubuntu template was built for a request with a bad name")
	}
}

func TestCreateVMDoesNotWaitForAnotherOSTemplate(t *testing.T) {
	rt := newRuntime()
	tpl := fleet.TemplateFor("ubuntu")
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	next := rt.ExecFunc
	rt.ExecFunc = func(name, stdin string, argv []string) ([]byte, error) {
		if name == tpl {
			once.Do(func() { close(started) })
			<-release
		}
		return next(name, stdin, argv)
	}
	ts, _ := newServer(t, rt, Options{})
	type result struct {
		status int
		body   string
		err    error
	}
	// post runs the request in a goroutine, so it reports errors instead of calling t.Fatal.
	post := func(body string) chan result {
		c := make(chan result, 1)
		go func() {
			req, err := http.NewRequest("POST", ts.URL+"/v1/vms", strings.NewReader(body))
			if err != nil {
				c <- result{err: err}
				return
			}
			req.Header.Set("Authorization", bearer["Authorization"])
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				c <- result{err: err}
				return
			}
			defer res.Body.Close()
			b, err := io.ReadAll(res.Body)
			c <- result{res.StatusCode, string(b), err}
		}()
		return c
	}
	ubuntu := post(`{"name":"slow-u","os":"ubuntu"}`)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("the ubuntu template build never started")
	}
	debian := post(`{"name":"fast-d"}`)
	select {
	case r := <-debian:
		if r.err != nil || r.status != http.StatusOK {
			close(release)
			t.Fatalf("debian create: %d %s %v", r.status, r.body, r.err)
		}
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("the debian create waited for the ubuntu template build")
	}
	close(release)
	if r := <-ubuntu; r.err != nil || r.status != http.StatusOK {
		t.Fatalf("ubuntu create: %d %s %v", r.status, r.body, r.err)
	}
}
