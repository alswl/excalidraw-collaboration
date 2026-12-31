package agentroom

import (
	"testing"
	"time"
)

func TestNativeInitialReceiptChecks(t *testing.T) {
	now := time.Now().UTC()
	element := vectorElement("a", "a0", 1, 0, false)
	elements := []Element{element}
	read := InitialReceipt{Frame: "accepted-packet", Scene: sceneRevision(elements), Target: "receiver", ReadAt: now.Add(-time.Second)}
	emitted := read
	emitted.Source, emitted.SentAt = "source", now.Add(-2*time.Second)
	fields := make(Element)
	fields.set("updated", now.Add(-3*time.Second).UnixMilli())
	write := Outcome{Sender: "sender", Effects: []Effect{{ID: "a", Fields: fields}}}
	r := replica{scene: scene{wire: elements}, initial: read, snapshot: Snapshot{Connection: "receiver"}}
	if !emitted.proves(&r, write) {
		t.Fatal("fresh independent initial receipt was rejected")
	}
	cases := map[string]func(*InitialReceipt){
		"wrong frame":  func(p *InitialReceipt) { p.Frame = "other-packet" },
		"wrong digest": func(p *InitialReceipt) { p.Scene = "other-scene" },
		"wrong target": func(p *InitialReceipt) { p.Target = "other-connection" },
		"sender":       func(p *InitialReceipt) { p.Source = write.Sender },
		"unbound read": func(p *InitialReceipt) { p.ReadAt = p.ReadAt.Add(time.Millisecond) },
		"expired":      func(p *InitialReceipt) { p.SentAt = now.Add(-3 * time.Minute) },
		"pre-write":    func(p *InitialReceipt) { p.SentAt = now.Add(-4 * time.Second) },
		"post-read":    func(p *InitialReceipt) { p.SentAt = now },
	}
	for label, change := range cases {
		t.Run(label, func(t *testing.T) {
			proof := emitted
			change(&proof)
			if proof.proves(&r, write) {
				t.Fatal("unqualified initial receipt proved the write")
			}
		})
	}
	changed := []Element{vectorElement("a", "a0", 2, 1, false)}
	if !olderInitial(changed, elements) || olderInitial(elements, changed) {
		t.Fatal("initial age did not respect the retained native version")
	}
}
