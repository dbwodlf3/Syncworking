package desktop

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/handoff"
)

func TestPeerProgramChild(t *testing.T) {
	if os.Args[len(os.Args)-1] != "peer-program-fixture" {
		return
	}
	data, err := os.ReadFile("scene.txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("result.txt", bytes.ToUpper(data), 0600); err != nil {
		t.Fatal(err)
	}
}

// Exercise the same folder MCP, monitors, local indexes and Syncthing transport
// that two installations use. Optional Blender profiles use the installed
// renderer and a small factory scene on builders that have Blender.
func TestRegisteredProgramsAcrossPeers(t *testing.T) {
	testProgramPeers(t, "batch")
}

func TestAppSessionsAcrossPeers(t *testing.T) {
	testProgramPeers(t, "configured-app")
}

func TestInstalledBlenderAcrossPeers(t *testing.T) {
	if os.Getenv("SYNCWORKING_TEST_BLENDER") == "" {
		t.Skip("set SYNCWORKING_TEST_BLENDER to a standard installed Blender executable")
	}
	testProgramPeers(t, "installed-blender")
}

func TestPortableWorkAcrossPeers(t *testing.T) {
	testProgramPeers(t, "portable")
}

func testProgramPeers(t *testing.T, mode string) {
	t.Helper()
	interactive := mode == "configured-app" || mode == "installed-blender"
	binary := os.Getenv("SYNCWORKING_TEST_SYNCTHING")
	if binary == "" {
		t.Skip("set SYNCWORKING_TEST_SYNCTHING to a Syncthing 2.x executable")
	}
	a, b := testSyncthingPeers(t)
	aDir := t.TempDir()
	putFixture(t, filepath.Join(aDir, "scene.txt"), "scene abc")
	created, err := createSessionProject(a, "Render", []string{aDir}, binary)
	if err != nil {
		t.Fatal(err)
	}
	result, err := a.CreateCode("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	waiting, err := joinSessionProject(b, result.Code, binary)
	if err != nil || waiting.WaitingID == "" {
		t.Fatal("request admission", err)
	}
	if _, err := a.DecideGuest(waiting.WaitingID, true); err != nil {
		t.Fatal(err)
	}
	joined, err := b.CheckJoin()
	if err != nil || joined.Entry == nil {
		t.Fatal("join project", err)
	}
	host := &Desktop{root: a.engine.root, library: a.store.Directory, sessions: map[string]*App{created.Entry.ID: a}}
	guest := &Desktop{root: b.engine.root, library: b.store.Directory, sessions: map[string]*App{joined.Entry.ID: b}}
	client := mcpSession(t, host, aDir)
	if mode == "sessions" {
		verifyManagedPeers(t, host, guest, *created.Entry, *joined.Entry, client)
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	programs := []handoff.Program{{
		Name: "uppercase", Description: "Convert a text file to uppercase", Executable: exe,
		Args:         []string{"-test.run=^TestPeerProgramChild$", "--", "peer-program-fixture"},
		ProgramFiles: handoff.ProgramFiles{Inputs: []string{"scene.txt"}, Outputs: []string{"result.txt"}},
	}}
	apps := []handoff.Program{{
		Name: "text-session", Description: "Stateful text actions", Executable: exe, Adapter: "actions",
		Actions: map[string]handoff.AppAction{
			"append": {Args: []string{"-test.run=^TestPeerAppChild$", "--", "append-fixture"}, Outputs: []string{"count.txt"}},
			"fail":   {Args: []string{"-test.run=^TestPeerAppChild$", "--", "fail-fixture"}},
		},
	}}
	if blender := os.Getenv("SYNCWORKING_TEST_BLENDER"); blender != "" && mode != "portable" {
		scene := filepath.Join(aDir, "scene.blend")
		const setup = `import bpy, sys
s = bpy.context.scene
s.render.engine = 'CYCLES'
s.render.resolution_x = s.render.resolution_y = 32
s.render.resolution_percentage = 100
s.cycles.samples = 2
s.cycles.use_denoising = False
bpy.ops.wm.save_as_mainfile(filepath=sys.argv[-1])`
		cmd := exec.CommandContext(t.Context(), blender, "--background", "--factory-startup", "--disable-autoexec", "--python-exit-code", "1", "--python-expr", setup, "--", scene)
		if data, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("generate Blender fixture: %v\n%s", err, data)
		}
		data, err := os.ReadFile(filepath.Join("..", "..", "docs", "blender-compute.example.json"))
		if err != nil {
			t.Fatal(err)
		}
		var examples []handoff.Program
		if err := json.Unmarshal(data, &examples); err != nil || len(examples) != 2 {
			t.Fatal("expected the documented CPU and GPU profiles", err)
		}
		for _, p := range examples {
			p.Executable = blender
			if p.Name == "blender-gpu" {
				gpu := os.Getenv("SYNCWORKING_TEST_CYCLES_GPU")
				if gpu == "" {
					continue
				}
				device := slices.Index(p.Args, "--cycles-device")
				if device < 0 || device+1 >= len(p.Args) || p.Args[device+1] != "CUDA" {
					t.Fatal("expected the CUDA argument in the GPU profile")
				}
				p.Args[device+1] = gpu
				p.Tags = []string{"gpu", strings.ToLower(gpu)}
			}
			programs = append(programs, p)
		}
		data, err = os.ReadFile(filepath.Join("..", "..", "docs", "blender-session.example.json"))
		var interactive []handoff.Program
		if err != nil || json.Unmarshal(data, &interactive) != nil || len(interactive) != 1 {
			t.Fatal("invalid documented app profile", err)
		}
		p := interactive[0]
		p.Executable = blender
		if gpu := os.Getenv("SYNCWORKING_TEST_CYCLES_GPU"); gpu != "" {
			p.Device = gpu
		} else {
			p.Device, p.Tags = "CPU", []string{"cpu"}
		}
		apps = append(apps, p)
	}
	receiver := folderReceiver{desktop: guest, secret: "second installation", state: t.TempDir()}
	sender := folderReceiver{desktop: host, secret: "first installation"}
	folderID := joined.Entry.Project.Folders[0].ID
	if mode == "installed-blender" {
		apps = []handoff.Program{{Name: "blender-session", Adapter: "blender", Device: "CPU"}}
	}
	offered := programs
	if interactive {
		offered = apps
	}
	if mode == "portable" {
		offered = []handoff.Program{{Name: "wasi"}}
	}
	if mode == "batch" || mode == "configured-app" {
		dir := filepath.Join(receiver.state, "compute")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		profiles, err := json.Marshal(offered)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, folderID+".local.json"), profiles, 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	var monitors sync.WaitGroup
	defer func() { cancel(); monitors.Wait() }()
	if _, err := receiver.collect(ctx); err != nil {
		t.Fatal(err)
	}
	ws, problem := guest.resolveTaskWorkspace(joined.Entry.Project.Folders[0].Path)
	if problem != nil {
		t.Fatal("test worker has no registered folder")
	}
	localOffers, err := guest.handoffSession(ws).ListWorkers(ctx, handoff.WorkerFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range offered {
		if !slices.ContainsFunc(localOffers.Workers, func(w handoff.WorkerStatus) bool { return w.Agent == p.Name && w.Available && w.Local }) {
			t.Fatalf("receiver did not publish its local %s profile", p.Name)
		}
	}
	defer func() {
		if t.Failed() {
			for label, active := range map[string]*syncSession{"sender": a.engine.active, "receiver": b.engine.active} {
				var links struct {
					Connections map[string]struct{ Connected bool }
				}
				err := active.api("GET", "system/connections", nil, &links)
				connected := 0
				for _, peer := range links.Connections {
					if peer.Connected {
						connected++
					}
				}
				var index struct {
					State                                               string
					LocalFiles, GlobalFiles, NeedTotalItems, PullErrors int
				}
				indexErr := active.api("GET", "db/status?folder="+active.projectID+"-manifest", nil, &index)
				t.Logf("%s has %d connected test peers, metadata index %+v, engine read errors %v / %v", label, connected, index, err, indexErr)
			}
		}
	}()
	monitors.Go(func() { receiver.monitor(ctx) })
	monitors.Go(func() { sender.monitor(ctx) })

	if mode == "portable" {
		exercisePortableWork(t, client, aDir)
		return
	}
	if interactive {
		for _, p := range apps {
			t.Run(p.Name, func(t *testing.T) {
				exerciseAppSession(t, client, aDir, p, func(id string) error {
					return guest.StopProjectAppSession(joined.Entry.ID, folderID, id)
				}, func(id string) {
					ws, problem := guest.resolveTaskWorkspace(joined.Entry.Project.Folders[0].Path)
					if problem != nil {
						t.Log("receiver workspace unavailable")
						return
					}
					state, err := guest.handoffSession(ws).GetApp(context.Background(), handoff.AppLookup{ID: id})
					t.Logf("receiver observed sequence %d, state %q, note %q, read error %v", state.Sequence, state.State, state.Note, err)
				})
			})
		}
		return
	}
	for _, p := range programs {
		t.Run(p.Name, func(t *testing.T) {
			service := "compute." + p.Name
			var minimums *handoff.ResourceMinimums
			if runtime.GOOS == "windows" || runtime.GOOS == "linux" {
				minimums = &handoff.ResourceMinimums{AvailableMemoryMiB: 1}
			}
			awaitPeerFor(t, 2*time.Minute, "registered program offer", func() bool {
				var offers handoff.Workers
				mcpCall(t, client, "list_workers", handoff.WorkerFilter{ReadyRemoteOnly: true, MinResources: minimums}, &offers)
				return slices.ContainsFunc(offers.Workers, func(w handoff.WorkerStatus) bool {
					return w.Service == service && w.Available && w.Files != nil && slices.Equal(w.Files.Inputs, p.Inputs) && slices.Equal(w.Files.Outputs, p.Outputs)
				})
			})
			var nonce [16]byte
			rand.Read(nonce[:])
			in := handoff.Request{RequestKey: hex.EncodeToString(nonce[:]), Agent: "Editor", Title: "Run " + p.Name, Instructions: p.Description, Requirements: p.Description, Service: service, RequiredTags: p.Tags, InputPaths: p.Inputs, IfReady: true, MinResources: minimums}
			var job handoff.Job
			mcpCall(t, client, "request_handoff", in, &job)
			if !slices.Equal(job.OutputPaths, []string{"handoffs/" + job.ID + "/" + p.Outputs[0]}) {
				t.Fatal(job)
			}
			deadline := time.Now().Add(3 * time.Minute)
			var d handoff.Detail
			for {
				d = handoff.Detail{}
				mcpCall(t, client, "get_handoff", handoff.Lookup{ID: job.ID, Verify: "outputs"}, &d)
				if d.Delivery != nil && d.Verification != nil && d.Verification.AllReady && d.Report.Status == "completed" {
					break
				}
				if d.Report.Status == "declined" || time.Now().After(deadline) {
					t.Fatalf("%s: %s, delivery %t, verification %+v", d.Report.Status, d.Report.Note, d.Delivery != nil, d.Verification)
				}
				time.Sleep(250 * time.Millisecond)
			}
			result, err := os.ReadFile(filepath.Join(aDir, filepath.FromSlash(job.OutputPaths[0])))
			if err != nil || d.Report.Evidence == nil || !slices.Equal(d.Report.Evidence.Inputs, job.Inputs) || !slices.Equal(d.Report.Outputs, d.Delivery.Outputs) {
				t.Fatal(d, err)
			}
			if p.Name == "uppercase" {
				if string(result) != "SCENE ABC" {
					t.Fatal(string(result))
				}
				return
			}
			frame, err := png.Decode(bytes.NewReader(result))
			if err != nil || frame.Bounds().Dx() != 32 || frame.Bounds().Dy() != 32 {
				t.Fatal("invalid returned Blender frame", err)
			}
			if frame.At(0, 0) == frame.At(16, 16) {
				t.Fatal("expected a rendered cube in front of the background")
			}
			t.Logf("received and decoded 32x32 PNG, %d bytes, SHA-256 %s", len(result), d.Report.Outputs[0].SHA256)
		})
	}
}
