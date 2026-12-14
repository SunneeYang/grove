package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"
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
	return r.conn.writeFrameWithOptions(Frame{
		Type:    FrameStream,
		ID:      r.ID,
		Kind:    kind,
		Payload: raw,
	}, true)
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

// Option configures a Conn before its loops start.
type Option func(*Conn)

// DefaultWriteStallTimeout bounds how long a frame write may go without progress.
const DefaultWriteStallTimeout = 15 * time.Second

// WithWriteStallTimeout sets the idle write stall timeout per frame (with a 4x overall frame cap),
// independent of caller deadlines.
func WithWriteStallTimeout(timeout time.Duration) Option {
	return func(c *Conn) {
		if timeout > 0 {
			c.writeStallTimeout = timeout
		}
	}
}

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
	ctx      context.Context
	writing  bool // guarded by Conn.mu, true once the writer takes the request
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

type frameWrite struct {
	body       []byte
	compressed bool
	requestID  uint64
	done       chan struct{}
}

type readTracker struct {
	r                io.Reader
	lastReadUnixNano *atomic.Int64
}

func (rt *readTracker) Read(p []byte) (int, error) {
	n, err := rt.r.Read(p)
	if n > 0 {
		rt.lastReadUnixNano.Store(time.Now().UnixNano())
	}
	return n, err
}

func allowMethodCompression(method string) bool {
	return method != MethodSessionHello && method != MethodAskPassPrompt
}

// Conn multiplexes bidirectional RPC calls, streams, cancellations, and events over rwc.
type Conn struct {
	rwc               io.ReadWriteCloser
	reader            io.Reader
	writes            chan frameWrite
	writerDone        chan struct{}
	writeStallTimeout time.Duration
	deflate           atomic.Bool
	lastReadUnixNano  atomic.Int64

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
		rwc:               rwc,
		writes:            make(chan frameWrite, 64),
		writerDone:        make(chan struct{}),
		writeStallTimeout: DefaultWriteStallTimeout,
		ctx:               ctx,
		cancel:            cancel,
		mux:               NewMux(),
		pending:           make(map[uint64]*pendingCall),
		incoming:          make(map[uint64]context.CancelFunc),
		eventCh:           make(chan struct{}, 1),
		eventDone:         make(chan struct{}),
		done:              make(chan struct{}),
	}
	c.lastReadUnixNano.Store(time.Now().UnixNano())
	c.reader = &readTracker{r: rwc, lastReadUnixNano: &c.lastReadUnixNano}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	go c.writeLoop()
	go c.eventLoop()
	go c.readLoop()
	return c
}

// SetDeflate enables or disables deflate compression for eligible outgoing frames.
func (c *Conn) SetDeflate(enabled bool) {
	c.deflate.Store(enabled)
}

// DeflateEnabled reports whether deflate compression is enabled for outgoing frames.
func (c *Conn) DeflateEnabled() bool {
	return c.deflate.Load()
}

// LastReadAt returns the timestamp of the most recent inbound read activity on this connection.
func (c *Conn) LastReadAt() time.Time {
	return time.Unix(0, c.lastReadUnixNano.Load())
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
// ActiveCall reports the method name and call context of an in-flight outbound RPC call.
func (c *Conn) ActiveCall(id uint64) (string, context.Context, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	call, ok := c.pending[id]
	if !ok || !call.writing {
		return "", nil, false
	}
	return call.method, call.ctx, true
}

func (c *Conn) ActiveCallMethod(id uint64) (string, bool) {
	method, _, ok := c.ActiveCall(id)
	return method, ok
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
	allowCompress := allowMethodCompression(method)
	body, compressed, err := encodeFrame(Frame{Type: FrameRequest, ID: id, Method: method, Params: rawParams}, allowCompress && c.deflate.Load())
	if err != nil {
		return err
	}
	call := &pendingCall{
		ctx:      ctx,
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

	select {
	case c.writes <- frameWrite{body: body, compressed: compressed, requestID: id}:
	case <-c.ctx.Done():
		return ErrConnClosed
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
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
			cancel := c.pending[id] != nil && call.writing
			delete(c.pending, id)
			c.mu.Unlock()
			if cancel {
				// Use the same FIFO, but never wait behind a stalled peer to cancel.
				body, _, _ := encodeFrame(Frame{Type: FrameCancel, ID: id}, false)
				select {
				case c.writes <- frameWrite{body: body}:
				default:
				}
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
	return c.writeFrameWithOptions(Frame{
		Type:    FrameEvent,
		Topic:   topic,
		Payload: raw,
	}, true)
}

// Done is closed once the connection loops and handlers have exited.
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

func (c *Conn) writeFrameWithOptions(frame Frame, allowCompress bool) error {
	body, compressed, err := encodeFrame(frame, allowCompress && c.deflate.Load())
	if err != nil {
		return err
	}
	done := make(chan struct{})
	select {
	case c.writes <- frameWrite{body: body, compressed: compressed, done: done}:
	case <-c.ctx.Done():
		return ErrConnClosed
	}
	select {
	case <-done:
		return nil
	case <-c.ctx.Done():
		return ErrConnClosed
	}
}

func (c *Conn) writeLoop() {
	defer close(c.writerDone)
	for {
		var w frameWrite
		select {
		case <-c.ctx.Done():
			return
		case w = <-c.writes:
		}
		if c.ctx.Err() != nil {
			return
		}
		if w.requestID != 0 {
			c.mu.Lock()
			call := c.pending[w.requestID]
			if call == nil || call.ctx.Err() != nil {
				c.mu.Unlock()
				continue
			}
			call.writing = true
			c.mu.Unlock()
		}

		// Once a frame starts, only connection shutdown may interrupt it.
		var (
			timerMu      sync.Mutex
			done         bool
			stalled      bool
			idleDeadline = time.Now().Add(c.writeStallTimeout)
			maxDuration  = 4 * c.writeStallTimeout
			idleTimer    *time.Timer
			capTimer     *time.Timer
		)
		timerMu.Lock()
		idleTimer = time.AfterFunc(c.writeStallTimeout, func() {
			timerMu.Lock()
			if done || time.Now().Before(idleDeadline) {
				timerMu.Unlock()
				return
			}
			stalled = true
			done = true
			capTimer.Stop()
			timerMu.Unlock()
			_ = c.shutdown(fmt.Errorf("rpc write stalled for %s", c.writeStallTimeout))
		})
		capTimer = time.AfterFunc(maxDuration, func() {
			timerMu.Lock()
			if done {
				timerMu.Unlock()
				return
			}
			stalled = true
			done = true
			idleTimer.Stop()
			timerMu.Unlock()
			_ = c.shutdown(fmt.Errorf("rpc write stalled for %s (max frame duration)", maxDuration))
		})
		timerMu.Unlock()

		onProgress := func() {
			timerMu.Lock()
			if !done {
				idleDeadline = time.Now().Add(c.writeStallTimeout)
				idleTimer.Reset(c.writeStallTimeout)
			}
			timerMu.Unlock()
		}
		err := writeFrameBodyWithProgress(c.rwc, w.body, w.compressed, onProgress)

		timerMu.Lock()
		wasStalled := stalled
		done = true
		idleTimer.Stop()
		capTimer.Stop()
		timerMu.Unlock()
		if wasStalled {
			return
		}
		if err != nil {
			_ = c.shutdown(err)
			return
		}
		if w.done != nil {
			close(w.done)
		}
	}
}

func (c *Conn) readLoop() {
	defer func() {
		c.handlersWG.Wait()
		<-c.eventDone
		<-c.writerDone
		close(c.done)
	}()

	for {
		frame, err := ReadFrame(c.reader)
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

		allowCompress := allowMethodCompression(frame.Method)
		handler, ok := c.mux.lookup(frame.Method)
		if !ok {
			_ = c.writeFrameWithOptions(Frame{
				Type:  FrameResponse,
				ID:    frame.ID,
				Error: EncodeError(fmt.Errorf("%w: %s", ErrMethodNotFound, frame.Method)),
			}, allowCompress)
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
			_ = c.writeFrameWithOptions(Frame{
				Type:  FrameResponse,
				ID:    frame.ID,
				Error: EncodeError(err),
			}, allowCompress)
			return
		}

		raw, err := marshalOptional(res)
		if err != nil {
			_ = c.writeFrameWithOptions(Frame{
				Type:  FrameResponse,
				ID:    frame.ID,
				Error: EncodeError(fmt.Errorf("marshal rpc response: %w", err)),
			}, allowCompress)
			return
		}
		if err := c.writeFrameWithOptions(Frame{
			Type:   FrameResponse,
			ID:     frame.ID,
			Result: raw,
		}, allowCompress); err != nil && errors.Is(err, ErrFrameTooLarge) {
			_ = c.writeFrameWithOptions(Frame{
				Type:  FrameResponse,
				ID:    frame.ID,
				Error: EncodeError(err),
			}, allowCompress)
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
