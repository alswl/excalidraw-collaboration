package agentroom

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/alswl/excalidraw-room-go/pkg/config"
	"github.com/alswl/excalidraw-room-go/pkg/server"
)

func TestNativeCommitCountsOnlyQueuedUpdate(t *testing.T) {
	t.Run("before emit", func(t *testing.T) { testNativeCommitCountsOnlyQueuedUpdate(t, false) })
	t.Run("inside emit", func(t *testing.T) { testNativeCommitCountsOnlyQueuedUpdate(t, true) })
}

func testNativeCommitCountsOnlyQueuedUpdate(t *testing.T, closeOnEmit bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	relay := server.New(config.Config{CORSOrigin: "*", StaticDir: t.TempDir()})
	web := httptest.NewServer(relay.Handler)
	t.Cleanup(func() { _ = relay.Close(); web.Close() })
	invite, err := ParseInvite(NewInvite())
	if err != nil {
		t.Fatal(err)
	}
	shape := newDrawingElement("shape", "rectangle")
	setBounds(shape, 10, 20, 100, 70)
	shape.set("index", "a0")
	shape.set("version", 1)
	shape.set("versionNonce", 2)
	a, err := StartSession(ctx, web.URL, invite, true, []Element{shape})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	wait := func(stage string, s *Session, members int, requireReady bool) Snapshot {
		t.Helper()
		var last Snapshot
		for {
			snapshot, err := s.Snapshot(ctx)
			if err != nil {
				t.Fatalf("%s: %v (last state=%s, source=%s, members=%d, warning=%s)",
					stage, err, last.State, last.Source, len(last.Members), last.Warning)
			}
			last = snapshot
			if len(snapshot.Members) == members && (snapshot.State == "ready" || !requireReady && snapshot.State == "awaiting_initial") {
				return snapshot
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	wait("creator alone", a, 1, true)
	releaseInitial := holdCommitFixtureHandoff(t, ctx, a)
	defer releaseInitial()
	b, err := StartSession(ctx, web.URL, invite, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	// A rapid handoff can share the stock relay's WebSocket send batch
	// with the joiner's roster. Wait for the roster before sending INIT
	// so this fixture can exercise the later disconnect in Commit.
	wait("joiner roster", b, 2, false)
	releaseInitial()
	before := wait("creator before commit", a, 2, true)
	joined := wait("joiner initial scene", b, 2, true)
	baseline := before.Tokens()
	if joined.Source != "scene_init" || baseline["shape"] == "" || joined.Tokens()["shape"] != baseline["shape"] ||
		joined.Connection == before.Connection || !slices.Contains(before.Members, joined.Connection) ||
		!slices.Contains(joined.Members, before.Connection) {
		t.Fatal("joiner did not receive the creator's full initial scene")
	}
	t.Logf("pre-emit: creator=%s/%d joiner=%s/%d source=%s, seed revision matched",
		before.State, len(before.Members), joined.State, len(joined.Members), joined.Source)
	p, err := a.Preview(ctx, Draft{Operation: "disconnect-before-emit", Depends: baseline, Edits: []Edit{
		{ID: "shape", Set: Element{"x": json.RawMessage("30")}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	var connection *legacyConnection
	if err := a.call(ctx, func(r *replica) error {
		connection = r.native
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	interrupted := false
	if closeOnEmit {
		connection.socket.Load().OnAnyOutgoing(func(...any) {
			interrupted = true
			connection.close()
		})
	}
	var reserved Outcome
	result, err := a.Commit(ctx, p, func(outcome Outcome) error {
		reserved = outcome
		if !closeOnEmit {
			connection.close()
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	local, err := a.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("emit started=%t reserved=%d returned=%d session=%d code=%s", interrupted, reserved.Frames, result.Frames, local.WriteFrames, result.Code)
	if interrupted != closeOnEmit || reserved.Frames != 0 || result.Frames != 0 || local.WriteFrames != 0 || result.Code != "UNCONFIRMED" ||
		reserved.Operation != p.Operation || !reserved.QueuePending || local.State != "disconnected" || local.Tokens()["shape"] != baseline["shape"] {
		t.Fatal("disconnect did not leave the reserved write unconfirmed with zero frames and the original revision")
	}
}

func holdCommitFixtureHandoff(t *testing.T, ctx context.Context, creator *Session) func() {
	t.Helper()
	release := make(chan struct{})
	err := creator.call(ctx, func(r *replica) error {
		r.native.socket.Load().OnAnyOutgoing(func(args ...any) {
			if len(args) != 0 && args[0] == "server-broadcast" {
				select {
				case <-release:
				case <-ctx.Done():
				}
			}
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return sync.OnceFunc(func() { close(release) })
}
