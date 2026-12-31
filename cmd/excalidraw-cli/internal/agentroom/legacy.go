package agentroom

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/zishang520/socket.io/clients/engine/v3"
	socket "github.com/zishang520/socket.io/clients/socket/v3"
	socketparser "github.com/zishang520/socket.io/parsers/socket/v3/parser"
	"github.com/zishang520/socket.io/v3/pkg/types"
)

const maxElements = 10000

type Element map[string]json.RawMessage

func field[T any](e Element, key string) (value T) {
	if json.Unmarshal(e[key], &value) != nil {
		var zero T
		return zero
	}
	return value
}

func (e Element) set(key string, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	e[key] = data
}

func id(e Element) string { return field[string](e, "id") }
func ids(elements []Element) []string {
	result := make([]string, 0, len(elements))
	for _, e := range elements {
		result = append(result, id(e))
	}
	return result
}

var roomPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type Invite struct {
	room string
	aead cipher.AEAD
}

func ParseInvite(input string) (Invite, error) {
	link, err := url.Parse(strings.TrimSpace(input))
	if err != nil || link.User != nil || link.Opaque != "" ||
		(link.Scheme == "" && (link.Path != "" || link.Host != "" || link.RawQuery != "")) ||
		(link.Scheme != "" && ((link.Scheme != "http" && link.Scheme != "https") || link.Hostname() == "")) {
		return Invite{}, failure("INVALID_INVITE")
	}
	fragment, ok := strings.CutPrefix(link.Fragment, "room=")
	room, encoded, keyFound := strings.Cut(fragment, ",")
	if !ok || !keyFound || !roomPattern.MatchString(room) {
		return Invite{}, failure("INVALID_INVITE")
	}
	key, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	defer clear(key)
	if err != nil || len(key) != 16 {
		return Invite{}, failure("INVALID_INVITE")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return Invite{}, failure("INVALID_INVITE")
	}
	aead, err := cipher.NewGCM(block)
	return Invite{room, aead}, err
}

func NewInvite() string {
	room := make([]byte, 10)
	key := make([]byte, 16)
	rand.Read(room)
	rand.Read(key)
	defer clear(key)
	return "#room=" + hex.EncodeToString(room) + "," + base64.RawURLEncoding.EncodeToString(key)
}

type sceneFrame struct {
	Type    string `json:"type"`
	Payload struct {
		Elements []Element       `json:"elements"`
		SocketID string          `json:"socketId,omitempty"`
		Patches  json.RawMessage `json:"patches,omitempty"`
	} `json:"payload"`
	receipt    string
	observedAt time.Time
}

func openFrame(aead cipher.AEAD, args []any) (sceneFrame, int, error) {
	var frame sceneFrame
	if len(args) != 2 {
		return frame, 0, failure("INVALID_FRAME")
	}
	data, dataOK := args[0].(*types.BytesBuffer)
	iv, ivOK := args[1].(*types.BytesBuffer)
	if !dataOK || !ivOK || iv.Len() != aead.NonceSize() || data.Len() > legacyFrameLimit {
		return frame, 0, failure("INVALID_FRAME")
	}
	decoded, err := aead.Open(nil, iv.Bytes(), data.Bytes(), nil)
	if err != nil {
		return frame, 0, failure("KEY_REJECTED")
	}
	if json.Unmarshal(decoded, &frame) != nil || frame.Type == "" {
		return frame, 0, failure("INVALID_FRAME")
	}
	if frame.Type == "SCENE_INIT" || frame.Type == "SCENE_UPDATE" {
		if len(frame.Payload.Patches) != 0 {
			return frame, 0, failure("UNSUPPORTED_SCENE_FORMAT")
		}
		if err := validateElements(frame.Payload.Elements); err != nil {
			return frame, 0, err
		}
		if frame.Type == "SCENE_INIT" {
			frame.receipt = frameReceipt(iv.Bytes(), data.Bytes())
		}
	}
	return frame, len(decoded), nil
}

func validateElements(elements []Element) error {
	if elements == nil {
		return failure("INVALID_SCENE")
	}
	if len(elements) > maxElements {
		return failure("LIMIT_EXCEEDED")
	}
	seen := make(map[string]bool, len(elements))
	for _, e := range elements {
		version := field[*int64](e, "version")
		nonce := field[*int64](e, "versionNonce")
		if id(e) == "" || seen[id(e)] || version == nil || *version < 0 || *version >= 1<<53 ||
			nonce == nil || *nonce < 0 || *nonce >= 1<<53 || field[*bool](e, "isDeleted") == nil {
			return failure("INVALID_SCENE")
		}
		seen[id(e)] = true
	}
	return nil
}

type scene struct {
	elements []Element
	wire     []Element
}

func (s *scene) merge(incoming []Element, editing map[string]bool) error {
	next, err := mergeSceneWire(s.wire, incoming, editing)
	if err != nil {
		return err
	}
	return s.installWire(next)
}

func mergeSceneWire(current, incoming []Element, editing map[string]bool) ([]Element, error) {
	local := make(map[string]Element, len(current))
	for _, e := range current {
		local[id(e)] = e
	}
	next := make([]Element, 0, len(current)+len(incoming))
	for _, e := range incoming {
		key := id(e)
		if current := local[key]; current != nil && (editing[key] || !newer(current, e)) {
			e = current
		}
		next = append(next, e)
		delete(local, key)
	}
	for _, e := range current {
		if local[id(e)] != nil {
			next = append(next, e)
		}
	}
	if len(next) > maxElements {
		return nil, failure("LIMIT_EXCEEDED")
	}
	sortScene(next)
	return next, nil
}

func (s *scene) installWire(next []Element) error {
	size, err := json.Marshal(next)
	if err != nil || len(size) > legacyFrameLimit-1024 {
		return failure("LIMIT_EXCEEDED")
	}
	s.wire = next
	s.elements = repairDuplicateIndices(next)
	return nil
}

func newer(current, incoming Element) bool {
	oldVersion, version := field[int64](current, "version"), field[int64](incoming, "version")
	if version != oldVersion {
		return version > oldVersion
	}
	return field[int64](incoming, "versionNonce") < field[int64](current, "versionNonce")
}

func sortScene(elements []Element) {
	// Elements missing indices stay in their array positions. Such scenes
	// are available for inspection and fail write preflight.
	for start := 0; start < len(elements); {
		if field[string](elements[start], "index") == "" {
			start++
			continue
		}
		end := start + 1
		for end < len(elements) && field[string](elements[end], "index") != "" {
			end++
		}
		slices.SortFunc(elements[start:end], func(a, b Element) int {
			if order := strings.Compare(field[string](a, "index"), field[string](b, "index")); order != 0 {
				return order
			}
			return strings.Compare(id(a), id(b))
		})
		start = end
	}
}

type reference struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

func repairedBindings(elements []Element) []Element {
	// Keep a separate read view. Never publish inferred repairs.
	result := slices.Clone(elements)
	live := make(map[string]Element, len(elements))
	reverse := make(map[string][]reference)
	for _, e := range elements {
		if !field[bool](e, "isDeleted") {
			live[id(e)] = e
		}
	}
	for _, e := range elements {
		if live[id(e)] == nil {
			continue
		}
		switch field[string](e, "type") {
		case "text":
			if parent := field[string](e, "containerId"); live[parent] != nil {
				reverse[parent] = append(reverse[parent], reference{id(e), "text"})
			}
		case "arrow":
			var previous string
			for _, key := range []string{"startBinding", "endBinding"} {
				target := field[struct {
					ElementID string `json:"elementId"`
				}](e, key).ElementID
				if target != previous && live[target] != nil {
					reverse[target] = append(reverse[target], reference{id(e), "arrow"})
				}
				previous = target
			}
		}
	}
	for i, e := range result {
		if live[id(e)] == nil {
			continue
		}
		refs := reverse[id(e)]
		if sameReferences(refs, field[[]reference](e, "boundElements")) {
			continue
		}
		result[i] = maps.Clone(e)
		result[i].set("boundElements", refs)
	}
	return result
}

func sameReferences(a, b []reference) bool {
	if len(a) != len(b) {
		return false
	}
	counts := make(map[reference]int, len(a))
	for _, ref := range a {
		counts[ref]++
	}
	for _, ref := range b {
		if counts[ref] == 0 {
			return false
		}
		counts[ref]--
	}
	return true
}

type legacyEvent struct {
	name string
	args []any
}
type legacyConnection struct {
	socket   atomic.Pointer[socket.Socket]
	ctx      context.Context
	done     chan struct{}
	cancel   context.CancelFunc
	incoming chan legacyEvent
	failures chan error
}

func validateRelay(endpoint string) error {
	u, err := url.Parse(endpoint)
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") ||
		u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return failure("INVALID_RELAY")
	}
	return nil
}

func startConnection(parent context.Context, endpoint, room string) (*legacyConnection, error) {
	if err := validateRelay(endpoint); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	c := &legacyConnection{ctx: ctx, cancel: cancel, done: make(chan struct{}),
		incoming: make(chan legacyEvent, 16), failures: make(chan error, 1)}
	go c.connect(endpoint, room)
	return c, nil
}

const (
	legacyAdmissionTimeout = 10 * time.Second
	legacyAdmissionRetry   = 750 * time.Millisecond
)

func (c *legacyConnection) report(code string) {
	select {
	case c.failures <- failure(code):
	default:
	}
}

func (c *legacyConnection) connect(endpoint, room string) {
	defer close(c.done)
	admission, cancel := context.WithTimeout(c.ctx, legacyAdmissionTimeout)
	defer cancel()
	// Retry a silent namespace handshake once on a fresh connection. Some
	// relays send Engine.IO OPEN before attaching the Socket.IO client.
	if c.connectAttempt(admission, endpoint, room, true) {
		c.connectAttempt(admission, endpoint, room, false)
	}
}

func (c *legacyConnection) connectAttempt(admission context.Context, endpoint, room string, retry bool) bool {
	ctx, cancel := context.WithCancel(c.ctx)
	defer cancel()
	start, engineOpen, namespace := make(chan struct{}), make(chan struct{}), make(chan struct{})
	initRoom := make(chan struct{}, 1)
	onEvent := func(name string, args []any) {
		if name == "init-room" {
			select {
			case initRoom <- struct{}{}:
			default:
			}
			return
		}
		if c.socket.Load() == nil {
			return
		}
		select {
		case c.incoming <- legacyEvent{name, args}:
		case <-ctx.Done():
		}
	}
	report := func(code string) {
		if ctx.Err() == nil {
			c.report(code)
		}
	}
	opts := socket.DefaultOptions()
	opts.SetAutoConnect(false)
	opts.SetReconnection(false)
	opts.SetUpgrade(false)
	opts.SetTimeout(legacyAdmissionTimeout)
	opts.SetTransports(types.NewSet[engine.TransportCtor](&legacyWebSocketBuilder{ctx: ctx, start: start, report: report}))
	opts.SetParser(legacyOrderedParser{Parser: socketparser.NewParser(), event: onEvent})
	manager := socket.NewManager(endpoint, opts)
	client := manager.Socket("/", opts)
	defer func() {
		cancel()
		client.Disconnect()
	}()
	_ = client.Once("connect", func(...any) { close(namespace) })
	_ = client.On("connect_error", func(...any) { report("DISCONNECTED") })
	_ = client.On("disconnect", func(...any) { report("DISCONNECTED") })
	client.Connect()
	_ = manager.Engine().Once("open", func(...any) { close(engineOpen) })
	close(start)
	select {
	case <-engineOpen:
	case <-admission.Done():
		report("DISCONNECTED")
		return false
	}

	handshake := admission
	if retry {
		var stop context.CancelFunc
		handshake, stop = context.WithTimeout(admission, legacyAdmissionRetry)
		defer stop()
	}
	if !awaitLegacyRoom(handshake, namespace, initRoom) {
		if retry && admission.Err() == nil {
			return true
		}
		report("DISCONNECTED")
		return false
	}

	if ctx.Err() != nil || !client.Connected() {
		report("DISCONNECTED")
		return false
	}
	c.socket.Store(client)
	if client.Emit("join-room", room) != nil {
		report("DISCONNECTED")
		return false
	}
	<-c.ctx.Done()
	return false
}

func awaitLegacyRoom(ctx context.Context, namespace, initRoom <-chan struct{}) bool {
	select {
	case <-namespace:
	case <-ctx.Done():
		return false
	}
	select {
	case <-initRoom:
		return ctx.Err() == nil
	case <-ctx.Done():
		return false
	}
}

func (c *legacyConnection) close() {
	c.cancel()
	<-c.done
}

func (c *legacyConnection) broadcast(ctx context.Context, aead cipher.AEAD, recipient, kind, sender string, elements []Element) (string, error) {
	frame := sceneFrame{Type: kind}
	frame.Payload.Elements = elements
	frame.Payload.SocketID = sender
	data, err := json.Marshal(frame)
	if err != nil || len(data)+aead.Overhead() > legacyFrameLimit {
		return "", failure("LIMIT_EXCEEDED")
	}
	iv := make([]byte, aead.NonceSize())
	rand.Read(iv)
	client := c.socket.Load()
	if c.ctx.Err() != nil || client == nil || !client.Connected() {
		return "", failure("DISCONNECTED")
	}
	transport, ok := client.Io().Engine().Transport().(*legacyWebSocket)
	if !ok || transport.ctx.Err() != nil {
		return "", failure("DISCONNECTED")
	}
	sealed := aead.Seal(nil, iv, data, nil)
	var receipt string
	if kind == "SCENE_INIT" {
		receipt = frameReceipt(iv, sealed)
	}
	sent := &legacyBroadcast{iv: iv, written: make(chan struct{})}
	transport.broadcast.Store(sent)
	defer transport.broadcast.CompareAndSwap(sent, nil)
	if err := client.Emit("server-broadcast", recipient, types.NewBytesBuffer(sealed), types.NewBytesBuffer(iv)); err != nil {
		return "", failure("DISCONNECTED")
	}
	timeout := time.NewTimer(legacyWriteTimeout)
	defer timeout.Stop()
	select {
	case <-sent.written:
		return receipt, nil
	case <-transport.ctx.Done():
	case <-ctx.Done():
	case <-timeout.C:
	}
	// On cancellation, close the transport and let any in-flight write
	// settle before deciding whether the complete frame was sent.
	transport.cancel()
	transport.write.Lock()
	defer transport.write.Unlock()
	select {
	case <-sent.written:
		return receipt, nil
	default:
		return "", failure("DISCONNECTED")
	}
}

func frameReceipt(iv, sealed []byte) string {
	hash := sha256.New()
	_, _ = hash.Write(iv)
	_, _ = hash.Write(sealed)
	return hex.EncodeToString(hash.Sum(nil))
}

type failure string

func (f failure) Error() string { return string(f) }
func Code(err error) string {
	var protocolError failure
	if errors.As(err, &protocolError) {
		return protocolError.Error()
	}
	return "LOCAL_ERROR"
}
