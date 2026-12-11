package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
)

// Handler processes an incoming RPC request and returns a JSON-marshalable result or an error.
type Handler func(ctx context.Context, req *Request) (any, error)

// StreamHandler receives intermediate stream frames for an active CallStream request.
type StreamHandler func(kind string, payload json.RawMessage)

// EventHandler receives server-pushed event frames.
type EventHandler func(topic string, payload json.RawMessage)

type requestIDCtxKey struct{}

// RequestIDFromContext returns the incoming RPC request ID attached to ctx, if any.
func RequestIDFromContext(ctx context.Context) (uint64, bool) {
	if ctx == nil {
		return 0, false
	}
	id, ok := ctx.Value(requestIDCtxKey{}).(uint64)
	return id, ok
}

// Request represents an incoming RPC call being handled on a Conn.
type Request struct {
	ID     uint64
	Method string
	Params json.RawMessage
	conn   *Conn
}

// EmitStream sends a stream frame bound to this active request before the final response.
func (r *Request) EmitStream(kind string, payload any) error {
	if r == nil || r.conn == nil {
		return ErrConnClosed
	}
	raw, err := marshalOptional(payload)
	if err != nil {
		return fmt.Errorf("marshal stream payload: %w", err)
	}
	return r.conn.writeFrame(Frame{
		Type:    FrameStream,
		ID:      r.ID,
		Kind:    kind,
		Payload: raw,
	})
}

// Mux routes incoming RPC method calls to registered handlers.
type Mux struct {
	mu       sync.RWMutex
	handlers map[string]Handler
}

func NewMux() *Mux {
	return &Mux{handlers: make(map[string]Handler)}
}

func (m *Mux) Handle(method string, h Handler) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if h == nil {
		delete(m.handlers, method)
		return
	}
	m.handlers[method] = h
}

func (m *Mux) lookup(method string) (Handler, bool) {
	if m == nil {
		return nil, false
	}
	m.mu.RLock()
	h, ok := m.handlers[method]
	m.mu.RUnlock()
	return h, ok
}

// Option configures a Conn before its read loop starts.
type Option func(*Conn)

// WithMux attaches a shared method router to the connection.
func WithMux(mux *Mux) Option {
	return func(c *Conn) {
		if mux != nil {
			c.mux = mux
		}
	}
}

// WithEventHandler registers a handler for incoming event frames.
func WithEventHandler(h EventHandler) Option {
	return func(c *Conn) {
		c.eventHandler = h
	}
}

type streamItem struct {
	kind    string
	payload json.RawMessage
}

type callResult struct {
	raw json.RawMessage
	err error
}

type pendingCall struct {
	method   string
	hasHook  bool
	done     chan callResult
	streamMu sync.Mutex
	streams  []streamItem
	streamCh chan struct{}
}

func (p *pendingCall) pushStream(kind string, payload json.RawMessage) {
	if !p.hasHook {
		return
	}
	p.streamMu.Lock()
	p.streams = append(p.streams, streamItem{kind: kind, payload: payload})
	p.streamMu.Unlock()
	select {
	case p.streamCh <- struct{}{}:
	default:
	}
}

func (p *pendingCall) drainStreams(fn StreamHandler) {
	p.streamMu.Lock()
	items := p.streams
	p.streams = nil
	p.streamMu.Unlock()
	for _, item := range items {
		fn(item.kind, item.payload)
	}
}

type eventItem struct {
	topic   string
	payload json.RawMessage
}

// Conn multiplexes bidirectional RPC calls, streams, cancellations, and events over rwc.
type Conn struct {
	rwc     io.ReadWriteCloser
	writeMu sync.Mutex

	ctx    context.Context
	cancel context.CancelFunc

	mux *Mux

	mu           sync.Mutex
	closed       bool
	closeErr     error
	pending      map[uint64]*pendingCall
	incoming     map[uint64]context.CancelFunc
	eventHandler EventHandler

	eventMu    sync.Mutex
	events     []eventItem
	eventCh    chan struct{}
	eventDone  chan struct{}
	nextID     atomic.Uint64
	done       chan struct{}
	closeOnce  sync.Once
	handlersWG sync.WaitGroup
}

// NewConn wraps rwc in a multiplexed RPC connection and starts reading frames immediately.
func NewConn(rwc io.ReadWriteCloser, opts ...Option) *Conn {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Conn{
		rwc:       rwc,
		ctx:       ctx,
		cancel:    cancel,
		mux:       NewMux(),
		pending:   make(map[uint64]*pendingCall),
		incoming:  make(map[uint64]context.CancelFunc),
		eventCh:   make(chan struct{}, 1),
		eventDone: make(chan struct{}),
		done:      make(chan struct{}),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	go c.eventLoop()
	go c.readLoop()
	return c
}

// Handle registers a handler for incoming requests on this connection's mux.
func (c *Conn) Handle(method string, h Handler) {
	c.mux.Handle(method, h)
}

// OnEvent registers or replaces the incoming event handler.
func (c *Conn) OnEvent(h EventHandler) {
	c.mu.Lock()
	c.eventHandler = h
	c.mu.Unlock()
}

// ActiveCallMethod reports the method name for an in-flight outgoing request ID.
// Callers use this to verify causal binding for reverse callbacks such as askpass.Prompt.
func (c *Conn) ActiveCallMethod(id uint64) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	call, ok := c.pending[id]
	if !ok {
		return "", false
	}
	return call.method, true
}

// Call invokes method on the remote peer and decodes the response into result (if non-nil).
func (c *Conn) Call(ctx context.Context, method string, params, result any) error {
	return c.CallStream(ctx, method, params, result, nil)
}

// CallStream invokes method on the remote peer, delivering any intermediate stream frames
// to onStream in order before returning the final response.
func (c *Conn) CallStream(ctx context.Context, method string, params, result any, onStream StreamHandler) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	rawParams, err := marshalOptional(params)
	if err != nil {
		return fmt.Errorf("marshal rpc params: %w", err)
	}

	id := c.nextID.Add(1)
	call := &pendingCall{
		method:   method,
		hasHook:  onStream != nil,
		done:     make(chan callResult, 1),
		streamCh: make(chan struct{}, 1),
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrConnClosed
	}
	c.pending[id] = call
	c.mu.Unlock()

	if err := c.writeFrame(Frame{
		Type:   FrameRequest,
		ID:     id,
		Method: method,
		Params: rawParams,
	}); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}

	var res callResult
	for {
		select {
		case <-call.streamCh:
			if onStream != nil {
				call.drainStreams(onStream)
			}
		case res = <-call.done:
			if onStream != nil {
				call.drainStreams(onStream)
			}
			goto finished
		case <-ctx.Done():
			c.mu.Lock()
			delete(c.pending, id)
			closed := c.closed
			c.mu.Unlock()
			if !closed {
				_ = c.writeFrame(Frame{Type: FrameCancel, ID: id})
			}
			return ctx.Err()
		}
	}

finished:
	if res.err != nil {
		return res.err
	}
	if result != nil && len(res.raw) > 0 && string(res.raw) != "null" {
		if err := json.Unmarshal(res.raw, result); err != nil {
			return fmt.Errorf("unmarshal rpc result for %s: %w", method, err)
		}
	}
	return nil
}

// Notify sends a one-way event frame to the remote peer.
func (c *Conn) Notify(topic string, payload any) error {
	raw, err := marshalOptional(payload)
	if err != nil {
		return fmt.Errorf("marshal event payload: %w", err)
	}
	return c.writeFrame(Frame{
		Type:    FrameEvent,
		Topic:   topic,
		Payload: raw,
	})
}

// Done is closed once the connection read loop and event loop have exited.
func (c *Conn) Done() <-chan struct{} {
	return c.done
}

// Err returns the terminal error that closed the connection, if any.
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeErr
}

// Close closes the underlying transport, cancels active incoming handlers, and fails pending calls.
func (c *Conn) Close() error {
	err := c.shutdown(ErrConnClosed)
	<-c.done
	return err
}

func (c *Conn) shutdown(cause error) error {
	var closeErr error
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		if c.closeErr == nil {
			c.closeErr = cause
		}
		pending := c.pending
		c.pending = make(map[uint64]*pendingCall)
		incoming := c.incoming
		c.incoming = make(map[uint64]context.CancelFunc)
		c.mu.Unlock()

		c.cancel()
		for _, cancelFn := range incoming {
			cancelFn()
		}
		for _, call := range pending {
			call.done <- callResult{err: ErrConnClosed}
		}
		closeErr = c.rwc.Close()
	})
	return closeErr
}

func (c *Conn) writeFrame(frame Frame) error {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return ErrConnClosed
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return WriteFrame(c.rwc, frame)
}

func (c *Conn) readLoop() {
	defer func() {
		c.handlersWG.Wait()
		<-c.eventDone
		close(c.done)
	}()

	for {
		frame, err := ReadFrame(c.rwc)
		if err != nil {
			_ = c.shutdown(err)
			return
		}
		switch frame.Type {
		case FrameRequest:
			c.dispatchRequest(frame)
		case FrameResponse:
			c.dispatchResponse(frame)
		case FrameStream:
			c.dispatchStream(frame)
		case FrameCancel:
			c.dispatchCancel(frame)
		case FrameEvent:
			c.dispatchEvent(frame)
		}
	}
}

func (c *Conn) dispatchRequest(frame Frame) {
	reqCtx, cancel := context.WithCancel(context.WithValue(c.ctx, requestIDCtxKey{}, frame.ID))
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		cancel()
		return
	}
	c.incoming[frame.ID] = cancel
	c.mu.Unlock()

	c.handlersWG.Add(1)
	go func() {
		defer c.handlersWG.Done()
		defer func() {
			cancel()
			c.mu.Lock()
			delete(c.incoming, frame.ID)
			c.mu.Unlock()
		}()

		handler, ok := c.mux.lookup(frame.Method)
		if !ok {
			_ = c.writeFrame(Frame{
				Type:  FrameResponse,
				ID:    frame.ID,
				Error: EncodeError(fmt.Errorf("%w: %s", ErrMethodNotFound, frame.Method)),
			})
			return
		}

		req := &Request{
			ID:     frame.ID,
			Method: frame.Method,
			Params: frame.Params,
			conn:   c,
		}
		res, err := handler(reqCtx, req)
		if err != nil {
			_ = c.writeFrame(Frame{
				Type:  FrameResponse,
				ID:    frame.ID,
				Error: EncodeError(err),
			})
			return
		}

		raw, err := marshalOptional(res)
		if err != nil {
			_ = c.writeFrame(Frame{
				Type:  FrameResponse,
				ID:    frame.ID,
				Error: EncodeError(fmt.Errorf("marshal rpc response: %w", err)),
			})
			return
		}
		if err := c.writeFrame(Frame{
			Type:   FrameResponse,
			ID:     frame.ID,
			Result: raw,
		}); err != nil && errors.Is(err, ErrFrameTooLarge) {
			_ = c.writeFrame(Frame{
				Type:  FrameResponse,
				ID:    frame.ID,
				Error: EncodeError(err),
			})
		}
	}()
}

func (c *Conn) dispatchResponse(frame Frame) {
	c.mu.Lock()
	call, ok := c.pending[frame.ID]
	if ok {
		delete(c.pending, frame.ID)
	}
	c.mu.Unlock()
	if !ok {
		return
	}
	if frame.Error != nil {
		call.done <- callResult{err: DecodeError(frame.Error)}
		return
	}
	call.done <- callResult{raw: frame.Result}
}

func (c *Conn) dispatchStream(frame Frame) {
	c.mu.Lock()
	call, ok := c.pending[frame.ID]
	c.mu.Unlock()
	if !ok {
		return
	}
	call.pushStream(frame.Kind, frame.Payload)
}

func (c *Conn) dispatchCancel(frame Frame) {
	c.mu.Lock()
	cancel, ok := c.incoming[frame.ID]
	c.mu.Unlock()
	if ok {
		cancel()
	}
}

func (c *Conn) dispatchEvent(frame Frame) {
	c.eventMu.Lock()
	c.events = append(c.events, eventItem{topic: frame.Topic, payload: frame.Payload})
	c.eventMu.Unlock()
	select {
	case c.eventCh <- struct{}{}:
	default:
	}
}

func (c *Conn) eventLoop() {
	defer close(c.eventDone)
	for {
		select {
		case <-c.eventCh:
			c.drainEvents()
		case <-c.ctx.Done():
			c.drainEvents()
			return
		}
	}
}

func (c *Conn) drainEvents() {
	c.eventMu.Lock()
	items := c.events
	c.events = nil
	c.eventMu.Unlock()

	for _, item := range items {
		c.mu.Lock()
		h := c.eventHandler
		c.mu.Unlock()
		if h != nil {
			h(item.topic, item.payload)
		}
	}
}

func marshalOptional(v any) (json.RawMessage, error) {
	if v == nil {
		return nil, nil
	}
	if raw, ok := v.(json.RawMessage); ok {
		return raw, nil
	}
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(data), nil
}
