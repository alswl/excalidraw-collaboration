package agentroom

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alswl/excalidraw-room-go/pkg/config"
	"github.com/alswl/excalidraw-room-go/pkg/server"
	"github.com/gorilla/websocket"
)

func TestNativeRapidRoomAdmission(t *testing.T) {
	relay := server.New(config.Config{CORSOrigin: "*", StaticDir: t.TempDir()})
	web := httptest.NewServer(relay.Handler)
	t.Cleanup(func() { _ = relay.Close(); web.Close() })
	for worker := range 8 {
		t.Run(fmt.Sprint(worker), func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			for attempt := range 32 {
				c, err := startConnection(ctx, web.URL, fmt.Sprintf("synthetic-%d-%d", worker, attempt))
				if err != nil {
					t.Fatal(err)
				}
				select {
				case event := <-c.incoming:
					if event.name != "first-in-room" && event.name != "room-user-change" {
						err = fmt.Errorf("unexpected event %q", event.name)
					}
				case err = <-c.failures:
				case <-time.After(2 * time.Second):
					err = context.DeadlineExceeded
				}
				connected := c.socket.Load() != nil
				c.close()
				if err != nil {
					t.Fatalf("attempt %d, room join sent=%t: %v", attempt, connected, err)
				}
			}
		})
	}
}

func TestNativeRetriesSilentNamespaceBeforeJoining(t *testing.T) {
	var connections atomic.Int32
	firstEnded := make(chan error, 1)
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempt := connections.Add(1)
		wire, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = wire.Close() }()
		open := fmt.Sprintf(`0{"sid":"synthetic-%d","upgrades":[],"pingInterval":25000,"pingTimeout":20000,"maxPayload":5242880}`, attempt)
		if err := wire.WriteMessage(websocket.TextMessage, []byte(open)); err != nil {
			t.Error(err)
			return
		}
		_, packet, err := wire.ReadMessage()
		if err != nil || string(packet) != "40{}" {
			t.Errorf("namespace request %q: %v", packet, err)
			return
		}
		if attempt == 1 {
			// Leave the transport open and withhold the namespace response.
			_, packet, err = wire.ReadMessage()
			if err == nil {
				err = fmt.Errorf("unexpected packet on the abandoned connection: %q", packet)
			} else {
				err = nil
			}
			firstEnded <- err
			return
		}

		for _, reply := range []string{`40{"sid":"joined"}`, `42["init-room"]`} {
			if err := wire.WriteMessage(websocket.TextMessage, []byte(reply)); err != nil {
				t.Error(err)
				return
			}
		}
		_, packet, err = wire.ReadMessage()
		if err != nil || string(packet) != `42["join-room","synthetic-silent-namespace"]` {
			t.Errorf("room join request %q: %v", packet, err)
			return
		}
		if err := wire.WriteMessage(websocket.TextMessage, []byte(`42["first-in-room"]`)); err != nil {
			t.Error(err)
			return
		}
		// Retain the successful transport until the client closes it.
		_, _, _ = wire.ReadMessage()
	}))
	t.Cleanup(web.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c, err := startConnection(ctx, web.URL, "synthetic-silent-namespace")
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	select {
	case event := <-c.incoming:
		if event.name != "first-in-room" {
			t.Fatalf("unexpected event %q", event.name)
		}
	case err := <-c.failures:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case err := <-firstEnded:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if total := connections.Load(); total != 2 {
		t.Fatalf("transport count = %d, want 2", total)
	}
}
