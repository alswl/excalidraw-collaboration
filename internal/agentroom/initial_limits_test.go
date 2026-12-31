package agentroom

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alswl/excalidraw-room-go/pkg/config"
	"github.com/alswl/excalidraw-room-go/pkg/server"

	"github.com/zishang520/socket.io/v3/pkg/types"
)

func TestNativePendingInitialBudgetKeepsRecentFrames(t *testing.T) {
	for _, test := range []struct {
		name        string
		count       int
		padding     int
		duplicate   bool
		wantPending int
	}{
		{"duplicate content", 2, 4 << 20, true, 1},
		{"byte budget", 3, 4 << 20, false, 1},
		{"frame budget", maxPendingSceneFrames + 1, 0, false, maxPendingSceneFrames},
	} {
		t.Run(test.name, func(t *testing.T) {
			r, send := pendingInitialFixture(t)
			var latest sceneFrame
			for i := range test.count {
				node := vectorElement("node", "a0", 3, 1, false)
				if !test.duplicate {
					node.set("candidate", i)
				}
				if test.padding != 0 {
					node.set("metadata", strings.Repeat("x", test.padding))
				}
				frame, size := send("SCENE_INIT", node)
				latest = frame
				err := r.acceptScene(frame, size)
				t.Logf("INIT %d: size=%d pending=%d retained_bytes=%d err=%v", i+1, size, len(r.pendingInitials), r.initialBytes, err)
				if err != nil {
					t.Fatalf("incomplete INIT closed admission: %v", err)
				}
				if r.ready || r.initial.Frame != "" || len(r.pendingInitials) > maxPendingSceneFrames || r.initialBytes > maxPendingSceneBytes {
					t.Fatal("incomplete INIT enabled writes or exceeded the retention budget")
				}
			}
			if len(r.pendingInitials) != test.wantPending {
				t.Fatalf("retained %d candidates, want %d", len(r.pendingInitials), test.wantPending)
			}
			last := r.pendingInitials[len(r.pendingInitials)-1]
			if last.receipt != latest.receipt {
				t.Fatal("the latest actual INIT was not retained")
			}
			update, size := send("SCENE_UPDATE", vectorElement("node", "a0", 5, 1, false), vectorElement("deleted", "a1", 7, 1, true))
			if err := r.acceptScene(update, size); err != nil {
				t.Fatal(err)
			}
			if !r.ready || r.initial.Frame != latest.receipt || r.initial.Scene != sceneRevision(latest.Payload.Elements) ||
				!r.initial.ReadAt.Equal(last.observedAt) {
				t.Fatal("a compatible update did not promote the newest actual INIT")
			}
			if len(r.pendingInitials) != 0 || r.initialBytes != 0 || len(r.buffered) != 0 || r.bufferSize != 0 {
				t.Fatal("admission left pending frames behind")
			}
		})
	}
}

func TestNativeOversizedInitialCandidateLeavesConnectionPending(t *testing.T) {
	for _, updateFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("update_first_%t", updateFirst), func(t *testing.T) {
			r, encode := pendingInitialFixture(t)
			retained := sceneRevision(r.wire)
			bigInitial := vectorElement("init-padding", "a2", 1, 1, false)
			bigInitial.set("metadata", strings.Repeat("i", 3<<20))
			bigUpdate := vectorElement("update-padding", "a3", 1, 1, false)
			bigUpdate.set("metadata", strings.Repeat("u", 3<<20))
			send := func(kind string, elements ...Element) sceneFrame {
				t.Helper()
				frame, size := encode(kind, elements...)
				err := r.acceptScene(frame, size)
				t.Logf("%s: size=%d state=%s warning=%s err=%v", kind, size, r.snapshot.State, r.snapshot.Warning, err)
				if err != nil {
					t.Fatalf("individual candidate closed admission: %v", err)
				}
				return frame
			}
			if updateFirst {
				send("SCENE_UPDATE", bigUpdate)
			}
			oversized := send("SCENE_INIT", bigInitial)
			if !updateFirst {
				send("SCENE_UPDATE", bigUpdate)
			}
			if r.ready || r.initial.Frame != "" || sceneRevision(r.wire) != retained ||
				len(r.pendingInitials) != 1 || r.pendingInitials[0].receipt != oversized.receipt ||
				r.initialBytes > maxPendingSceneBytes || len(r.buffered) != 1 || r.bufferSize > maxPendingSceneBytes {
				t.Fatal("an oversized projection published state or changed the pending frame budget")
			}
			send("SCENE_INIT", vectorElement("node", "a0", 4, 1, false))
			if r.ready {
				t.Fatal("missing tombstone enabled writes with a smaller candidate")
			}
			fresh := send("SCENE_INIT", vectorElement("node", "a0", 4, 1, false), vectorElement("deleted", "a1", 7, 1, true))
			if !r.ready || r.initial.Frame != fresh.receipt || r.initial.Frame == oversized.receipt ||
				byID(r.wire)["update-padding"] == nil || byID(r.wire)["init-padding"] != nil {
				t.Fatal("qualifying INIT did not reconcile independently of the oversized candidate")
			}
		})
	}
}

// Generate independent authenticated native frames with actual decoded byte counts.
func pendingInitialFixture(t *testing.T) (*replica, func(string, ...Element) (sceneFrame, int)) {
	t.Helper()
	r := &replica{snapshot: Snapshot{State: "awaiting_initial", Connection: "new"}, witnesses: make(map[string]witness)}
	if err := r.merge([]Element{vectorElement("node", "a0", 4, 1, false), vectorElement("deleted", "a1", 7, 1, true)}, nil); err != nil {
		t.Fatal(err)
	}
	invite, err := ParseInvite(NewInvite())
	if err != nil {
		t.Fatal(err)
	}
	return r, func(kind string, elements ...Element) (sceneFrame, int) {
		t.Helper()
		frame := sceneFrame{Type: kind}
		frame.Payload.Elements, frame.Payload.SocketID = elements, "fixture-peer"
		body, err := json.Marshal(frame)
		if err != nil {
			t.Fatal(err)
		}
		iv := make([]byte, invite.aead.NonceSize())
		rand.Read(iv)
		args := []any{types.NewBytesBuffer(invite.aead.Seal(nil, iv, body, nil)), types.NewBytesBuffer(iv)}
		opened, size, err := openFrame(invite.aead, args)
		if err != nil || size != len(body) {
			t.Fatalf("invalid fixture frame: size=%d expected=%d err=%v", size, len(body), err)
		}
		return opened, size
	}
}

func TestNativePendingInitialFallsBackAfterCandidateLimit(t *testing.T) {
	r, encode := pendingInitialFixture(t)
	send := func(kind string, elements ...Element) sceneFrame {
		t.Helper()
		frame, size := encode(kind, elements...)
		if err := r.acceptScene(frame, size); err != nil {
			t.Fatal(err)
		}
		return frame
	}
	small := send("SCENE_INIT", vectorElement("node", "a0", 4, 1, false))
	padding := vectorElement("init-padding", "a2", 1, 1, false)
	padding.set("metadata", strings.Repeat("i", 3<<20))
	send("SCENE_INIT", vectorElement("node", "a0", 4, 1, false), padding)
	if r.ready || len(r.pendingInitials) != 2 {
		t.Fatal("both initial candidates should wait for the tombstone")
	}
	update := vectorElement("update-padding", "a3", 1, 1, false)
	update.set("metadata", strings.Repeat("u", 3<<20))
	send("SCENE_UPDATE", update, vectorElement("deleted", "a1", 7, 1, true))
	if !r.ready || r.initial.Frame != small.receipt || byID(r.wire)["init-padding"] != nil {
		t.Fatal("the oversized newer candidate prevented the eligible earlier one")
	}
}

func TestNativePendingUpdateBudgetRemainsBounded(t *testing.T) {
	r, encode := pendingInitialFixture(t)
	padding := vectorElement("update-padding", "a2", 1, 1, false)
	padding.set("metadata", strings.Repeat("u", 4<<20))
	for i := range 2 {
		update, size := encode("SCENE_UPDATE", padding)
		err := r.acceptScene(update, size)
		if i == 0 && err != nil || i == 1 && Code(err) != "LIMIT_EXCEEDED" {
			t.Fatalf("update %d: %v", i+1, err)
		}
	}
	if r.ready || len(r.buffered) != 1 || r.bufferSize > maxPendingSceneBytes {
		t.Fatal("the UPDATE retention budget changed")
	}
}

func TestNativePendingInitialRecoversAfterOversizedProjection(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	relay := server.New(config.Config{CORSOrigin: "*", StaticDir: t.TempDir()})
	web := httptest.NewServer(relay.Handler)
	t.Cleanup(func() { _ = relay.Close(); web.Close() })
	invite, err := ParseInvite(NewInvite())
	if err != nil {
		t.Fatal(err)
	}
	node := vectorElement("node", "a0", 4, 1, false)
	deleted := vectorElement("deleted", "a1", 7, 1, true)
	setBounds(node, 10, 20, 100, 70)
	setBounds(deleted, 10, 20, 100, 70)
	session, err := StartSession(ctx, web.URL, invite, true, []Element{node, deleted})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	var status Snapshot
	wait := func(check func(*replica) bool) {
		t.Helper()
		for {
			var matched bool
			err := session.call(ctx, func(r *replica) error {
				status = r.snapshot
				matched = check(r)
				return nil
			})
			if err != nil || status.State == "disconnected" {
				t.Fatalf("room stopped: state=%s warning=%s err=%v", status.State, status.Warning, err)
			}
			if matched {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	wait(func(r *replica) bool { return r.ready && len(r.snapshot.Members) == 1 })
	previousConnection := status.Connection
	peer, err := startConnection(ctx, web.URL, invite.room)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.close()
	wait(func(r *replica) bool { return len(r.snapshot.Members) == 2 })
	peerID := string(peer.socket.Load().Id())
	if err := session.Reconnect(ctx); err != nil {
		t.Fatal(err)
	}
	wait(func(r *replica) bool {
		return r.snapshot.State == "awaiting_initial" && r.snapshot.Connection != previousConnection && len(r.snapshot.Members) == 2
	})
	connection := status.Connection
	send := func(kind string, elements ...Element) string {
		t.Helper()
		receipt, err := peer.broadcast(ctx, invite.aead, connection, kind, peerID, elements)
		if err != nil {
			t.Fatal(err)
		}
		return receipt
	}
	checkPending := func(warning string) {
		t.Helper()
		snapshot, err := session.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("state=%s warning=%s connection=%s writes=%d", snapshot.State, snapshot.Warning, snapshot.Connection, snapshot.WriteFrames)
		if snapshot.State != "awaiting_initial" || snapshot.Warning != warning || snapshot.Connection != connection ||
			snapshot.WriteFrames != 0 || snapshot.Tokens()["deleted"] != token(deleted) || snapshot.Tokens()["node"] != token(node) {
			t.Fatal("pending projection changed the retained scene or connection")
		}
		if _, err := session.Preview(ctx, Draft{}); Code(err) != "UNSYNCED" {
			t.Fatalf("preview while pending: %v", err)
		}
	}
	nextNode := vectorElement("node", "a0", 5, 1, false)
	setBounds(nextNode, 10, 20, 100, 70)
	nextNode.set("metadata", strings.Repeat("i", 3<<20))
	initial := send("SCENE_INIT", nextNode)
	var initialAt time.Time
	wait(func(r *replica) bool {
		if len(r.pendingInitials) != 1 {
			return false
		}
		initialAt = r.pendingInitials[0].observedAt
		return true
	})
	checkPending("STALE_INITIAL_SCENE")
	padding := vectorElement("update-padding", "a2", 1, 1, false)
	setBounds(padding, 110, 20, 100, 70)
	padding.set("metadata", strings.Repeat("u", 3<<20))
	send("SCENE_UPDATE", padding)
	wait(func(r *replica) bool { return r.snapshot.Warning == "LIMIT_EXCEEDED" })
	checkPending("LIMIT_EXCEEDED")
	final := vectorElement("update-padding", "a2", 2, 1, false)
	setBounds(final, 110, 20, 100, 70)
	send("SCENE_UPDATE", final, deleted)
	var finalReceipt InitialReceipt
	var observed witness
	var frames, pending, pendingBytes int
	wait(func(r *replica) bool {
		frames, pending = len(r.buffered), len(r.pendingInitials)
		pendingBytes = r.initialBytes + r.bufferSize
		finalReceipt, observed = r.initial, r.witnesses["update-padding"]
		return r.ready || frames == 2
	})
	snapshot, err := session.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("recovery: state=%s warning=%s connection=%s pending=%d buffered=%d writes=%d",
		status.State, status.Warning, status.Connection, pending, frames, status.WriteFrames)
	if snapshot.State != "ready" || status.Warning != "" || snapshot.Connection != connection || snapshot.Buffered != 2 ||
		finalReceipt.Frame != initial || !finalReceipt.ReadAt.Equal(initialAt) || finalReceipt.Target != connection ||
		finalReceipt.Scene != sceneRevision([]Element{nextNode}) || snapshot.WriteFrames != 0 || frames != 0 || pending != 0 || pendingBytes != 0 ||
		snapshot.Tokens()["node"] != token(nextNode) || snapshot.Tokens()["deleted"] != token(deleted) ||
		snapshot.Tokens()["update-padding"] != token(final) || observed.token != token(final) ||
		observed.sender != peerID || !observed.at.After(initialAt) {
		t.Fatal("the compatible, bounded projection did not admit the original INIT and preserve update attribution")
	}
	plan, err := session.Preview(ctx, Draft{Operation: "move-after-recovery", Depends: snapshot.Tokens(), Edits: []Edit{
		{ID: "update-padding", Set: Element{"x": json.RawMessage("120")}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := session.Commit(ctx, plan, func(Outcome) error { return nil })
	if err != nil || result.Code != "UNCONFIRMED" || result.Frames != 1 {
		t.Fatalf("commit after recovery: code=%s frames=%d err=%v", result.Code, result.Frames, err)
	}
	after, err := session.Snapshot(ctx)
	if err != nil || after.State != "ready" || after.WriteFrames != 1 ||
		field[float64](byID(after.Elements)["update-padding"], "x") != 120 || after.Tokens()["deleted"] != token(deleted) {
		t.Fatalf("read after recovery: state=%s writes=%d err=%v", after.State, after.WriteFrames, err)
	}
	t.Logf("normal commit after recovery: code=%s write_frames=%d, moved rectangle and tombstone visible", result.Code, result.Frames)
}

func TestNativePendingInitialKeepsCandidateUnderOversizedPressure(t *testing.T) {
	t.Run("in-limit INIT", func(t *testing.T) { testNativePendingInitialPriority(t, false) })
	t.Run("UPDATE shrinks INIT", func(t *testing.T) { testNativePendingInitialPriority(t, true) })
}

func testNativePendingInitialPriority(t *testing.T, shrinkBeforePressure bool) {
	t.Helper()
	r, encode := pendingInitialFixture(t)
	retained := sceneRevision(r.wire)
	node := vectorElement("node", "a0", 4, 1, false)
	deleted := vectorElement("deleted", "a1", 7, 1, true)
	padded := func(id, index string, version int64, size int) Element {
		e := vectorElement(id, index, version, 1, false)
		e.set("metadata", strings.Repeat("x", size))
		return e
	}
	x2 := padded("x", "a2", 2, 2<<20)
	x3 := padded("x", "a2", 3, 4<<20)
	y := padded("y", "a3", 1, 9<<19)
	send := func(label, kind string, elements ...Element) sceneFrame {
		t.Helper()
		frame, size := encode(kind, elements...)
		if err := r.acceptScene(frame, size); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		t.Logf("%s: bytes=%d state=%s warning=%s candidates=%d initial_bytes=%d updates=%d update_bytes=%d writes=%d",
			label, size, r.snapshot.State, r.snapshot.Warning, len(r.pendingInitials), r.initialBytes, len(r.buffered), r.bufferSize, r.snapshot.WriteFrames)
		if len(r.pendingInitials) > maxPendingSceneFrames || len(r.buffered) > maxPendingSceneFrames ||
			r.initialBytes > maxPendingSceneBytes || r.bufferSize > maxPendingSceneBytes {
			t.Fatal("pending frames exceeded the existing budgets")
		}
		return frame
	}
	checkPending := func(warning string) {
		t.Helper()
		if r.ready || r.snapshot.State != "awaiting_initial" || r.snapshot.Warning != warning ||
			r.initial.Frame != "" || sceneRevision(r.wire) != retained || r.snapshot.WriteFrames != 0 {
			t.Fatal("pending frames published an unqualified scene")
		}
	}
	send("buffered X v2", "SCENE_UPDATE", x2)
	if shrinkBeforePressure {
		send("buffered large rectangle", "SCENE_UPDATE", padded("other", "a4", 1, 2<<20))
	}
	a := send("INIT A, X v3", "SCENE_INIT", node, x3)
	if shrinkBeforePressure {
		checkPending("LIMIT_EXCEEDED")
		send("buffered smaller rectangle", "SCENE_UPDATE", vectorElement("other", "a4", 2, 1, false))
	}
	checkPending("STALE_INITIAL_SCENE")
	aAt := r.pendingInitials[0].observedAt
	send("INIT B, Y", "SCENE_INIT", node, y)
	checkPending("LIMIT_EXCEEDED")
	updates := len(r.buffered) + 1
	send("tombstone only", "SCENE_UPDATE", deleted)
	if !r.ready || r.snapshot.State != "ready" || r.initial.Frame != a.receipt || !r.initial.ReadAt.Equal(aAt) ||
		r.initial.Target != "new" || r.snapshot.Buffered != updates || r.snapshot.WriteFrames != 0 ||
		token(byID(r.wire)["x"]) != token(x3) || byID(r.wire)["y"] != nil || token(byID(r.wire)["deleted"]) != token(deleted) {
		t.Fatal("oversized INIT B displaced recoverable INIT A")
	}
	if len(r.pendingInitials) != 0 || r.initialBytes != 0 || len(r.buffered) != 0 || r.bufferSize != 0 {
		t.Fatal("admission left pending frames behind")
	}
	revision := sceneRevision(r.wire)
	send("late X v2 and old live tombstone revision", "SCENE_UPDATE", x2, vectorElement("deleted", "a1", 6, 1, false))
	if sceneRevision(r.wire) != revision {
		t.Fatal("late updates rolled back the recovered scene")
	}
}
