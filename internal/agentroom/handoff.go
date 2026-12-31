package agentroom

import (
	"context"
	"slices"
	"time"
)

const initialReceiptLifetime = 2 * time.Minute

// CompleteScene describes a ready replica for same-host leave checks.
type CompleteScene struct {
	Room       string   `json:"room_tag"`
	Connection string   `json:"connection"`
	Digest     string   `json:"scene_digest"`
	Members    []string `json:"-"`
}

func (s *Session) CompleteScene(ctx context.Context) (CompleteScene, error) {
	var result CompleteScene
	err := s.call(ctx, func(r *replica) error {
		if r.ready && r.snapshot.Connection != "" && slices.Contains(r.snapshot.Members, r.snapshot.Connection) {
			result = CompleteScene{s.RoomTag(), r.snapshot.Connection, sceneRevision(r.wire), slices.Clone(r.snapshot.Members)}
		}
		return nil
	})
	return result, err
}

// InitialReceipt carries only local evidence about an existing native frame.
// Its fields are never transmitted through the room.
type InitialReceipt struct {
	Frame  string    `json:"frame,omitempty"`
	Scene  string    `json:"scene_digest"`
	Source string    `json:"source_connection,omitempty"`
	Target string    `json:"target_connection"`
	SentAt time.Time `json:"sent_at"`
	ReadAt time.Time `json:"read_at"`
}

func (r *replica) recordHandoff(receipt InitialReceipt) {
	var oldest InitialReceipt
	for key, record := range r.handoffs {
		if receipt.SentAt.Sub(record.SentAt) >= initialReceiptLifetime {
			delete(r.handoffs, key)
			continue
		}
		if oldest.Frame == "" || record.SentAt.Before(oldest.SentAt) {
			oldest = record
		}
	}
	if len(r.handoffs) >= 128 {
		delete(r.handoffs, oldest.Frame)
	}
	r.handoffs[receipt.Frame] = receipt
}

func olderInitial(previous, initial []Element) bool {
	if len(previous) == 0 {
		return false
	}
	current := byID(initial)
	for _, old := range previous {
		next := current[id(old)]
		if next == nil || newer(next, old) || !newer(old, next) && token(old) != token(next) {
			return true
		}
	}
	return false
}

func (s *Session) ReceivedInitial(ctx context.Context) (InitialReceipt, error) {
	var result InitialReceipt
	err := s.call(ctx, func(r *replica) error {
		if r.ready && r.initial.Frame != "" && r.initial.Target == r.snapshot.Connection &&
			recentReceipt(r.initial.ReadAt) && r.initial.Scene == sceneRevision(r.wire) {
			result = r.initial
		}
		return nil
	})
	return result, err
}

func (s *Session) SentInitial(ctx context.Context, receiving InitialReceipt, sender string) (InitialReceipt, error) {
	var result InitialReceipt
	err := s.call(ctx, func(r *replica) error {
		receipt := r.handoffs[receiving.Frame]
		if !r.ready || sender == "" || r.connections[sender] ||
			receipt.Source != r.snapshot.Connection || receipt.Source == receiving.Target ||
			!receipt.matchesRead(receiving) {
			return nil
		}
		receipt.ReadAt = receiving.ReadAt
		result = receipt
		return nil
	})
	return result, err
}

func recentReceipt(at time.Time) bool {
	age := time.Since(at)
	return age >= 0 && age < initialReceiptLifetime
}

func (h InitialReceipt) matchesRead(read InitialReceipt) bool {
	return h.Frame != "" && h.Frame == read.Frame && h.Scene == read.Scene &&
		h.Target != "" && h.Target == read.Target && recentReceipt(h.SentAt) &&
		recentReceipt(read.ReadAt) && !h.SentAt.After(read.ReadAt)
}

func (h InitialReceipt) proves(r *replica, sent Outcome) bool {
	if h.Source == "" || h.Source == sent.Sender || h.Source == r.snapshot.Connection ||
		r.connections[sent.Sender] || !h.matchesRead(r.initial) ||
		!h.ReadAt.Equal(r.initial.ReadAt) || h.Target != r.snapshot.Connection || h.Scene != sceneRevision(r.wire) {
		return false
	}
	if sent.SubmittedAt != nil && h.SentAt.Before(*sent.SubmittedAt) {
		return false
	}
	for _, effect := range sent.Effects {
		updated := field[int64](effect.Fields, "updated")
		if updated <= 0 || h.SentAt.Before(time.UnixMilli(updated)) {
			return false
		}
	}
	return true
}
