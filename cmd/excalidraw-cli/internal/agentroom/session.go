package agentroom

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"time"
)

type Snapshot struct {
	Connection       string    `json:"connection,omitempty"`
	State            string    `json:"state"`
	Source           string    `json:"source,omitempty"`
	Members          []string  `json:"members"`
	Elements         []Element `json:"elements"`
	Buffered         int       `json:"buffered_updates"`
	Revision         uint64    `json:"revision"`
	WriteFrames      uint64    `json:"write_frames"`
	Warning          string    `json:"warning,omitempty"`
	LastCompleteCopy bool      `json:"last_known_complete_copy"`
	UnverifiedImages []string  `json:"unverified_image_ids,omitempty"`
	Background       string    `json:"-"`
	HasCompleteScene bool      `json:"-"`
	verifiedFiles    map[string]string
	wireIndices      map[string]json.RawMessage
}

type witness struct {
	token  string
	sender string
	at     time.Time
}

type pendingInitial struct {
	sceneFrame
	size      int
	oversized bool
}

type replica struct {
	native *legacyConnection
	scene
	snapshot         Snapshot
	ready            bool
	create           bool
	localOnly        bool
	hasCompleteScene bool
	witnesses        map[string]witness
	pendingInitials  []pendingInitial
	initialBytes     int
	buffered         []sceneFrame
	bufferSize       int
	verifiedFiles    map[string]string
	initial          InitialReceipt
	handoffs         map[string]InitialReceipt
	connections      map[string]bool
}

type request struct {
	run  func(*replica) error
	done chan error
	ctx  context.Context
}

// Session owns one relay connection and serializes incoming frames and local
// commands. Reconnect starts with a fresh online replica.
type Session struct {
	ctx        context.Context
	cancel     context.CancelFunc
	endpoint   string
	storage    *HTTPStorage
	invite     Invite
	background string
	requests   chan request
	done       chan struct{}
}

func StartSession(ctx context.Context, endpoint string, invite Invite, create bool, seed []Element) (*Session, error) {
	return StartSessionWithStorage(ctx, endpoint, invite, create, SeedDrawing{Elements: seed}, nil)
}

func StartSessionWithStorage(ctx context.Context, endpoint string, invite Invite, create bool, source SeedDrawing, storage *HTTPStorage) (*Session, error) {
	seed := source.Elements
	if err := validateRelay(endpoint); err != nil {
		return nil, err
	}
	if seed == nil {
		seed = []Element{}
	}
	if err := validateElements(seed); err != nil {
		return nil, err
	}
	if !create && len(seed) != 0 {
		return nil, failure("INVALID_SCENE")
	}
	if create {
		if err := checkSeed(seed); err != nil {
			return nil, err
		}
	}
	seed, verified, err := uploadSeedFiles(ctx, invite, source, storage)
	if err != nil {
		return nil, err
	}
	if seed == nil {
		seed = []Element{}
	}
	if verified == nil {
		verified = make(map[string]string)
	}
	r := &replica{create: create, hasCompleteScene: create, witnesses: make(map[string]witness), verifiedFiles: verified,
		handoffs: make(map[string]InitialReceipt), connections: make(map[string]bool)}
	if err := r.merge(seed, nil); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	conn, err := startConnection(ctx, endpoint, invite.room)
	if err != nil {
		cancel()
		return nil, err
	}
	s := &Session{ctx: ctx, cancel: cancel, endpoint: endpoint, storage: storage, invite: invite,
		background: field[string](source.AppState, "viewBackgroundColor"), requests: make(chan request), done: make(chan struct{})}
	r.native = conn
	r.snapshot.State = "connecting"
	go s.run(r)
	return s, nil
}

func (s *Session) RoomTag() string { return roomTag(s.invite.room) }

func (s *Session) Close() { s.cancel(); <-s.done }

func (s *Session) run(r *replica) {
	defer close(s.done)
	defer func() { r.native.close() }()
	for {
		conn := r.native
		select {
		case <-s.ctx.Done():
			return
		case err := <-conn.failures:
			s.stop(r, err)
		case event := <-conn.incoming:
			s.handle(r, event)
		case req := <-s.requests:
			// Reconcile packets already received before preview, commit or readback.
		drain:
			for count := 0; count < cap(conn.incoming); count++ {
				select {
				case err := <-conn.failures:
					s.stop(r, err)
				case event := <-conn.incoming:
					s.handle(r, event)
				default:
					break drain
				}
			}
			if err := req.ctx.Err(); err != nil {
				req.done <- err
				continue
			}
			req.done <- req.run(r)
		}
	}
}

func (s *Session) call(ctx context.Context, action func(*replica) error) error {
	req := request{action, make(chan error, 1), ctx}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.done:
		return failure("DISCONNECTED")
	case s.requests <- req:
		// Wait for an accepted command to settle before returning its result.
		return <-req.done
	}
}

func (s *Session) stop(r *replica, err error) {
	if r.snapshot.State == "disconnected" {
		return
	}
	r.native.close()
	r.ready = false
	r.snapshot.State = "disconnected"
	r.snapshot.Warning = Code(err)
	r.snapshot.Members = nil
	r.snapshot.Buffered = 0
	r.clearPendingInitial()
	r.initial = InitialReceipt{}
	r.snapshot.Revision++
}

func (s *Session) handle(r *replica, event legacyEvent) {
	if r.snapshot.State == "disconnected" {
		return
	}
	if err := s.accept(r, event); err != nil {
		s.stop(r, err)
	}
}

func (s *Session) accept(r *replica, event legacyEvent) error {
	self := string(r.native.socket.Load().Id())
	r.snapshot.Connection = self
	if self != "" {
		r.connections[self] = true
	}
	switch event.name {
	case "first-in-room":
		if r.create {
			r.ready = true
			r.localOnly = true
			r.create = false
			r.snapshot.State = "ready"
			r.snapshot.Source = "explicit_new_room"
		} else if !r.ready {
			r.snapshot.State = "awaiting_initial"
		}
	case "room-user-change":
		members, err := parseRoster(event.args, self)
		if err != nil {
			return err
		}
		r.snapshot.Members = members
		if !r.ready {
			r.snapshot.State = "awaiting_initial"
		}
		// A populated room cannot be initialized by the create path.
		if r.create && len(members) > 1 {
			return failure("ROOM_ALREADY_EXISTS")
		}
	case "new-user":
		if !r.ready {
			break
		}
		if len(event.args) == 0 {
			return failure("MISSING_RECIPIENT")
		}
		recipient, ok := event.args[0].(string)
		if !ok || recipient == "" || recipient == self {
			return failure("INVALID_RECIPIENT")
		}
		// Handoff forwards the complete known scene and its file references.
		// Storage availability is checked separately by asset and export.
		at := time.Now().UTC()
		frame, err := r.native.broadcast(s.ctx, s.invite.aead, recipient, "SCENE_INIT", "", r.wire)
		if err != nil {
			return err
		}
		r.recordHandoff(InitialReceipt{Frame: frame, Scene: sceneRevision(r.wire), Source: self, Target: recipient, SentAt: at})
		r.localOnly = false
	case "client-broadcast-v2":
		return failure("UNSUPPORTED_SCENE_FORMAT")
	case "client-broadcast":
		frame, size, err := openFrame(s.invite.aead, event.args)
		if err != nil {
			return err
		}
		return r.acceptScene(frame, size)
	}
	r.snapshot.Revision++
	return nil
}

func (r *replica) acceptScene(frame sceneFrame, size int) error {
	switch frame.Type {
	case "SCENE_INIT":
		if r.create {
			return failure("ROOM_ALREADY_EXISTS")
		}
		if !r.ready {
			frame.observedAt = time.Now().UTC()
			oversized, err := r.considerInitial(frame)
			if err != nil {
				return err
			}
			if !r.ready {
				r.retainInitial(frame, size, oversized)
			}
		}
	case "SCENE_UPDATE":
		frame.observedAt = time.Now().UTC()
		if !r.ready {
			if len(r.buffered) >= maxPendingSceneFrames || r.bufferSize+size > maxPendingSceneBytes {
				return failure("LIMIT_EXCEEDED")
			}
			r.buffered = append(r.buffered, frame)
			r.bufferSize += size
			for i := len(r.pendingInitials) - 1; i >= 0; i-- {
				oversized, err := r.considerInitial(r.pendingInitials[i].sceneFrame)
				if err != nil {
					return err
				}
				if r.ready {
					break
				}
				r.pendingInitials[i].oversized = oversized
			}
		} else if err := mergeUpdate(&r.scene, r.witnesses, frame); err != nil {
			return err
		}
	case "JOIN_ANSWERED", "MOUSE_LOCATION", "IDLE_STATUS", "USER_VISIBLE_SCENE_BOUNDS":
		return nil
	default:
		return failure("UNSUPPORTED_SCENE_FORMAT")
	}
	r.snapshot.Revision++
	return nil
}

const (
	maxPendingSceneFrames = 32
	maxPendingSceneBytes  = 8 << 20
)

func (r *replica) considerInitial(frame sceneFrame) (oversized bool, err error) {
	err = r.reconcileInitial(frame)
	if Code(err) == "LIMIT_EXCEEDED" {
		// Keep the original frame within the pending budget. A later
		// revision can shrink the projection on this connection.
		r.snapshot.State = "awaiting_initial"
		r.snapshot.Warning = "LIMIT_EXCEEDED"
		return true, nil
	}
	return false, err
}

func (r *replica) retainInitial(frame sceneFrame, size int, oversized bool) {
	if size > maxPendingSceneBytes {
		return
	}
	duplicate := slices.IndexFunc(r.pendingInitials, func(pending pendingInitial) bool {
		return slices.EqualFunc(pending.Payload.Elements, frame.Payload.Elements, func(a, b Element) bool {
			return maps.EqualFunc(a, b, func(left, right json.RawMessage) bool { return bytes.Equal(left, right) })
		})
	})
	if oversized {
		// Check space alongside the in-limit candidates before evicting
		// anything. This frame may stay only by using spare capacity or
		// replacing another oversized candidate.
		frames, totalBytes := 1, size
		for i, pending := range r.pendingInitials {
			if !pending.oversized && i != duplicate {
				frames++
				totalBytes += pending.size
			}
		}
		if frames > maxPendingSceneFrames || totalBytes > maxPendingSceneBytes {
			return
		}
	}
	if duplicate >= 0 {
		// Keep the newest actual frame, including its own receipt and timestamp.
		r.dropInitial(duplicate)
	}
	for len(r.pendingInitials) >= maxPendingSceneFrames || r.initialBytes+size > maxPendingSceneBytes {
		oldestOversized := slices.IndexFunc(r.pendingInitials, func(p pendingInitial) bool { return p.oversized })
		r.dropInitial(max(0, oldestOversized))
	}
	r.pendingInitials = append(r.pendingInitials, pendingInitial{sceneFrame: frame, size: size, oversized: oversized})
	r.initialBytes += size
}

func (r *replica) dropInitial(index int) {
	r.initialBytes -= r.pendingInitials[index].size
	r.pendingInitials = slices.Delete(r.pendingInitials, index, index+1)
}

func (r *replica) reconcileInitial(frame sceneFrame) error {
	// Use one actual initial frame and the updates observed on this
	// connection. The retained scene is only the comparison baseline.
	wire, err := mergeSceneWire(nil, frame.Payload.Elements, nil)
	if err != nil {
		return err
	}
	witnesses := maps.Clone(r.witnesses)
	for _, buffered := range r.buffered {
		wire, err = mergeSceneWire(wire, buffered.Payload.Elements, nil)
		if err != nil {
			return err
		}
		recordUpdateWitnesses(wire, witnesses, buffered)
	}
	// Intermediate records are bounded by the pending frames. Check the
	// final wire size before publishing any scene or witness.
	next := scene{}
	if err := next.installWire(wire); err != nil {
		return err
	}
	if olderInitial(r.wire, wire) {
		r.snapshot.State = "awaiting_initial"
		r.snapshot.Warning = "STALE_INITIAL_SCENE"
		return nil
	}
	if frame.receipt != "" {
		r.initial = InitialReceipt{Frame: frame.receipt, Scene: sceneRevision(frame.Payload.Elements),
			Target: r.snapshot.Connection, ReadAt: frame.observedAt}
	}
	r.scene = next
	r.witnesses = witnesses
	r.snapshot.Buffered = len(r.buffered)
	r.clearPendingInitial()
	r.ready, r.localOnly, r.hasCompleteScene = true, false, true
	r.snapshot.Source, r.snapshot.State = "scene_init", "ready"
	r.snapshot.Warning = ""
	return nil
}

func (r *replica) clearPendingInitial() {
	r.pendingInitials, r.initialBytes = nil, 0
	r.buffered, r.bufferSize = nil, 0
}

func parseRoster(args []any, self string) ([]string, error) {
	if len(args) == 0 {
		return nil, failure("INVALID_ROSTER")
	}
	raw, ok := args[0].([]any)
	if !ok || len(raw) > 1024 {
		return nil, failure("INVALID_ROSTER")
	}
	members := make([]string, 0, len(raw))
	for _, entry := range raw {
		member, ok := entry.(string)
		if !ok || member == "" || slices.Contains(members, member) {
			return nil, failure("INVALID_ROSTER")
		}
		members = append(members, member)
	}
	if self == "" || !slices.Contains(members, self) {
		return nil, failure("INVALID_ROSTER")
	}
	return members, nil
}

func mergeUpdate(s *scene, witnesses map[string]witness, frame sceneFrame) error {
	if err := s.merge(frame.Payload.Elements, nil); err != nil {
		return err
	}
	recordUpdateWitnesses(s.wire, witnesses, frame)
	return nil
}

func recordUpdateWitnesses(wire []Element, witnesses map[string]witness, frame sceneFrame) {
	if frame.Payload.SocketID != "" {
		live := byID(wire)
		for _, e := range frame.Payload.Elements {
			received := token(e)
			if received == token(live[id(e)]) && witnesses[id(e)].token != received {
				witnesses[id(e)] = witness{received, frame.Payload.SocketID, frame.observedAt}
			}
		}
	}
}

func (s *Session) Reconnect(ctx context.Context) error {
	return s.call(ctx, func(r *replica) error {
		// Retain the last complete scene for local export while awaiting a peer.
		conn, err := startConnection(s.ctx, s.endpoint, s.invite.room)
		if err != nil {
			return err
		}
		r.native.close()
		r.native = conn
		r.ready, r.localOnly, r.create = false, false, false
		r.clearPendingInitial()
		r.initial = InitialReceipt{}
		// Keep witnesses for revisions that were still current. A stale
		// initial scene must not revive a superseded witness.
		r.retainCurrentWitnesses()
		r.snapshot = Snapshot{State: "connecting", Revision: r.snapshot.Revision + 1, WriteFrames: r.snapshot.WriteFrames}
		return nil
	})
}

func (r *replica) retainCurrentWitnesses() {
	current := byID(r.wire)
	for key, observed := range r.witnesses {
		if token(current[key]) != observed.token {
			delete(r.witnesses, key)
		}
	}
}

func (s *Session) Snapshot(ctx context.Context) (Snapshot, error) {
	var snapshot Snapshot
	err := s.call(ctx, func(r *replica) error {
		snapshot = r.snapshot
		snapshot.Background = s.background
		snapshot.HasCompleteScene = r.hasCompleteScene
		snapshot.Members = slices.Clone(r.snapshot.Members)
		snapshot.verifiedFiles = maps.Clone(r.verifiedFiles)
		snapshot.Elements = make([]Element, 0, len(r.elements))
		for i, e := range r.elements {
			if string(e["index"]) != string(r.wire[i]["index"]) {
				if snapshot.wireIndices == nil {
					snapshot.wireIndices = make(map[string]json.RawMessage)
				}
				snapshot.wireIndices[id(e)] = slices.Clone(r.wire[i]["index"])
			}
			clone := make(Element, len(e))
			for key, value := range e {
				clone[key] = json.RawMessage(slices.Clone(value))
			}
			snapshot.Elements = append(snapshot.Elements, clone)
			if field[string](e, "type") == "image" && !field[bool](e, "isDeleted") && r.verifiedFiles[field[string](e, "fileId")] == "" {
				snapshot.UnverifiedImages = append(snapshot.UnverifiedImages, id(e))
			}
		}
		// A complete peer is only established by a fresh leave check.
		snapshot.LastCompleteCopy = r.hasCompleteScene && len(r.elements) > 0
		if snapshot.LastCompleteCopy && snapshot.Warning == "" {
			snapshot.Warning = "Export before leaving if this is the last complete replica."
		}
		return nil
	})
	return snapshot, err
}
