//go:build linux

package incus

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/SLktEx/Hacocoon/internal/core"
	"github.com/SLktEx/Hacocoon/internal/host"
)

// Exercise the ordinary local SDK connection while keeping every request in
// the test's private Unix socket, including requests for daemon capabilities.
func serveEnvironmentFileAPI(t *testing.T, volumes bool, files http.HandlerFunc) {
	t.Helper()
	dir, err := os.MkdirTemp("", "incus-files-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	socket := filepath.Join(dir, "unix.socket")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("INCUS_CONF", dir)
	t.Setenv("INCUS_SOCKET", socket)
	t.Setenv("INCUS_REMOTE", "local")
	server := &http.Server{Handler: environmentFilesHandler(t, volumes, files)}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})
}

func environmentFilesHandler(t *testing.T, volumes bool, files http.HandlerFunc) http.HandlerFunc {
	extensions := []string{}
	if volumes {
		extensions = append(extensions, "file_storage_volume")
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/1.0" {
			w.Header().Set("Content-Type", "application/json")
			err := json.NewEncoder(w).Encode(map[string]any{"type": "sync", "status_code": 200, "metadata": map[string]any{"api_extensions": extensions}})
			if err != nil {
				t.Error(err)
			}
			return
		}
		if r.URL.Query().Get("project") != defaultProject {
			t.Errorf("file request used wrong project: %s", r.URL)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		files(w, r)
	}
}

type dataPathCase struct {
	name string
	want error
}

func TestEnvironmentDataPathsRequireTheSelectedFilesystem(t *testing.T) {
	for _, tc := range []dataPathCase{
		{"empty-root-and-member", nil}, {"no-volume-api", core.ErrUnsupported},
		{"mountpoint-unavailable", core.ErrRuntimeUnavailable}, {"member-not-mounted", core.ErrIncompatibleState},
		{"member-has-data", core.ErrStorageBusy}, {"root-has-data", core.ErrStorageBusy},
	} {
		t.Run(tc.name, tc.check)
	}
}

const (
	cacheRootFileAPI   = "/1.0/instances/haco-demo/files"
	cacheMemberFileAPI = "/1.0/storage-pools/pool/volumes/custom/haco-work-work-a/files"
)

func (tc dataPathCase) check(t *testing.T) {
	p, request, mount := environmentWorkspaceFixture(t)
	mount.Device, mount.Path = "workspace-repo-a", "/workspace/repo-a"
	_, home := environmentPlacementFixture()
	request.Attachments[0].Attachment.Target = "/workspace/repo-a/build/cache"
	if tc.name == "member-not-mounted" {
		request.Attachments[0].Attachment.Target = "/workspace/other/build/cache"
	}
	areas := append(request.Attachments, home...)
	files := cachePathObservation{t: t, scenario: tc.name, mount: mount.Path}
	serveEnvironmentFileAPI(t, tc.name != "no-volume-api", files.serve)
	err := p.verifyEnvironmentDataPaths(context.Background(), "haco-demo", areas, []WorkspaceAttachment{mount})
	if !errors.Is(err, tc.want) {
		t.Fatalf("placement error = %v, want %v", err, tc.want)
	}
	files.mu.Lock()
	defer files.mu.Unlock()
	want := tc.expectedListings()
	if !slices.Equal(files.listed, want) {
		t.Errorf("listed = %v, want %v", files.listed, want)
	}
}

func (tc dataPathCase) expectedListings() []string {
	switch tc.name {
	case "empty-root-and-member", "root-has-data":
		return []string{cacheMemberFileAPI + " /build/cache", cacheRootFileAPI + " /root/.cache/go-build"}
	case "member-has-data":
		return []string{cacheMemberFileAPI + " /build/cache"}
	default:
		return nil
	}
}

type cachePathObservation struct {
	t               *testing.T
	scenario, mount string
	mu              sync.Mutex
	listed          []string
}

func (f *cachePathObservation) serve(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	if f.scenario == "no-volume-api" {
		f.t.Error("accessed files without volume API")
	}
	if r.URL.Path != cacheRootFileAPI && r.URL.Path != cacheMemberFileAPI {
		f.t.Error("unexpected endpoint", r.URL)
	}
	w.Header().Set("X-Incus-type", "directory")
	if r.Method == http.MethodHead {
		if f.scenario == "mountpoint-unavailable" && p == f.mount {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		return
	}
	if r.Method != http.MethodGet {
		f.t.Error("unexpected mutation", r.Method)
	}
	f.mu.Lock()
	f.listed = append(f.listed, r.URL.Path+" "+p)
	f.mu.Unlock()
	var occupied string
	switch f.scenario {
	case "member-has-data":
		occupied = cacheMemberFileAPI
	case "root-has-data":
		occupied = cacheRootFileAPI
	}
	names := "[]"
	if occupied != "" && occupied == r.URL.Path {
		names = `["retained"]`
	}
	_, _ = io.WriteString(w, `{"type":"sync","status_code":200,"metadata":`+names+`}`)
}

type cacheClearCase struct {
	name        string
	want        error
	inspections int
	deletes     int
}

func TestEnvironmentResourceClearRechecksStoppedParentAfterEmptying(t *testing.T) {
	for _, tc := range []cacheClearCase{
		{"confirmed", nil, 2, 1}, {"not-clearing", core.ErrInvalidArgument, 0, 0},
		{"unleased-area", core.ErrInvalidArgument, 0, 0}, {"parent-running", core.ErrStorageBusy, 1, 0},
		{"no-volume-api", core.ErrUnsupported, 1, 0}, {"removal-failed", core.ErrRuntimeUnavailable, 1, 1},
		{"parent-restarted", core.ErrStorageBusy, 2, 1},
	} {
		t.Run(tc.name, tc.check)
	}
}

func (tc cacheClearCase) check(t *testing.T) {
	const ref = "haco-producer"

	instance, areas := environmentPlacementFixture()
	area, resource := areas[0].Attachment, areas[0].Resource
	resource.State = "clearing"
	lease := core.WorkspaceLease{InstanceID: instance, RuntimeRef: ref, State: core.WorkspaceLeaseActive, AccessMode: core.WorkspaceReadWrite, Attachments: []core.EnvironmentAttachment{area}}
	if tc.name == "not-clearing" {
		resource.State = "ready"
	}
	if tc.name == "unleased-area" {
		lease.Attachments = nil
	}
	fixture := newCacheConsumer(t, ref)
	fixture.attach()
	if tc.name == "parent-running" {
		fixture.runningAt = 1
	}
	if tc.name == "parent-restarted" {
		fixture.runningAt = 2
	}
	backend := &PersistentResourceBackend{Runtime: New(&fakeRunner{run: fixture.run})}
	files := cacheFileRemoval{t: t, volume: fixture.volume.Name, failDelete: tc.name == "removal-failed"}
	serveEnvironmentFileAPI(t, tc.name != "no-volume-api", files.serve)
	err := backend.EmptyEnvironmentResource(context.Background(), lease, area, resource)
	deletes := int(files.deletes.Load())
	if !errors.Is(err, tc.want) || fixture.inspections != tc.inspections || deletes != tc.deletes {
		t.Fatalf("clear error=%v, inspections=%d, deletes=%d; want %v, %d, %d", err, fixture.inspections, deletes, tc.want, tc.inspections, tc.deletes)
	}
}

type cacheFileRemoval struct {
	t          *testing.T
	volume     string
	failDelete bool
	deletes    atomic.Int32
}

func (f *cacheFileRemoval) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/1.0/storage-pools/pool/volumes/custom/"+f.volume+"/files" {
		f.t.Error("wrong volume", r.URL)
	}
	target := r.URL.Query().Get("path")
	switch {
	case r.Method == http.MethodGet && target == "/":
		w.Header().Set("X-Incus-type", "directory")
		names := "[]"
		if f.deletes.Load() == 0 {
			names = `["object"]`
		}
		_, _ = io.WriteString(w, `{"type":"sync","status_code":200,"metadata":`+names+`}`)
	case r.Method == http.MethodHead && target == "/object":
		w.Header().Set("X-Incus-type", "file")
	case r.Method == http.MethodDelete && target == "/object":
		f.deletes.Add(1)
		if f.failDelete {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	default:
		f.t.Errorf("unexpected file request %s %s", r.Method, r.URL)
	}
}

// cacheConsumer models one stopped Environment with its creation identity and
// independently observed cache volume. Both CLI listing and device inspection
// change together when the fixture attaches the volume.
type cacheConsumer struct {
	t                            *testing.T
	ref                          string
	area                         core.EnvironmentRuntimeAttachment
	config                       map[string]string
	devices                      map[string]map[string]string
	volume                       persistentVolumeObservation
	inspections, runningAt, adds int
	addErr                       error
}

func newCacheConsumer(t *testing.T, ref string) *cacheConsumer {
	t.Helper()
	instance, areas := environmentPlacementFixture()
	area := areas[0]
	digest, err := environmentDataBinding(instance, areas)
	if err != nil {
		t.Fatal(err)
	}
	_, volume, err := managedResourceVolume(area.Resource)
	if err != nil {
		t.Fatal(err)
	}
	return &cacheConsumer{t: t, ref: ref, area: area,
		config:  map[string]string{environmentInstanceKey: instance, environmentDataKey: digest, "boot.autostart": "false"},
		devices: map[string]map[string]string{},
		volume:  persistentVolumeObservation{Name: volume, Type: "custom", ContentType: "filesystem", Config: persistentResourceConfig(area.Resource)},
	}
}
func (c *cacheConsumer) attach() {
	c.devices[environmentDataDevicePrefix+c.area.Attachment.Key] = environmentDataDevice(c.area)
	c.volume.UsedBy = []string{"/1.0/instances/" + c.ref + "?project=" + defaultProject}
}
func (c *cacheConsumer) run(_ context.Context, _ int, cmd string, args []string) (host.Result, error) {
	c.t.Helper()
	if cmd != "incus" {
		c.t.Fatal(cmd)
	}
	switch args[0] {
	case "query":
		var value any
		switch args[1] {
		case "/1.0/storage-pools/pool/volumes/custom?project=hacocoon&recursion=1":
			value = []persistentVolumeObservation{c.volume}
		case "/1.0/instances/" + c.ref + "?project=hacocoon":
			value = map[string]any{"config": c.config, "expanded_config": c.config, "devices": c.devices, "expanded_devices": c.devices}
		default:
			c.t.Fatalf("unexpected query %v", args)
		}
		raw, err := json.Marshal(value)
		return host.Result{Stdout: string(raw)}, err
	case "list":
		c.inspections++
		state := "STOPPED"
		if c.runningAt == c.inspections {
			state = "RUNNING"
		}
		return host.Result{Stdout: c.ref + "," + state}, nil
	case "config":
		if slices.Equal(args, []string{"config", "get", c.ref, environmentInstanceKey, "--project", defaultProject}) {
			return host.Result{Stdout: c.area.Resource.EnvironmentInstance}, nil
		}
		want := []string{"config", "device", "add", c.ref, environmentDataDevicePrefix + c.area.Attachment.Key, "disk", "pool=pool", "source=" + c.volume.Name, "path=" + c.area.Attachment.Target, "--project", defaultProject}
		if slices.Equal(args, want) {
			c.adds++
			if c.addErr != nil {
				return host.Result{}, c.addErr
			}
			c.attach()
			return host.Result{}, nil
		}
	}
	c.t.Fatalf("unexpected command %s %v", cmd, args)
	return host.Result{}, nil
}

type cacheAttachmentCase struct {
	name     string
	want     error
	adds     int
	listings int32
}

func TestEnvironmentResourceAttachmentChecksPlacementBeforeAndAfterDeviceAdd(t *testing.T) {
	for _, tc := range []cacheAttachmentCase{
		{"stopped", nil, 1, 2}, {"running", core.ErrStorageBusy, 0, 0},
		{"volume-in-use", core.ErrStorageBusy, 0, 0}, {"preexisting-data", core.ErrStorageBusy, 0, 1},
		{"device-reply-lost", core.ErrRecoveryRequired, 1, 1}, {"target-changed", core.ErrStorageBusy, 1, 2},
	} {
		t.Run(tc.name, tc.check)
	}
}

func (tc cacheAttachmentCase) check(t *testing.T) {

	c := newCacheConsumer(t, "haco-producer")
	switch tc.name {
	case "running":
		c.runningAt = 1
	case "volume-in-use":
		c.volume.UsedBy = []string{"/1.0/instances/haco-other?project=" + defaultProject}
	case "device-reply-lost":
		c.addErr = errors.New("provider reply lost")
	}
	p := testSandboxProvider(t, New(&fakeRunner{run: c.run}))
	request := core.EnvironmentResourceBinding{InstanceID: c.area.Resource.EnvironmentInstance, Attachments: []core.EnvironmentRuntimeAttachment{c.area}}
	files := cacheAttachmentFiles{consumer: c, scenario: tc.name}
	serveEnvironmentFileAPI(t, true, files.serve)
	err := p.attachEnvironmentResources(context.Background(), c.ref, request)
	if !errors.Is(err, tc.want) || c.adds != tc.adds || files.listings.Load() != tc.listings {
		t.Fatalf("attach error=%v, adds=%d, directory listings=%d; want %v, %d, %d", err, c.adds, files.listings.Load(), tc.want, tc.adds, tc.listings)
	}
}

type cacheAttachmentFiles struct {
	consumer *cacheConsumer
	scenario string
	listings atomic.Int32
}

func (f *cacheAttachmentFiles) serve(w http.ResponseWriter, r *http.Request) {
	c := f.consumer
	if r.URL.Path != "/1.0/instances/"+c.ref+"/files" {
		c.t.Error("unexpected file service", r.URL)
	}
	w.Header().Set("X-Incus-type", "directory")
	if r.Method == http.MethodHead {
		return
	}
	if r.Method != http.MethodGet || r.URL.Query().Get("path") != c.area.Attachment.Target {
		c.t.Error("unexpected request", r.Method, r.URL)
	}
	n := f.listings.Add(1)
	names := "[]"
	if f.scenario == "preexisting-data" || (f.scenario == "target-changed" && n == 2) {
		names = `["retained"]`
	}
	_, _ = io.WriteString(w, `{"type":"sync","status_code":200,"metadata":`+names+`}`)
}
