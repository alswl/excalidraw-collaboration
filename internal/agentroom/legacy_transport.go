package agentroom

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/zishang520/socket.io/clients/engine/v3"
	"github.com/zishang520/socket.io/parsers/engine/v3/packet"
	engineparser "github.com/zishang520/socket.io/parsers/engine/v3/parser"
	socketparser "github.com/zishang520/socket.io/parsers/socket/v3/parser"
	"github.com/zishang520/socket.io/v3/pkg/types"
)

const (
	legacyFrameLimit   = 5 << 20
	legacyWatchWindow  = time.Minute
	legacyWatchBytes   = 64 << 20
	legacyWatchFrames  = 4096
	legacyWriteTimeout = 5 * time.Second
)

// The stock Engine.IO WebSocket transport reads complete messages before any
// size check. Keep its socket and wire parser, and bound the WebSocket read at
// the connection. All deadlines are scoped to this observation.
type legacyWebSocketBuilder struct {
	ctx    context.Context
	start  <-chan struct{}
	report func(string)
}

func (legacyWebSocketBuilder) Name() string { return "websocket" }

func (b legacyWebSocketBuilder) New(s engine.Socket, opts engine.SocketOptionsInterface) engine.Transport {
	ctx, cancel := context.WithCancel(b.ctx)
	t := &legacyWebSocket{Transport: engine.NewTransport(s, opts), ctx: ctx, cancel: cancel, start: b.start, report: b.report}
	t.Prototype(t)
	return t
}

type legacyWebSocket struct {
	engine.Transport
	ctx       context.Context
	cancel    context.CancelFunc
	start     <-chan struct{}
	report    func(string)
	conn      atomic.Pointer[websocket.Conn]
	write     sync.Mutex
	broadcast atomic.Pointer[legacyBroadcast]
}

type legacyBroadcast struct {
	iv      []byte
	written chan struct{}
}

func (*legacyWebSocket) Name() string { return "websocket" }

func (t *legacyWebSocket) DoOpen() {
	go func() {
		defer t.cancel()
		// Engine.IO starts the transport during construction. Wait for
		// Socket.IO Connect to install its open and error listeners before
		// a fast relay can deliver the handshake.
		select {
		case <-t.start:
		case <-t.ctx.Done():
			return
		}
		scheme := "ws"
		if t.Opts().Secure() {
			scheme = "wss"
		}
		dialer := websocket.Dialer{Proxy: http.ProxyFromEnvironment}
		conn, response, err := dialer.DialContext(t.ctx, t.CreateUri(scheme, t.Query()).String(), nil)
		if err != nil {
			if response != nil {
				_ = response.Body.Close()
			}
			t.failed(err)
			return
		}
		stop := context.AfterFunc(t.ctx, func() { _ = conn.Close() })
		defer stop()
		defer func() { _ = conn.Close() }()
		t.conn.Store(conn)
		if t.ctx.Err() != nil {
			return
		}
		deadline, _ := t.ctx.Deadline()
		if err := conn.SetReadDeadline(deadline); err != nil {
			t.failed(err)
			return
		}
		conn.SetReadLimit(legacyFrameLimit)
		t.OnOpen()
		frameLimit, byteLimit := legacyWatchFrames, legacyWatchBytes
		window := time.Now().Add(legacyWatchWindow)
		frames, total := 0, 0
		for {
			kind, data, err := conn.ReadMessage()
			if err != nil {
				t.failed(err)
				return
			}
			if !time.Now().Before(window) {
				window = time.Now().Add(legacyWatchWindow)
				frames, total = 0, 0
			}
			frames++
			total += len(data)
			if frames > frameLimit || total > byteLimit {
				break
			}
			buffer := types.NewBytesBuffer(data)
			if kind == websocket.TextMessage {
				buffer = types.NewStringBuffer(data)
			}
			decoded, err := engineparser.Parserv4().DecodePacket(buffer)
			if err != nil || decoded == nil {
				t.report("INVALID_INPUT")
				return
			}
			t.OnPacket(decoded)
		}
		t.report("LIMIT_EXCEEDED")
	}()
}

func (t *legacyWebSocket) failed(err error) {
	if errors.Is(err, websocket.ErrReadLimit) {
		t.report("LIMIT_EXCEEDED")
		return
	}
	if t.ctx.Err() == nil {
		t.report("DISCONNECTED")
	}
}

func (t *legacyWebSocket) Write(packets []*packet.Packet) {
	t.SetWritable(false)
	go func() {
		if err := t.writePackets(packets); err != nil {
			if t.ctx.Err() == nil {
				t.report("DISCONNECTED")
			} else {
				t.failed(err)
			}
			t.cancel()
			return
		}
		t.SetWritable(true)
		t.Emit("drain")
	}()
}

func (t *legacyWebSocket) writePackets(packets []*packet.Packet) error {
	t.write.Lock()
	defer t.write.Unlock()
	if err := t.ctx.Err(); err != nil {
		return err
	}
	conn := t.conn.Load()
	if conn == nil {
		return net.ErrClosed
	}
	deadline, _ := t.ctx.Deadline()
	if deadline.IsZero() {
		deadline = time.Now().Add(legacyWriteTimeout)
	}
	if err := conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	for _, p := range packets {
		data, err := engineparser.Parserv4().EncodePacket(p, true)
		if err != nil {
			return err
		}
		kind := websocket.BinaryMessage
		if _, ok := data.(*types.StringBuffer); ok {
			kind = websocket.TextMessage
		}
		if err := conn.WriteMessage(kind, data.Bytes()); err != nil {
			return err
		}
		// The IV is the last binary attachment of the Socket.IO event.
		// Reaching this write distinguishes a full send from Emit's buffer.
		if sent := t.broadcast.Load(); sent != nil && kind == websocket.BinaryMessage && bytes.Equal(data.Bytes(), sent.iv) {
			t.broadcast.Store(nil)
			close(sent.written)
		}
	}
	return nil
}

func (t *legacyWebSocket) DoClose() {
	t.cancel()
	if conn := t.conn.Load(); conn != nil {
		_ = conn.Close()
	}
}

// Socket.IO dispatches decoded packets on separate goroutines. Tap the
// declared decoder before dispatch so INIT and UPDATE are observed in wire
// order. The existing client still handles namespace and room admission.
type legacyOrderedParser struct {
	socketparser.Parser
	event func(string, []any)
}

func (p legacyOrderedParser) NewDecoder() socketparser.Decoder {
	wire := p.Parser.NewDecoder()
	d := &legacyOrderedDecoder{EventEmitter: types.NewEventEmitter(), wire: wire}
	_ = wire.On("decoded", func(args ...any) {
		packet := args[0].(*socketparser.Packet)
		if data, ok := packet.Data.([]any); packet.Nsp == "/" && ok && len(data) != 0 &&
			(packet.Type == socketparser.EVENT || packet.Type == socketparser.BINARY_EVENT) {
			if name, ok := data[0].(string); ok && (name == "init-room" || name == "client-broadcast" || name == "client-broadcast-v2" || name == "first-in-room" || name == "room-user-change" || name == "new-user") {
				p.event(name, data[1:])
				return
			}
		}
		d.Emit("decoded", args...)
	})
	return d
}

type legacyOrderedDecoder struct {
	types.EventEmitter
	wire socketparser.Decoder
}

func (d *legacyOrderedDecoder) Add(data any) error { return d.wire.Add(data) }
func (d *legacyOrderedDecoder) Destroy()           { d.wire.Destroy() }
