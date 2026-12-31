package main

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/alswl/excalidraw-collaboration/cmd/excalidraw-cli/internal/agentroom"
)

type initialReadbackResult struct {
	agentroom.Outcome
	InitialEvidence *struct {
		Scene  string    `json:"scene_digest"`
		Source string    `json:"source_connection"`
		Target string    `json:"target_connection"`
		SentAt time.Time `json:"sent_at"`
		ReadAt time.Time `json:"read_at"`
	} `json:"initial_evidence"`
}

func TestNativeLocalInitialProof(t *testing.T) {
	a, gate, invite := startP1Creator(t, "testdata/native-loop.excalidraw", "")
	source := joinP1(t, a, gate.url, "source", invite)
	source.checkReady("scene_init", 2)
	a.checkReady("explicit_new_room", 2)
	p := nativePair{a: a, b: source}
	p.preview("edit", "handoff-change", map[string]any{"kind": "move", "id": "original-shape", "dx": 20,
		"dependencies": map[string]string{"original-shape": a.inspect().Depends["original-shape"]}})
	sent := p.apply("handoff-change")
	a.command("leave", 0, nil, "--allow-last-copy")
	waitSocketGone(t, a)
	source.checkReady("scene_init", 1)

	b := joinP1(t, a, gate.url, "observer", invite)
	b.checkReady("scene_init", 2)
	b.command("readback", 6, sent)
	input := map[string]any{"data": sent, "initial_source_socket": source.socket}
	result := decode[initialReadbackResult](t, b.command("readback", 0, input).Data)
	proof := result.InitialEvidence
	if result.Code != "OBSERVED" || result.Frames != 0 || len(result.Items) != 1 || !result.Items[0].Independent ||
		proof == nil || proof.Scene == "" || proof.Target != b.inspect().Snapshot.Connection ||
		proof.Source != source.inspect().Snapshot.Connection || proof.SentAt.After(proof.ReadAt) {
		t.Fatalf("independent initial did not prove the write: %+v", result)
	}
	input["initial_source_socket"] = b.socket
	b.command("readback", 6, input)
	input["initial_source_socket"] = source.socket
	newer := nativePair{a: source, b: b}
	newer.preview("edit", "change-after-handoff", map[string]any{"kind": "style", "id": "original-text",
		"style":        map[string]string{"strokeColor": "#aa4433"},
		"dependencies": map[string]string{"original-text": source.inspect().Depends["original-text"]}})
	newer.apply("change-after-handoff")
	if stale := decode[initialReadbackResult](t, b.command("readback", 6, input).Data); stale.InitialEvidence != nil ||
		stale.SemanticSatisfied == nil || !*stale.SemanticSatisfied {
		t.Fatal("an earlier full-scene digest proved a changed scene")
	}
	t.Log("matching named source proved the initial scene; missing, wrong and superseded proof stayed unconfirmed")
}

func TestNativeLocalInitialIntent(t *testing.T) {
	a, gate, invite := startP1Creator(t, "testdata/native-loop.excalidraw", "")
	const operation = "solo-handoff"
	a.command("intent", 0, map[string]any{"operation_id": operation, "drawing_id": "solo",
		"nodes": []map[string]any{{"id": "worker", "label": "Worker", "x": 40, "y": 160, "width": 160, "height": 64}}})
	sent := decode[agentroom.Outcome](t, a.command("commit", 6, map[string]string{"operation_id": operation}).Data)
	if sent.Frames != 0 || !sent.LocalApplied {
		t.Fatal("expected a zero-frame local edit")
	}
	source := joinP1(t, a, gate.url, "source", invite)
	source.checkReady("scene_init", 2)
	self := map[string]string{"operation_id": operation, "observer_socket": source.socket, "initial_source_socket": a.socket}
	a.command("verify", 6, self)
	a.command("leave", 0, nil, "--allow-last-copy")
	waitSocketGone(t, a)
	source.checkReady("scene_init", 1)
	b := joinP1(t, a, gate.url, "observer", invite)
	b.checkReady("scene_init", 2)
	a = joinP1(t, a, gate.url, "a", invite)
	a.checkReady("scene_init", 3)
	proof := decode[initialReadbackResult](t, a.command("verify", 0, map[string]string{
		"operation_id": operation, "observer_socket": b.socket, "initial_source_socket": source.socket,
	}).Data)
	if proof.InitialEvidence == nil || proof.SemanticSatisfied == nil || !*proof.SemanticSatisfied ||
		proof.VerifiedBaseline["worker"] == nil {
		t.Fatal("the zero-frame intent did not gain an independent baseline")
	}
	source.command("readback", 6, map[string]any{"data": sent, "initial_source_socket": a.socket})
	t.Log("solo intent: sender-served initial rejected, independent initial verified after submitting CLI restart")
}

func TestNativeLostCommitReply(t *testing.T) {
	p := startNativePair(t, false)
	p.preview("edit", "lost-reply", map[string]any{"kind": "move", "id": "original-shape", "dx": 20,
		"dependencies": map[string]string{"original-shape": p.a.inspect().Depends["original-shape"]}})
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: p.a.socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	input := json.RawMessage(`{"operation_id":"lost-reply"}`)
	if err := json.NewEncoder(conn).Encode(request{Command: "commit", Input: input}); err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	waitIntentField(t, p.b, "original-shape", "x", 220.0)
	before := p.a.inspect()
	raw := p.a.command("commit", 6, input).Data
	reply := decode[struct {
		agentroom.Outcome
		OriginalFrames *int `json:"original_write_frames"`
	}](t, raw)
	t.Logf("lost response retry reported %d frames, cumulative sender frames %d", reply.Frames, before.Snapshot.WriteFrames)
	if reply.Frames != 0 || reply.OriginalFrames == nil || *reply.OriginalFrames != 1 || before.Snapshot.WriteFrames != 1 {
		t.Fatal("reply recovery did not distinguish original and current writes")
	}
	p.b.command("readback", 0, raw)
	after := p.a.inspect()
	if !reflect.DeepEqual(before.Depends, after.Depends) || before.Snapshot.WriteFrames != after.Snapshot.WriteFrames {
		t.Fatal("reply recovery changed the scene")
	}
}

func TestNativeCommitReplyUnavailable(t *testing.T) {
	p := startNativePair(t, false)
	p.preview("edit", "lost-cli-reply", map[string]any{"kind": "move", "id": "original-shape", "dx": 20,
		"dependencies": map[string]string{"original-shape": p.a.inspect().Depends["original-shape"]}})
	proxy := filepath.Join(p.dir, "reply-loss.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: proxy, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	if err := os.Chmod(proxy, 0600); err != nil {
		t.Fatal(err)
	}
	forwarded := make(chan error, 1)
	go func() {
		conn, err := listener.AcceptUnix()
		if err != nil {
			forwarded <- err
			return
		}
		defer func() { _ = conn.Close() }()
		var req request
		if err := readJSON(conn, &req); err != nil {
			forwarded <- err
			return
		}
		_, err = exchangeLocal(p.a.ctx, p.a.socket, req)
		forwarded <- err
	}()
	client := p.a
	client.socket = proxy
	result := client.command("commit", 6, map[string]string{"operation_id": "lost-cli-reply"})
	if err := <-forwarded; err != nil {
		t.Fatal(err)
	}
	if result.Code != "UNCONFIRMED" || decode[agentroom.Outcome](t, result.Data).Operation != "lost-cli-reply" {
		t.Fatal("the CLI lost the operation ID along with its response")
	}
	waitIntentField(t, p.b, "original-shape", "x", 220.0)
	p.b.command("readback", 0, p.a.command("commit", 6, map[string]string{"operation_id": "lost-cli-reply"}).Data)
	if p.a.inspect().Snapshot.WriteFrames != 1 {
		t.Fatal("recovering the response sent another write")
	}
}

func TestNativeReusedOperationID(t *testing.T) {
	p := startNativePair(t, false)
	body := primitive("first-shape", "rectangle", 300, 250)
	p.preview("edit", "used-id", body)
	p.apply("used-id")
	before := p.a.inspect()
	p.a.command("draw", 5, agentroom.Drawing{Operation: "used-id", Kind: "nodes",
		Nodes: []agentroom.Node{{ID: "different-shape", Label: "Different", X: 100, Y: 150, Width: 130, Height: 64}}})
	p.a.command("commit", 1, map[string]any{"operation_id": "used-id", "changes": []string{"unexpected"}})
	if err := privateWrite(operationJournalPath(p.a, "reserved-storage")+".storage", []byte("reserved-storage\n")); err != nil {
		t.Fatal(err)
	}
	p.a.command("edit", 5, map[string]any{"operation_id": "reserved-storage", "kind": "create",
		"shape": "ellipse", "id": "storage-collision", "x": 15, "y": 15, "width": 20, "height": 20})
	p.a.command("intent", 5, map[string]any{"operation_id": "reserved-storage", "drawing_id": "reserved",
		"nodes": []map[string]any{{"id": "worker", "label": "Worker", "x": 40, "y": 160, "width": 160, "height": 64}}})
	if got := p.a.inspect(); !reflect.DeepEqual(before.Depends, got.Depends) || before.Snapshot.WriteFrames != got.Snapshot.WriteFrames {
		t.Fatal("a different command reused the submitted ID")
	}
}

func TestNativeIntentSemanticReadback(t *testing.T) {
	p := startNativePair(t, false)
	intent := func(operation string, node map[string]any) {
		t.Helper()
		p.a.command("intent", 0, map[string]any{"operation_id": operation, "drawing_id": "semantic", "nodes": []map[string]any{node}})
	}
	verify := func(operation string) agentroom.Outcome {
		t.Helper()
		return decode[agentroom.Outcome](t, p.a.command("verify", 0, map[string]string{
			"operation_id": operation, "observer_socket": p.b.socket,
		}).Data)
	}
	intent("create-semantic", map[string]any{"id": "worker", "label": "Worker", "x": 40, "y": 160, "width": 160, "height": 64})
	created := p.apply("create-semantic")
	verify(created.Operation)
	key := created.IntentIDs["worker"]
	back := nativePair{a: p.b, b: p.a}
	back.preview("edit", "human-position", map[string]any{"kind": "move", "id": key, "dx": 30,
		"dependencies": map[string]string{key: p.b.inspect().Depends[key]}})
	back.apply("human-position")
	intent("label-and-old-x", map[string]any{"id": "worker", "x": 40, "label": "Updated"})
	sent := p.apply("label-and-old-x")
	observed := verify(sent.Operation)
	t.Logf("mixed intent preserved fields=%d, observed semantic_satisfied=%v", len(sent.Preserved), observed.SemanticSatisfied != nil && *observed.SemanticSatisfied)
	if observed.SemanticSatisfied == nil || *observed.SemanticSatisfied || len(sent.Preserved) != 1 {
		t.Fatal("observation of the label falsely satisfied the entire requested intent")
	}
	assertField(t, p.b.inspect(), key, "x", 70)
}

func operationJournalPath(p participant, operation string) string {
	return filepath.Join(p.socket+".operations", operation+".json")
}
