package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/alswl/excalidraw-collaboration/cmd/excalidraw-cli/internal/agentroom"
)

func (s *service) leave(ctx context.Context, allowLast bool) response {
	if !s.departing.CompareAndSwap(false, true) {
		return response{Code: "LEAVE_IN_PROGRESS"}
	}
	allowed := false
	defer func() {
		if !allowed {
			s.departing.Store(false)
		}
	}()
	if !s.mu.TryLock() {
		return response{Code: "SESSION_BUSY", Message: "Wait for the pending drawing command before leaving."}
	}
	defer s.mu.Unlock()

	status, err := s.session.Snapshot(ctx)
	if err != nil {
		return responseError(err)
	}
	// Mark this replica as departing before asking for fresh evidence. A
	// peer must refuse proof while it is evaluating or completing its own
	// departure, even if it previously sent a full native update.
	allowed = allowLast || len(status.Elements) == 0 || s.hasLocalCompletePeer(ctx)
	if !allowed {
		return response{Code: "LAST_COMPLETE_COPY", Message: "Export before leaving. Use --allow-last-copy to accept possible loss."}
	}
	s.leaveApproved = true
	return response{Code: "OK"}
}

func (s *service) hasLocalCompletePeer(ctx context.Context) bool {
	scene, err := s.session.CompleteScene(ctx)
	if err != nil || scene.Connection == "" || len(scene.Members) < 2 {
		return false
	}
	dir := filepath.Dir(s.socket)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	input, err := json.Marshal(scene)
	if err != nil {
		return false
	}
	probeCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	for _, entry := range entries {
		if probeCtx.Err() != nil {
			return false
		}
		if entry.Type()&os.ModeSocket == 0 || entry.Name() == filepath.Base(s.socket) {
			continue
		}
		peer := readCompletePeer(probeCtx, filepath.Join(dir, entry.Name()), input)
		if peer.Room != scene.Room || peer.Digest != scene.Digest || peer.Connection == scene.Connection ||
			!slices.Contains(scene.Members, peer.Connection) {
			continue
		}
		fresh, err := s.session.CompleteScene(ctx)
		return err == nil && fresh.Connection == scene.Connection && fresh.Digest == scene.Digest &&
			slices.Contains(fresh.Members, peer.Connection)
	}
	return false
}

func readCompletePeer(ctx context.Context, path string, input json.RawMessage) agentroom.CompleteScene {
	short, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	wire, err := exchangeLocal(short, path, request{Command: "complete-scene-proof", Input: input})
	if err != nil {
		return agentroom.CompleteScene{}
	}
	var reply struct {
		Code string                  `json:"code"`
		Data agentroom.CompleteScene `json:"data"`
	}
	if json.Unmarshal(wire, &reply) != nil || reply.Code != "OK" {
		return agentroom.CompleteScene{}
	}
	return reply.Data
}

func (s *service) completeSceneProof(ctx context.Context, raw json.RawMessage) response {
	var other agentroom.CompleteScene
	if exactJSON(raw, &other) != nil || s.departing.Load() || other.Room != s.session.RoomTag() {
		return response{Code: "UNCONFIRMED"}
	}
	scene, err := s.session.CompleteScene(ctx)
	if err != nil || s.departing.Load() || scene.Connection == "" || scene.Connection == other.Connection ||
		scene.Digest != other.Digest || !slices.Contains(scene.Members, other.Connection) {
		return response{Code: "UNCONFIRMED"}
	}
	return response{Code: "OK", Data: scene}
}
