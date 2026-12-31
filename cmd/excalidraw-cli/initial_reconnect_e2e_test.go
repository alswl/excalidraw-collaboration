package main

import (
	"testing"
	"time"

	"github.com/alswl/excalidraw-collaboration/cmd/excalidraw-cli/internal/agentroom"
)

func TestNativeReconnectRetainsTombstoneAfterDelayedDeparture(t *testing.T) {
	a, gate, invite := startP1Creator(t, "testdata/native-loop.excalidraw", "")
	b := joinP1(t, a, gate.url, "b", invite)
	b.checkReady("scene_init", 2)
	a.checkReady("explicit_new_room", 2)

	p := nativePair{a: a, b: b}
	p.preview("edit", "delayed-delete", map[string]any{
		"kind": "delete", "id": "original-shape",
		"dependencies": map[string]string{"original-shape": a.inspect().Depends["original-shape"]},
	})
	disconnect, queued := gate.holdBroadcast(true)
	defer disconnect()
	a.command("commit", 6, map[string]string{"operation_id": "delayed-delete"})
	select {
	case <-queued:
	case <-time.After(3 * time.Second):
		t.Fatal("the transport did not queue the native deletion")
	}
	retained := a.inspect()
	assertField(t, retained, "original-shape", "isDeleted", true)
	disconnect()

	waitState := func(warning string, state string) {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for {
			status := decode[agentroom.Snapshot](t, a.command("status", 0, nil).Data)
			if status.State == state && (warning == "" || warning == status.Warning) {
				t.Logf("status exit 0: state=%s warning=%s", status.State, status.Warning)
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("expected %s (%s) after connection change, got %s (%s)", state, warning, status.State, status.Warning)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	waitState("", "disconnected")
	b.checkReady("scene_init", 1)
	assertField(t, b.inspect(), "original-shape", "isDeleted", false)
	a.command("reconnect", 0, nil)
	waitState("STALE_INITIAL_SCENE", "awaiting_initial")
	after := a.inspect()
	assertField(t, after, "original-shape", "isDeleted", true)
	if after.Depends["original-shape"] != retained.Depends["original-shape"] || after.Snapshot.WriteFrames != retained.Snapshot.WriteFrames {
		t.Fatal("a stale peer changed the retained tombstone or caused an additional write")
	}
	if refused := a.command("edit", 1, map[string]any{
		"operation_id": "stale-reconnect-edit", "kind": "move", "id": "original-text", "dx": 10,
		"dependencies": map[string]string{"original-text": after.Depends["original-text"]},
	}); refused.Code != "UNSYNCED" {
		t.Fatalf("stale initial admitted editing: %s", refused.Code)
	}
	if saved := b.command("status", 0, nil); saved.Code != "OK" {
		t.Fatal("stale peer stopped responding")
	}
}
