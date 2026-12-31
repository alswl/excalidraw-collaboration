package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alswl/excalidraw-collaboration/cmd/excalidraw-cli/internal/agentroom"
	"github.com/alswl/excalidraw-room-go/pkg/config"
	"github.com/alswl/excalidraw-room-go/pkg/server"
	"github.com/gorilla/websocket"
)

type commandResult struct {
	Code    string          `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type inspected struct {
	Snapshot agentroom.Snapshot `json:"snapshot"`
	Depends  map[string]string  `json:"dependencies"`
}

func TestNativeTwoCLIs(t *testing.T) {
	testNativeDrawingLoop(t, false)
}

func testNativeDrawingLoop(t *testing.T, withImage bool) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix domain sockets")
	}
	temp, err := os.MkdirTemp("/tmp", "native396-e2e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(temp) })
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	binary := buildNativeTestCLI(t, ctx, temp)

	relay := server.New(config.Config{CORSOrigin: "*", StaticDir: t.TempDir()})
	httpServer := httptest.NewServer(relay.Handler)
	t.Cleanup(func() { _ = relay.Close(); httpServer.Close() })
	invite := filepath.Join(temp, "invite")
	seed := filepath.Join("testdata", "native-loop.excalidraw")
	var storageURL string
	var storageFixture *fileAPIFixture
	if withImage {
		storageURL = os.Getenv("EXCALIDRAW_TEST_STORAGE_URL")
		if storageURL == "" {
			storageFixture = startFileAPIFixture(t, "")
			storageURL = storageFixture.server.URL + "/api/v2"
		}
		seed = makeImageSeed(t, temp)
	}
	aArgs := []string{"--create", "--invite-out", invite, "--seed", seed}
	bArgs := []string{"--invite", invite}
	if withImage {
		aArgs = append(aArgs, "--storage-url", storageURL)
		bArgs = append(bArgs, "--storage-url", storageURL)
	}
	a := startParticipant(t, ctx, binary, httpServer.URL, temp, "a", aArgs...)
	a.checkReady("explicit_new_room", 1)
	b := startParticipant(t, ctx, binary, httpServer.URL, temp, "b", bArgs...)
	b.checkReady("scene_init", 2)
	a.checkReady("explicit_new_room", 2)
	original := b.inspect()
	wantElements := 2
	var fileID string
	if withImage {
		wantElements++
	}
	if len(original.Snapshot.Elements) != wantElements {
		t.Fatal("seeded fixture did not arrive on B")
	}
	if withImage {
		fileID = decode[string](t, elementField(original, "original-png", "fileId"))
		if fileID == "fixture-png" || len(fileID) != 40 {
			t.Fatalf("expected a fresh native storage ID, got %q", fileID)
		}
		checkNativeImageBytes(t, a, fileID)
		checkNativeImageBytes(t, b, fileID)
	}

	a.apply(b, agentroom.Drawing{Operation: "nodes-a", Kind: "nodes", Nodes: []agentroom.Node{
		{ID: "ingress", Label: "Ingress", X: 40, Y: 120, Width: 130, Height: 65},
		{ID: "worker", Label: "Worker", X: 340, Y: 120, Width: 130, Height: 65},
	}})
	bNodes := b.command("query", 0, map[string]any{"ids": []string{"ingress", "worker"}})
	nodes := decode[inspected](t, bNodes.Data)
	if len(nodes.Snapshot.Elements) != 2 {
		t.Fatal("ID query did not find both nodes")
	}
	b.apply(a, agentroom.Drawing{Operation: "link-b", Kind: "arrow", ID: "dispatch", Start: "ingress", End: "worker", Label: "Dispatch", Depends: nodes.Depends})
	aDraw := a.inspect()
	x, y := 40.0, 215.0
	move := agentroom.Drawing{Operation: "move-a", Kind: "move", ID: "ingress", X: &x, Y: &y, Depends: map[string]string{"ingress": aDraw.Depends["ingress"]}}
	a.apply(b, move)

	finalA, finalB := a.inspect(), b.inspect()
	if !reflect.DeepEqual(finalA.Depends, finalB.Depends) {
		t.Fatal("participant tokens diverged")
	}
	for key, expected := range original.Depends {
		if finalA.Depends[key] != expected {
			t.Fatalf("original element %s changed", key)
		}
	}
	assertField(t, finalA, "ingress", "y", 215.0)
	assertField(t, finalA, "ingress-label", "y", 235.0)
	assertField(t, finalA, "dispatch", "y", 247.5)
	assertField(t, finalA, "dispatch", "points", [][]float64{{0, 0}, {158, -95}})
	assertField(t, finalA, "dispatch-label", "text", "Dispatch")
	assertField(t, finalA, "dispatch-label", "y", 187.5)
	assertField(t, finalA, "dispatch", "startBinding", map[string]any{"elementId": "ingress", "fixedPoint": []float64{1, .5}, "mode": "orbit"})
	assertField(t, finalA, "dispatch", "endBinding", map[string]any{"elementId": "worker", "fixedPoint": []float64{0, .5}, "mode": "orbit"})
	if finalA.Snapshot.WriteFrames != 2 || finalB.Snapshot.WriteFrames != 1 {
		t.Fatal("unexpected edit broadcast count")
	}
	t.Logf("geometry and reference checks passed; original elements preserved; edit frames A=%d B=%d",
		finalA.Snapshot.WriteFrames, finalB.Snapshot.WriteFrames)
	repeat := move
	repeat.Operation = "move-repeat-a"
	repeat.Depends = map[string]string{"ingress": finalA.Depends["ingress"]}
	a.command("draw", 0, repeat)
	noop := decode[agentroom.Outcome](t, a.command("commit", 0, map[string]string{"operation_id": repeat.Operation}).Data)
	if noop.Code != "NOOP" || noop.Frames != 0 || !reflect.DeepEqual(a.inspect().Depends, finalA.Depends) {
		t.Fatalf("a satisfied absolute move changed the scene: %+v", noop)
	}

	// An already previewed edit cannot write after its dependency changes.
	move.Operation = "stale-a"
	move.Depends = map[string]string{"ingress": finalA.Depends["ingress"]}
	nextY := 250.0
	move.Y = &nextY
	a.command("draw", 0, move)
	peerMove := move
	peerMove.Operation = "move-b"
	peerY := 235.0
	peerMove.Y = &peerY
	b.apply(a, peerMove)
	stale := a.command("commit", 5, map[string]string{"operation_id": move.Operation})
	outcome := decode[agentroom.Outcome](t, stale.Data)
	if stale.Code != "CONFLICT" || !slices.Contains(outcome.Conflicts, "ingress") ||
		!strings.Contains(strings.ToLower(stale.Message), "reread") || outcome.Frames != 0 {
		t.Fatalf("stale commit: code=%s message=%q data=%s", stale.Code, stale.Message, stale.Data)
	}
	t.Logf("stale commit exit 5: conflict_ids=%v write_frames=%d message=%q", outcome.Conflicts, outcome.Frames, stale.Message)
	expected := a.inspect()
	if expected.Snapshot.WriteFrames != 2 {
		t.Fatal("stale commit sent a write frame")
	}

	for _, peer := range []participant{b, a} {
		before := peer.inspect().Snapshot.Connection
		peer.command("reconnect", 0, nil)
		after := peer.checkReady("scene_init", 2)
		if before == after.Connection || !reflect.DeepEqual(peer.inspect().Depends, expected.Depends) {
			t.Fatal("staggered reconnect lost the scene or reused a connection ID")
		}
		if withImage {
			checkNativeImageBytes(t, peer, fileID)
		}
	}
	if withImage {
		checkNativeImageExport(t, a, fileID)
	}
	b.command("leave", 0, nil, "--allow-last-copy")
	a.checkReady("scene_init", 1)
	if a.command("leave", 1, nil).Code != "LAST_COMPLETE_COPY" {
		t.Fatal("missing last-copy warning")
	}
	a.command("export", 0, nil)
	a.command("leave", 0, nil, "--allow-last-copy")

	noInitial := startParticipant(t, ctx, binary, httpServer.URL, temp, "alone", "--invite", invite)
	noInitial.checkReady("awaiting_initial", 1)
	if noInitial.command("export", 1, nil).Code != "UNSYNCED" {
		t.Fatal("a join without a full scene exported an empty drawing")
	}
	if noInitial.command("draw", 1, agentroom.Drawing{Operation: "unsafe", Kind: "nodes"}).Code != "UNSYNCED" {
		t.Fatal("first-in-room for an existing invitation authorized a write")
	}
}

func TestNativeImageSeedRequiresStorage(t *testing.T) {
	png, err := os.ReadFile("internal/agentroom/testdata/test64.png")
	if err != nil {
		t.Fatal(err)
	}
	const digest = "c26e483d464cc792f55a661d5379cd72ef534e9666b0115dd9e5d9277076841d"
	if fmt.Sprintf("%x", sha256.Sum256(png)) != digest {
		t.Fatal("PNG fixture digest changed")
	}
	t.Logf("original PNG SHA-256 %s; no compatible online storage configured", digest)
	image := decode[agentroom.Element](t, []byte(`{"id":"image","type":"image","index":"a0","version":1,"versionNonce":1,"isDeleted":false,"fileId":"original"}`))
	invite, err := agentroom.ParseInvite(agentroom.NewInvite())
	if err != nil {
		t.Fatal(err)
	}
	_, err = agentroom.StartSession(context.Background(), "http://localhost", invite, true, []agentroom.Element{image})
	if agentroom.Code(err) != "IMAGE_STORAGE_UNVERIFIED" {
		t.Fatalf("image initialization: %v", err)
	}
}

type participant struct {
	t      *testing.T
	ctx    context.Context
	binary string
	socket string
}

func startParticipant(t *testing.T, ctx context.Context, binary, relay, dir, name string, args ...string) participant {
	t.Helper()
	path := filepath.Join(dir, name+".sock")
	commandArgs := append([]string{"serve", "--socket", path, "--relay", relay}, args...)
	cmd := exec.CommandContext(ctx, binary, commandArgs...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := make(chan error, 1)
	t.Cleanup(func() {
		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case <-stopped:
		case <-time.After(2 * time.Second):
			_ = cmd.Process.Kill()
			<-stopped
		}
	})
	var started commandResult
	err = json.NewDecoder(stdout).Decode(&started)
	go func() { stopped <- cmd.Wait() }()
	if err != nil || started.Code != "OK" {
		t.Fatalf("start %v: %v (%s)", commandArgs, err, started.Code)
	}
	t.Logf("cli %v -> %s", commandArgs, started.Code)
	return participant{t, ctx, binary, path}
}

func (p participant) command(name string, want int, input any, flags ...string) commandResult {
	p.t.Helper()
	args := append([]string{name, "--socket", p.socket}, flags...)
	cmd := exec.CommandContext(p.ctx, p.binary, args...)
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			p.t.Fatal(err)
		}
		cmd.Stdin = bytes.NewReader(data)
	}
	output, err := cmd.Output()
	exit := 0
	if err != nil {
		if failure, ok := err.(*exec.ExitError); ok {
			exit = failure.ExitCode()
		} else {
			p.t.Fatal(err)
		}
	}
	if exit != want {
		p.t.Fatalf("cli %v: exit %d want %d output %s", args, exit, want, output)
	}
	result := decode[commandResult](p.t, output)
	if !slices.Contains([]string{"inspect", "status", "export"}, name) {
		p.t.Logf("cli %v exit %d: %s", args, exit, result.Code)
	}
	return result
}

func (p participant) checkReady(source string, members int) agentroom.Snapshot {
	p.t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	state := "ready"
	if source == "awaiting_initial" {
		state = source
		source = ""
	}
	for {
		status := decode[agentroom.Snapshot](p.t, p.command("status", 0, nil).Data)
		if status.State == state && status.Source == source && len(status.Members) == members {
			p.t.Logf("cli status --socket %s exit 0: state=%s source=%s members=%d", p.socket, status.State, status.Source, members)
			return status
		}
		if time.Now().After(deadline) {
			p.t.Fatalf("session state: %+v want state=%s source=%s members=%d", status, state, source, members)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (p participant) inspect() inspected {
	p.t.Helper()
	return decode[inspected](p.t, p.command("inspect", 0, nil).Data)
}

func (p participant) apply(peer participant, drawing agentroom.Drawing) {
	p.t.Helper()
	preview := p.command("draw", 0, drawing)
	plan := decode[agentroom.Plan](p.t, preview.Data)
	if len(plan.Changes) == 0 {
		p.t.Fatal("expected an edit plan")
	}
	p.t.Logf("operation %s: %d changes, %d dependencies", drawing.Operation, len(plan.Changes), len(plan.Depends))
	input := map[string]string{"operation_id": drawing.Operation}
	commit := p.command("commit", 6, input)
	sent := decode[agentroom.Outcome](p.t, commit.Data)
	if sent.Frames != 1 {
		p.t.Fatalf("commit: %+v", sent)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		view := peer.inspect()
		all := true
		for _, effect := range sent.Effects {
			all = all && view.Depends[effect.ID] == effect.Token
		}
		if all {
			break
		}
		if time.Now().After(deadline) {
			p.t.Fatalf("peer did not observe %s: %+v", drawing.Operation, view.Snapshot)
		}
		time.Sleep(20 * time.Millisecond)
	}
	read := peer.command("readback", 0, sent)
	observation := decode[agentroom.Outcome](p.t, read.Data)
	if read.Code != "OBSERVED" || len(observation.Items) != len(plan.Changes) || observation.Observer == sent.Sender {
		p.t.Fatalf("readback: %+v", observation)
	}
}

func assertField[T any](t *testing.T, view inspected, key, field string, want T) {
	t.Helper()
	for _, e := range view.Snapshot.Elements {
		if decode[string](t, e["id"]) != key {
			continue
		}
		difference, werr := json.Marshal(want)
		if werr != nil {
			t.Fatal(werr)
		}
		var got, expected any
		if json.Unmarshal(e[field], &got) != nil || json.Unmarshal(difference, &expected) != nil || !reflect.DeepEqual(got, expected) {
			t.Fatalf("%s.%s: got %s want %s", key, field, e[field], difference)
		}
		return
	}
	t.Fatalf("missing element %s", key)
}

func decode[T any](t *testing.T, input []byte) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(input, &value); err != nil {
		t.Fatalf("decode: %v (%s)", err, input)
	}
	return value
}

func testCommand(t *testing.T, ctx context.Context, command string, args ...string) []byte {
	t.Helper()
	output, err := exec.CommandContext(ctx, command, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", command, args, err, output)
	}
	return output
}

func buildNativeTestCLI(t *testing.T, ctx context.Context, temp string) string {
	t.Helper()
	binary := filepath.Join(temp, "cli")
	revision := os.Getenv("EXCALIDRAW_CLI_TEST_COMMIT")
	if revision == "" {
		git := exec.CommandContext(ctx, "git", "rev-parse", "--short", "HEAD")
		output, err := git.Output()
		if err != nil {
			revision = "archive"
		} else {
			revision = strings.TrimSpace(string(output))
		}
	}
	testCommand(t, ctx, "go", "build", "-ldflags", "-X main.commit="+revision, "-o", binary, ".")
	t.Logf("cli --version exit 0: %s", bytes.TrimSpace(testCommand(t, ctx, binary, "--version")))
	return binary
}

func TestNativeIntentConvergence(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix domain sockets")
	}
	temp, err := os.MkdirTemp("/tmp", "native396-intent-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(temp) })
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	binary := buildNativeTestCLI(t, ctx, temp)

	relay := server.New(config.Config{CORSOrigin: "*", StaticDir: t.TempDir()})
	web := httptest.NewServer(relay.Handler)
	t.Cleanup(func() { _ = relay.Close(); web.Close() })
	invite := filepath.Join(temp, "invite")
	gate := newNativeGate(t, web.URL)
	a := startParticipant(t, ctx, binary, gate.url, temp, "a", "--create", "--invite-out", invite,
		"--seed", filepath.Join("testdata", "native-loop.excalidraw"))
	a.checkReady("explicit_new_room", 1)
	b := startParticipant(t, ctx, binary, gate.url, temp, "b", "--invite", invite)
	b.checkReady("scene_init", 2)
	a.checkReady("explicit_new_room", 2)

	intent := func(op string, node map[string]any) map[string]any {
		return map[string]any{"operation_id": op, "drawing_id": "flow", "nodes": []map[string]any{node}}
	}
	node := func(label string, x, y float64) map[string]any {
		return map[string]any{"id": "worker", "label": label, "x": x, "y": y, "width": 130, "height": 64}
	}
	commit := func(op string, exit int) agentroom.Outcome {
		return decode[agentroom.Outcome](t, a.command("commit", exit, map[string]string{"operation_id": op}).Data)
	}
	verify := func(op string) agentroom.Outcome {
		result := a.command("verify", 0, map[string]string{"operation_id": op, "observer_socket": b.socket})
		if result.Code != "OBSERVED" {
			t.Fatalf("verify %s: %s", op, result.Code)
		}
		return decode[agentroom.Outcome](t, result.Data)
	}
	nativeView := a.command("intent", 0, intent("create", node("Worker", 40, 120)))
	plan := decode[struct {
		Identities map[string]string `json:"identities"`
	}](t, nativeView.Data)
	key := plan.Identities["worker"]
	if key == "" {
		t.Fatal("preview did not expose the stable native ID")
	}
	if sent := commit("create", 6); sent.Frames != 1 {
		t.Fatal("creation should send a single batch")
	}
	waitIntentField(t, b, key, "x", 40.0)
	verify("create")
	bNow := b.inspect()
	x, y := 55.0, 170.0
	b.apply(a, agentroom.Drawing{Operation: "manual-move", Kind: "move", ID: key, X: &x, Y: &y, Depends: map[string]string{key: bNow.Depends[key]}})
	label := map[string]any{"id": "worker", "label": "Runner"}
	labelPlan := decode[agentroom.Plan](t, a.command("intent", 0, intent("label-only", label)).Data)
	if len(labelPlan.Changes) != 1 || labelPlan.Changes[0].ID != key+"-label" {
		t.Fatal("label-only intent touched another object")
	}
	commit("label-only", 6)
	waitIntentField(t, b, key+"-label", "text", "Runner")
	evidence := verify("label-only")
	if decode[float64](t, evidence.VerifiedBaseline["worker"]["x"]) != 55 {
		t.Fatal("label readback did not independently capture the moved node's x baseline")
	}
	state := a.inspect()
	assertField(t, state, key, "x", 55.0)
	assertField(t, state, key, "y", 170.0)
	assertField(t, state, key+"-label", "text", "Runner")
	replay := decode[struct {
		Preserved []json.RawMessage `json:"preserved"`
		Conflicts []string          `json:"conflict_ids"`
	}](t, a.command("intent", 0, intent("replay-old-coordinates", node("Runner", 40, 120))).Data)
	if len(replay.Preserved) != 2 {
		t.Fatalf("expected two human-preserved positions, got %d", len(replay.Preserved))
	}
	if result := commit("replay-old-coordinates", 0); result.Code != "NOOP" || result.Frames != 0 || result.SemanticSatisfied == nil || *result.SemanticSatisfied {
		t.Fatalf("old declaration: %+v", result)
	}

	// A different target overlaps a fresh independent manual edit.
	bNow = b.inspect()
	x = 77
	b.apply(a, agentroom.Drawing{Operation: "manual-second-move", Kind: "move", ID: key, X: &x, Y: &y, Depends: map[string]string{key: bNow.Depends[key]}})
	conflict := a.command("intent", 5, intent("divergent", map[string]any{"id": "worker", "x": 100.0}))
	if conflict.Code != "CONFLICT" {
		t.Fatalf("overlap: %s", conflict.Code)
	}
	stable := a.inspect()
	peerStable := b.inspect()
	assertField(t, stable, key, "x", 77.0)
	var writes int
	for i := 0; i < 100; i++ {
		op := fmt.Sprintf("repeat-%03d", i)
		a.command("intent", 0, intent(op, node("Runner", 77, 170)))
		got := commit(op, 0)
		if got.Code != "NOOP" || got.Frames != 0 || got.ModelCalls != 0 || len(got.Effects) != 0 ||
			got.SemanticSatisfied == nil || !*got.SemanticSatisfied {
			t.Fatalf("round %d: %+v", i, got)
		}
		writes += got.Frames
		current := a.inspect()
		if !reflect.DeepEqual(stable.Depends, current.Depends) || stable.Snapshot.WriteFrames != current.Snapshot.WriteFrames {
			t.Fatalf("round %d changed versions or emitted frames", i)
		}
	}
	if !reflect.DeepEqual(peerStable.Depends, b.inspect().Depends) {
		t.Fatal("peer scene changed during NOOP loop")
	}
	t.Logf("100 repeated intents: %d write frames, zero version/nonce changes on both peers", writes)

	a.command("reconnect", 0, nil)
	a.checkReady("scene_init", 2)
	persisted := decode[struct {
		Identities map[string]string `json:"identities"`
	}](t, a.command("intent", 0, intent("after-reconnect", node("Runner", 77, 170))).Data)
	if persisted.Identities["worker"] != key || commit("after-reconnect", 0).Code != "NOOP" {
		t.Fatal("intent identity changed after reconnect")
	}

	// Independently capture the second manual move before declaring a
	// different x. The previous NOOP did not promote its observed value.
	a.command("intent", 0, intent("refresh-baseline", map[string]any{"id": "worker", "label": "Runner 2"}))
	commit("refresh-baseline", 6)
	waitIntentField(t, b, key+"-label", "text", "Runner 2")
	verify("refresh-baseline")

	// Save an offset's absolute target before reconnect and a fresh preview.
	relative := intent("relative-once", map[string]any{"id": "worker", "dx": 8.0})
	a.command("intent", 0, relative)
	a.command("leave", 0, nil, "--allow-last-copy")
	waitSocketGone(t, a)
	a = startParticipant(t, ctx, binary, gate.url, temp, "a", "--invite", invite)
	a.checkReady("scene_init", 2)
	a.command("intent", 0, relative)
	if result := commit("relative-once", 6); result.Frames != 1 {
		t.Fatalf("relative commit: %+v", result)
	}
	waitIntentField(t, b, key, "x", 85.0)
	verify("relative-once")
	if repeat := commit("relative-once", 6); repeat.Operation != "relative-once" {
		t.Fatal("relative operation did not retain identity")
	}
	assertField(t, a.inspect(), key, "x", 85.0)

	// Build a live binding, then move and scale to another absolute target
	// and return to the original geometry.
	b.apply(a, agentroom.Drawing{Operation: "build-endpoint", Kind: "nodes", Nodes: []agentroom.Node{
		{ID: "sink", Label: "Sink", X: 410, Y: 170, Width: 130, Height: 64},
	}})
	joined := b.inspect()
	b.apply(a, agentroom.Drawing{Operation: "build-arrow", Kind: "arrow", ID: "link", Start: key, End: "sink", Label: "Flow",
		Depends: map[string]string{key: joined.Depends[key], "sink": joined.Depends["sink"]}})
	beforeScale := a.inspect()
	for _, step := range []struct {
		op      string
		x, w, h float64
	}{{"scale-away", 110, 160, 84}, {"scale-back", 85, 130, 64}} {
		a.command("intent", 0, intent(step.op, map[string]any{"id": "worker", "x": step.x, "width": step.w, "height": step.h}))
		commit(step.op, 6)
		waitIntentField(t, b, key, "width", step.w)
		verify(step.op)
	}
	afterScale := a.inspect()
	for _, target := range []string{key, key + "-label", "link", "link-label"} {
		for _, name := range []string{"x", "y", "width", "height", "points", "startBinding", "endBinding", "boundElements"} {
			if !bytes.Equal(elementField(beforeScale, target, name), elementField(afterScale, target, name)) {
				t.Fatalf("round-trip geometry drift: %s.%s", target, name)
			}
		}
	}
	t.Log("absolute move/scale round trip preserved bindings, geometry and arrow label")

	// A peer edit after preview invalidates the dependent plan before send.
	a.command("intent", 0, intent("stale-intent", map[string]any{"id": "worker", "label": "Stale"}))
	preEdit := b.inspect()
	b.apply(a, agentroom.Drawing{Operation: "manual-after-preview", Kind: "move", ID: key, X: &x, Y: &y, Depends: map[string]string{key: preEdit.Depends[key]}})
	beforeStale := a.inspect().Snapshot.WriteFrames
	result := commit("stale-intent", 5)
	if result.Frames != 0 || len(result.Conflicts) == 0 || a.inspect().Snapshot.WriteFrames != beforeStale {
		t.Fatalf("stale intent affected live scene: %+v", result)
	}
	assertField(t, a.inspect(), key+"-label", "text", "Runner 2")

	exerciseNativeRaces(t, a, b, gate)

	// Losing the staged connection forbids sending the old plan.
	a.command("intent", 0, intent("lost-before-send", map[string]any{"id": "worker", "label": "Before"}))
	a.command("reconnect", 0, nil)
	a.checkReady("scene_init", 2)
	if gone := commit("lost-before-send", 6); gone.Frames != 0 || gone.Operation != "lost-before-send" {
		t.Fatalf("stale connection sent an edit: %+v", gone)
	}
	exerciseLostReadback(t, a, b, gate, invite, key, intent("lost-after-send", map[string]any{"id": "worker", "label": "After"}))

}

func waitIntentField[T comparable](t *testing.T, p participant, key, field string, value T) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		view := p.inspect()
		for _, element := range view.Snapshot.Elements {
			if decode[string](t, element["id"]) != key {
				continue
			}
			var actual T
			if json.Unmarshal(element[field], &actual) == nil && actual == value {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("peer did not observe %s.%s=%v", key, field, value)
}

func elementField(view inspected, key, field string) json.RawMessage {
	for _, e := range view.Snapshot.Elements {
		var native string
		if json.Unmarshal(e["id"], &native) == nil && native == key {
			return e[field]
		}
	}
	return nil
}

func waitSocketGone(t *testing.T, p participant) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Lstat(p.socket); os.IsNotExist(err) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("session socket still present after leave")
}

func exerciseNativeRaces(t *testing.T, a, b participant, gate *nativeGate) {
	t.Helper()
	preview := func(p participant, op, key, field, value string) {
		view := p.inspect()
		p.command("preview", 0, agentroom.Draft{Operation: op, Depends: map[string]string{key: view.Depends[key]},
			Edits: []agentroom.Edit{{ID: key, Set: agentroom.Element{field: json.RawMessage(value)}}}})
	}
	commit := func(p participant, op string) agentroom.Outcome {
		return decode[agentroom.Outcome](t, p.command("commit", 6, map[string]string{"operation_id": op}).Data)
	}
	preview(a, "disjoint-a", "original-text", "text", `"A has text"`)
	preview(b, "disjoint-b", "original-shape", "x", `245`)
	first := commit(a, "disjoint-a")
	waitIntentField(t, b, "original-text", "text", "A has text")
	second := commit(b, "disjoint-b")
	waitIntentField(t, a, "original-shape", "x", 245.0)
	b.command("readback", 0, first)
	a.command("readback", 0, second)

	preview(a, "race-a", "original-text", "text", `"race A"`)
	preview(b, "race-b", "original-text", "text", `"race B"`)
	release, arrivals := gate.hold()
	defer release()
	one, two := commit(a, "race-a"), commit(b, "race-b")
	for range 2 {
		select {
		case <-arrivals:
		case <-time.After(3 * time.Second):
			release()
			t.Fatal("relay gate saw fewer than two pending broadcasts")
		}
	}
	release()
	oneNonce := decode[int64](t, one.Effects[0].Fields["versionNonce"])
	twoNonce := decode[int64](t, two.Effects[0].Fields["versionNonce"])
	oneVersion := decode[int64](t, one.Effects[0].Fields["version"])
	twoVersion := decode[int64](t, two.Effects[0].Fields["version"])
	if oneVersion != twoVersion || one.Frames != 1 || two.Frames != 1 {
		t.Fatal("the race did not start from the same version")
	}
	t.Logf("same-object native race: version=%d, nonces A=%d B=%d", oneVersion, oneNonce, twoNonce)
	switch {
	case oneNonce < twoNonce:
		waitIntentField(t, b, "original-text", "text", "race A")
		a.command("readback", 6, two)
		b.command("readback", 0, one)
	case oneNonce > twoNonce:
		waitIntentField(t, a, "original-text", "text", "race B")
		b.command("readback", 6, one)
		a.command("readback", 0, two)
	default:
		a.command("readback", 6, two)
		b.command("readback", 6, one)
		t.Log("exact version/nonce tie retained each participant's local revision")
	}

	// A readback may contain exact evidence for just part of a batch.
	op := "partial-a"
	aView := a.inspect()
	a.command("preview", 0, agentroom.Draft{Operation: op,
		Depends: map[string]string{"original-text": aView.Depends["original-text"], "original-shape": aView.Depends["original-shape"]},
		Edits: []agentroom.Edit{
			{ID: "original-text", Set: agentroom.Element{"text": json.RawMessage(`"partial text"`)}},
			{ID: "original-shape", Set: agentroom.Element{"x": json.RawMessage(`275`)}},
		}})
	partial := commit(a, op)
	waitIntentField(t, b, "original-text", "text", "partial text")
	waitIntentField(t, b, "original-shape", "x", 275.0)
	preview(b, "change-after-batch", "original-shape", "x", `275.5`)
	commit(b, "change-after-batch")
	evidence := decode[agentroom.Outcome](t, b.command("readback", 6, partial).Data)
	if len(evidence.Items) != 2 || !evidence.Items[0].Independent || evidence.Items[1].Independent || evidence.Items[1].Satisfied {
		t.Fatalf("partial evidence was misclassified: %+v", evidence)
	}
}

// The gate holds only client edit broadcasts on their way to the stock relay.
// It makes both local preflights finish before either sees the competing edit.
type nativeGate struct {
	url        string
	mu         sync.Mutex
	wait       <-chan struct{}
	seen       chan struct{}
	disconnect bool
}

func newNativeGate(t *testing.T, relay string) *nativeGate {
	t.Helper()
	gate := &nativeGate{}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstream, _, err := websocket.DefaultDialer.DialContext(r.Context(), "ws"+strings.TrimPrefix(relay, "http")+r.URL.RequestURI(), nil)
		if err != nil {
			http.Error(w, "relay unavailable", http.StatusBadGateway)
			return
		}
		defer func() { _ = upstream.Close() }()
		client, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = client.Close() }()
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer func() { _ = client.Close() }()
			for {
				kind, frame, err := upstream.ReadMessage()
				if err != nil || client.WriteMessage(kind, frame) != nil {
					return
				}
			}
		}()
		defer func() { _ = upstream.Close(); <-done }()
		for {
			kind, frame, err := client.ReadMessage()
			if err != nil {
				return
			}
			gate.mu.Lock()
			wait, seen, disconnect := gate.wait, gate.seen, gate.disconnect
			gate.mu.Unlock()
			if kind == websocket.TextMessage && wait != nil && bytes.Contains(frame, []byte(`["server-broadcast",`)) {
				seen <- struct{}{}
				select {
				case <-wait:
				case <-r.Context().Done():
					return
				}
				if disconnect {
					return
				}
			}
			if upstream.WriteMessage(kind, frame) != nil {
				return
			}
		}
	}))
	t.Cleanup(proxy.Close)
	gate.url = proxy.URL
	return gate
}

func (g *nativeGate) hold() (func(), <-chan struct{}) {
	return g.holdBroadcast(false)
}

func (g *nativeGate) holdBroadcast(disconnect bool) (func(), <-chan struct{}) {
	g.mu.Lock()
	defer g.mu.Unlock()
	wait, seen := make(chan struct{}), make(chan struct{}, 8)
	g.wait, g.seen, g.disconnect = wait, seen, disconnect
	release := sync.OnceFunc(func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.wait, g.seen, g.disconnect = nil, nil, false
		close(wait)
	})
	return release, seen
}

func exerciseLostReadback(t *testing.T, a, b participant, gate *nativeGate, invite, key string, input map[string]any) {
	t.Helper()
	a.command("intent", 0, input)
	release, arrivals := gate.hold()
	defer release()
	op := "lost-after-send"
	sent := decode[agentroom.Outcome](t, a.command("commit", 6, map[string]string{"operation_id": op}).Data)
	if sent.Frames != 1 {
		t.Fatal("the test did not queue an update")
	}
	select {
	case <-arrivals:
	case <-time.After(3 * time.Second):
		t.Fatal("the relay gate did not see the update")
	}
	b.command("leave", 0, nil, "--allow-last-copy")
	waitSocketGone(t, b)
	a.checkReady("scene_init", 1)
	release()
	b = startParticipant(t, b.ctx, b.binary, gate.url, filepath.Dir(b.socket), "b", "--invite", invite)
	b.checkReady("scene_init", 2)
	waitIntentField(t, b, key+"-label", "text", "After")
	result := a.command("verify", 6, map[string]string{"operation_id": op, "observer_socket": b.socket})
	evidence := decode[agentroom.Outcome](t, result.Data)
	if evidence.Operation != op || len(evidence.Items) != 1 || !evidence.Items[0].Satisfied || evidence.Items[0].Independent ||
		len(evidence.VerifiedBaseline) != 0 {
		t.Fatalf("sender-served initial scene misclassified as independent evidence: %+v", evidence)
	}
	t.Log("matching sender-served initial scene remained UNCONFIRMED; verified baseline was not advanced")
}
