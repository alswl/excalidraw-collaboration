package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/alswl/excalidraw-collaboration/cmd/excalidraw-cli/internal/agentroom"
	"github.com/alswl/excalidraw-room-go/pkg/config"
	"github.com/alswl/excalidraw-room-go/pkg/server"
)

func startP1Creator(t *testing.T, seed, storage string) (participant, *nativeGate, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix domain sockets")
	}
	dir, err := os.MkdirTemp("/tmp", "n396-p1-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	t.Cleanup(cancel)
	binary := buildNativeTestCLI(t, ctx, dir)
	relay := server.New(config.Config{CORSOrigin: "*", StaticDir: t.TempDir()})
	web := httptest.NewServer(relay.Handler)
	t.Cleanup(func() { _ = relay.Close(); web.Close() })
	gate := newNativeGate(t, web.URL)
	invite := filepath.Join(dir, "invite")
	args := []string{"--create", "--invite-out", invite, "--seed", seed}
	if storage != "" {
		args = append(args, "--storage-url", storage)
	}
	a := startParticipant(t, ctx, binary, gate.url, dir, "a", args...)
	a.checkReady("explicit_new_room", 1)
	return a, gate, invite
}

func joinP1(t *testing.T, a participant, relay, label, invite string, storage ...string) participant {
	t.Helper()
	args := append([]string{"--invite", invite}, storage...)
	return startParticipant(t, a.ctx, a.binary, relay, filepath.Dir(a.socket), label, args...)
}

func TestNativeP1ConcurrentTail(t *testing.T) {
	testNativeConcurrentTail(t, false)
}

func TestNativeP2UndoConcurrentTail(t *testing.T) {
	testNativeConcurrentTail(t, true)
}

func testNativeConcurrentTail(t *testing.T, undoTail bool) {
	t.Helper()
	a, gate, invite := startP1Creator(t, "testdata/native-loop.excalidraw", "")
	b := joinP1(t, a, gate.url, "b", invite)
	b.checkReady("scene_init", 2)
	a.checkReady("explicit_new_room", 2)
	left, right := primitive("append-a", "rectangle", 300, 20), primitive("append-b", "ellipse", 500, 20)
	left["operation_id"], right["operation_id"] = "append-a", "append-b"
	one := decode[agentroom.Plan](t, a.command("edit", 0, left).Data)
	two := decode[agentroom.Plan](t, b.command("edit", 0, right).Data)
	index := decode[string](t, one.Changes[0].Create["index"])
	if index != decode[string](t, two.Changes[0].Create["index"]) {
		t.Fatal("fixture did not create equal tail indices")
	}
	release, arrivals := gate.hold()
	defer release()
	sentA := decode[agentroom.Outcome](t, a.command("commit", 6, map[string]string{"operation_id": one.Operation}).Data)
	sentB := decode[agentroom.Outcome](t, b.command("commit", 6, map[string]string{"operation_id": two.Operation}).Data)
	for range 2 {
		select {
		case <-arrivals:
		case <-time.After(3 * time.Second):
			t.Fatal("did not queue both concurrent creates")
		}
	}
	if undoTail {
		undo := b.command("undo", 0, map[string]string{"operation_id": "undo-append-b", "original_operation_id": two.Operation})
		if undo.Code != "OK" {
			t.Fatalf("undo preview returned %s", undo.Code)
		}
	}
	release()
	waitIntentField(t, a, "append-b", "x", 500.0)
	waitIntentField(t, b, "append-a", "x", 300.0)
	beforeA, beforeB := a.inspect(), b.inspect()
	t.Logf("both concurrent creates proposed tail index %s; merged indices %s, %s", index,
		elementField(beforeA, "append-a", "index"), elementField(beforeA, "append-b", "index"))
	a.command("edit", 0, map[string]any{"operation_id": "edit-after-tail", "kind": "move", "id": "append-a", "dx": 20,
		"dependencies": map[string]string{"append-a": beforeA.Depends["append-a"]}})
	if !reflect.DeepEqual(beforeA.Depends, beforeB.Depends) {
		t.Fatal("index repair did not converge")
	}
	assertField(t, beforeA, "original-text", "index", "a0")
	assertField(t, beforeA, "original-shape", "index", "a1")
	assertField(t, beforeA, "append-a", "index", "a2")
	assertField(t, beforeA, "append-b", "index", "a3")
	assertField(t, beforeA, "append-a", "version", 1)
	assertField(t, beforeA, "append-b", "version", 1)
	if beforeA.Snapshot.WriteFrames != 1 || beforeB.Snapshot.WriteFrames != 1 {
		t.Fatal("index repair emitted a write frame")
	}
	b.command("readback", 0, sentA)
	a.command("readback", 0, sentB)
	if undoTail {
		sent := decode[agentroom.Outcome](t, b.command("commit", 6, map[string]string{"operation_id": "undo-append-b"}).Data)
		if sent.Frames != 1 {
			t.Fatalf("undo wrote %d frames", sent.Frames)
		}
		waitIntentField(t, a, "append-b", "isDeleted", true)
		a.command("readback", 0, sent)
		assertField(t, a.inspect(), "append-a", "isDeleted", false)
		return
	}
	p := nativePair{a: a, b: b}
	p.apply("edit-after-tail")
	p.preview("edit", "order-after-tail", map[string]any{"kind": "order", "id": "append-a", "direction": "front",
		"dependencies": map[string]string{"append-a": a.inspect().Depends["append-a"]}})
	p.apply("order-after-tail")
	assertField(t, b.inspect(), "append-a", "index", "a3")

}

func TestNativeP1LocalIntent(t *testing.T) {
	a, gate, invite := startP1Creator(t, "testdata/native-loop.excalidraw", "")
	create := map[string]any{"id": "worker", "x": 40, "y": 120, "width": 130, "height": 64, "label": "Worker"}
	intent := func(op string, node map[string]any) commandResult {
		return a.command("intent", 0, map[string]any{"drawing_id": "p1-local", "operation_id": op, "nodes": []map[string]any{node}})
	}
	intent("local-create", create)
	commit := func(op string, exit int) agentroom.Outcome {
		return decode[agentroom.Outcome](t, a.command("commit", exit, map[string]string{"operation_id": op}).Data)
	}
	first := commit("local-create", 6)
	if first.Frames != 0 || len(first.Effects) == 0 {
		t.Fatalf("unexpected solo commit: %+v", first)
	}
	t.Log("solo intent creation changed local scene with zero write frames")
	intent("local-next", map[string]any{"id": "worker", "label": "Local"})
	if first.SemanticSatisfied == nil || !*first.SemanticSatisfied {
		t.Fatal("the local creation failed to report semantic satisfaction")
	}
	if local := commit("local-next", 6); local.Frames != 0 || len(local.Effects) == 0 {
		t.Fatalf("local continuation advanced online evidence: %+v", local)
	}
	intent("local-noop", map[string]any{"id": "worker", "label": "Local"})
	if noop := commit("local-noop", 0); noop.Frames != 0 || noop.SemanticSatisfied == nil || !*noop.SemanticSatisfied {
		t.Fatalf("expected a semantically satisfied local no-op: %+v", noop)
	}
	b := joinP1(t, a, gate.url, "b", invite)
	b.checkReady("scene_init", 2)
	verified := a.command("verify", 6, map[string]string{"operation_id": "local-next", "observer_socket": b.socket})
	evidence := decode[agentroom.Outcome](t, verified.Data)
	if verified.Code != "UNCONFIRMED" || evidence.SemanticSatisfied == nil || !*evidence.SemanticSatisfied ||
		len(evidence.Items) != 1 || evidence.Items[0].Independent {
		t.Fatal("sender-served initial scene claimed independent evidence")
	}
}

func TestNativeP1ReconnectWitness(t *testing.T) {
	a, gate, invite := startP1Creator(t, "testdata/native-loop.excalidraw", "")
	b := joinP1(t, a, gate.url, "b", invite)
	b.checkReady("scene_init", 2)
	a.checkReady("explicit_new_room", 2)
	p := nativePair{a: a, b: b}
	p.preview("edit", "before-reconnect", map[string]any{"kind": "move", "id": "original-shape", "dx": 10,
		"dependencies": map[string]string{"original-shape": a.inspect().Depends["original-shape"]}})
	sent := p.apply("before-reconnect")
	b.command("reconnect", 0, nil)
	b.checkReady("scene_init", 2)
	if result := b.command("readback", 0, sent); result.Code != "OBSERVED" {
		t.Fatal("reconnect lost the direct UPDATE witness")
	}
	peer := nativePair{a: b, b: a}
	peer.preview("edit", "after-reconnect", map[string]any{"kind": "move", "id": "original-shape", "dx": 30,
		"dependencies": map[string]string{"original-shape": b.inspect().Depends["original-shape"]}})
	peer.apply("after-reconnect")
	stale := decode[agentroom.Outcome](t, b.command("readback", 6, sent).Data)
	if stale.SemanticSatisfied == nil || *stale.SemanticSatisfied || stale.Items[0].Independent {
		t.Fatal("old witness confirmed an element that subsequently changed")
	}
	a.command("reconnect", 0, nil)
	a.checkReady("scene_init", 2)
	if result := a.command("readback", 6, sent); result.Code != "UNCONFIRMED" {
		t.Fatal("submitting session verified its own edit after reconnect")
	}
}

func TestNativeP1ImageHandoff(t *testing.T) {
	dir := t.TempDir()
	storage := startFileAPIFixture(t, "")
	base := storage.server.URL + "/api/v2"
	a, gate, invite := startP1Creator(t, makeImageSeed(t, dir), base)
	fileID := decode[string](t, elementField(a.inspect(), "original-png", "fileId"))
	storage.unavailable.Store(true)
	before := storage.gets.Load()
	b := joinP1(t, a, gate.url, "b", invite, "--storage-url", base)
	b.checkReady("scene_init", 2)
	a.checkReady("explicit_new_room", 2)
	if storage.gets.Load() != before {
		t.Fatal("handoff cold-read an already verified resource")
	}
	assertField(t, b.inspect(), "original-png", "fileId", fileID)
	gap := b.command("export", 6, nil)
	if gap.Code != "UNCONFIRMED" || gap.Message == "" || !slices.Contains(b.inspect().Snapshot.UnverifiedImages, "original-png") {
		t.Fatal("the receiver did not report the unavailable image")
	}
	metadata := decode[agentroom.SeedDrawing](t, gap.Data)
	if len(metadata.Files) != 0 || len(metadata.Elements) != len(b.inspect().Snapshot.Elements) {
		t.Fatal("resource failure did not retain the scene metadata")
	}
	output := filepath.Join(dir, "missing-resource.excalidraw")
	b.command("export", 6, nil, "--output", output)
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatalf("resource failure created a drawing file: %v", err)
	}
	t.Logf("initial scene ready with zero repeat GETs; export exit 6: %s", gap.Message)
	storage.unavailable.Store(false)
	checkNativeImageBytes(t, b, fileID)
	checkNativeImageExport(t, b, fileID)
}

func TestNativeP1UnprovenPeerLeave(t *testing.T) {
	a, gate, invite := startP1Creator(t, "testdata/native-loop.excalidraw", "")
	release, arrivals := gate.hold()
	defer release()
	b := joinP1(t, a, gate.url, "b", invite)
	select {
	case <-arrivals:
	case <-time.After(3 * time.Second):
		t.Fatal("fixture did not queue the sole complete snapshot")
	}
	a.checkReady("explicit_new_room", 2)
	b.checkReady("awaiting_initial", 2)
	a.command("leave", 1, nil)
	release()
	b.checkReady("scene_init", 2)
	peer := nativePair{a: b, b: a}
	peer.preview("edit", "peer-whole-scene", map[string]any{"kind": "move", "ids": []string{"original-text", "original-shape"},
		"dx": 18, "dependencies": b.inspect().Depends})
	peer.apply("peer-whole-scene")
	a.command("leave", 0, nil)
	t.Log("leave succeeds after a fresh local proof of every current scene revision")
}

func TestNativeUndoAbsentFieldReadback(t *testing.T) {
	fixture, err := os.ReadFile("testdata/native-loop.excalidraw")
	if err != nil {
		t.Fatal(err)
	}
	drawing := decode[agentroom.SeedDrawing](t, fixture)
	drawing.Elements[0]["strokeColor"] = json.RawMessage("null")
	fixture, err = json.Marshal(drawing)
	if err != nil {
		t.Fatal(err)
	}
	seed := filepath.Join(t.TempDir(), "field-presence.excalidraw")
	if err := os.WriteFile(seed, fixture, 0600); err != nil {
		t.Fatal(err)
	}
	a, gate, invite := startP1Creator(t, seed, "")
	b := joinP1(t, a, gate.url, "b", invite)
	b.checkReady("scene_init", 2)
	a.checkReady("explicit_new_room", 2)
	p := nativePair{a: a, b: b}
	const target = "original-shape"
	p.preview("edit", "set-stroke", map[string]any{"kind": "style", "id": target,
		"style": map[string]string{"strokeColor": "#1075a9"}, "dependencies": map[string]string{target: a.inspect().Depends[target]}})
	p.apply("set-stroke")
	p.preview("undo", "remove-stroke", map[string]any{"original_operation_id": "set-stroke"})
	release, arrivals := gate.hold()
	defer release()
	sent := decode[agentroom.Outcome](t, a.command("commit", 6, map[string]string{"operation_id": "remove-stroke"}).Data)
	if sent.Frames != 1 {
		t.Fatalf("undo wrote %d frames", sent.Frames)
	}
	select {
	case <-arrivals:
	case <-time.After(3 * time.Second):
		t.Fatal("the outgoing undo was not held")
	}
	early := decode[agentroom.Outcome](t, b.command("readback", 6, sent).Data)
	t.Logf("before delivery: code=%s semantic_satisfied=%t", early.Code, early.SemanticSatisfied != nil && *early.SemanticSatisfied)
	if early.SemanticSatisfied == nil || *early.SemanticSatisfied {
		t.Fatal("peer still has the old strokeColor")
	}
	release()
	deadline := time.Now().Add(3 * time.Second)
	for len(elementField(b.inspect(), target, "strokeColor")) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("peer did not see the removed field")
		}
		time.Sleep(10 * time.Millisecond)
	}
	seen := decode[agentroom.Outcome](t, b.command("readback", 0, sent).Data)
	if seen.SemanticSatisfied == nil || !*seen.SemanticSatisfied ||
		!slices.Equal(sent.Effects[0].Removed, []string{"strokeColor"}) ||
		!slices.Equal(seen.Items[0].Removed, []string{"strokeColor"}) {
		t.Fatal("peer should observe the genuinely absent field")
	}
	if _, exists := seen.Items[0].Actual["strokeColor"]; exists {
		t.Fatal("readback reported a value for an absent field")
	}

	// Exercise the same removal expectation on a fixture with explicit JSON
	// null. It has no matching write witness and must also fail semantics.
	sent.Effects[0].ID = "original-text"
	null := decode[agentroom.Outcome](t, b.command("readback", 6, sent).Data)
	if null.SemanticSatisfied == nil || *null.SemanticSatisfied || string(null.Items[0].Actual["strokeColor"]) != "null" {
		t.Fatalf("explicit null was treated as an absent field: %+v", null)
	}
	sent.Effects[0].ID = target
	sent.Effects[0].Fields["strokeColor"] = json.RawMessage("null")
	sent.Effects[0].Removed = nil
	absent := decode[agentroom.Outcome](t, b.command("readback", 6, sent).Data)
	if _, present := absent.Items[0].Actual["strokeColor"]; absent.SemanticSatisfied == nil || *absent.SemanticSatisfied || present {
		t.Fatalf("an absent field was reported as JSON null: %+v", absent)
	}
}
