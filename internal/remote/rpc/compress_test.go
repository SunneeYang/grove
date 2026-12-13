package rpc

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// wireRecorder taps raw writes on an io.ReadWriteCloser to inspect frame headers on the wire.
type wireRecorder struct {
	io.ReadWriteCloser
	mu      sync.Mutex
	written bytes.Buffer
}

func (w *wireRecorder) Write(p []byte) (int, error) {
	// Record before writing so synchronous net.Pipe readers cannot unblock and
	// inspect headers() before the written bytes are appended.
	w.mu.Lock()
	start := w.written.Len()
	w.written.Write(p)
	w.mu.Unlock()
	n, err := w.ReadWriteCloser.Write(p)
	if n < len(p) {
		w.mu.Lock()
		w.written.Truncate(start + n)
		w.mu.Unlock()
	}
	return n, err
}

func (w *wireRecorder) headers() []uint32 {
	w.mu.Lock()
	data := append([]byte(nil), w.written.Bytes()...)
	w.mu.Unlock()

	var hdrs []uint32
	for len(data) >= 4 {
		rawHdr := binary.BigEndian.Uint32(data[:4])
		wireLen := int(rawHdr & frameLengthMask)
		if len(data) < 4+wireLen {
			break
		}
		hdrs = append(hdrs, rawHdr)
		data = data[4+wireLen:]
	}
	return hdrs
}

func TestDeflateRoundTripAndCompressionRatio(t *testing.T) {
	large := strings.Repeat(`{"line":"func example() { return nil }","old":1,"new":2},`, 400)
	frame := Frame{
		Type:   FrameResponse,
		ID:     42,
		Result: json.RawMessage(`"` + strings.ReplaceAll(large, `"`, `\"`) + `"`),
	}

	rawBody, rawCompressed, err := encodeFrame(frame, false)
	if err != nil {
		t.Fatalf("encodeFrame uncompressed: %v", err)
	}
	if rawCompressed {
		t.Fatal("expected uncompressed when compress=false")
	}

	body, compressed, err := encodeFrame(frame, true)
	if err != nil {
		t.Fatalf("encodeFrame compressed: %v", err)
	}
	if !compressed {
		t.Fatal("expected large compressible frame to be compressed")
	}
	if len(rawBody)/len(body) < 5 {
		t.Fatalf("compression ratio too low: raw=%d compressed=%d (want >5x reduction)", len(rawBody), len(body))
	}

	var wire bytes.Buffer
	if err := writeFrameBodyWithFlags(&wire, body, compressed); err != nil {
		t.Fatalf("writeFrameBodyWithFlags: %v", err)
	}
	rawHdr := binary.BigEndian.Uint32(wire.Bytes()[:4])
	if rawHdr&frameFlagCompressed == 0 {
		t.Fatalf("bit 31 not set in wire header: 0x%08x", rawHdr)
	}
	if int(rawHdr&frameLengthMask) != len(body) {
		t.Fatalf("wire length = %d, want %d", rawHdr&frameLengthMask, len(body))
	}

	got, err := ReadFrame(&wire)
	if err != nil {
		t.Fatalf("ReadFrame compressed: %v", err)
	}
	if got.Type != frame.Type || got.ID != frame.ID || !bytes.Equal(got.Result, frame.Result) {
		t.Fatalf("round-trip frame mismatch: got id=%d len=%d, want id=%d len=%d", got.ID, len(got.Result), frame.ID, len(frame.Result))
	}
}

func TestSmallFramesRemainUncompressed(t *testing.T) {
	frame := Frame{
		Type:   FrameRequest,
		ID:     1,
		Method: MethodSessionPing,
	}
	body, compressed, err := encodeFrame(frame, true)
	if err != nil {
		t.Fatalf("encodeFrame: %v", err)
	}
	if len(body) >= minCompressBytes {
		t.Fatalf("expected small frame < %d bytes, got %d", minCompressBytes, len(body))
	}
	if compressed {
		t.Fatal("small frame must remain uncompressed")
	}

	var wire bytes.Buffer
	if err := writeFrameBodyWithFlags(&wire, body, compressed); err != nil {
		t.Fatalf("writeFrameBodyWithFlags: %v", err)
	}
	if binary.BigEndian.Uint32(wire.Bytes()[:4])&frameFlagCompressed != 0 {
		t.Fatal("bit 31 must not be set for small frames")
	}
	got, err := ReadFrame(&wire)
	if err != nil || got.Method != MethodSessionPing {
		t.Fatalf("ReadFrame small = %+v, %v", got, err)
	}
}

func TestIncompressiblePayloadFallsBackToUncompressed(t *testing.T) {
	// Generate a ~600-byte high-entropy UTF-8 payload so deflate cannot shrink it.
	rng := rand.New(rand.NewPCG(1, 2))
	var sb strings.Builder
	for range 220 {
		// 3-byte UTF-8 runes across a wide range produce high byte entropy without JSON escaping.
		r := rune(0x0800 + rng.IntN(0x9000))
		sb.WriteRune(r)
	}
	rawStr, err := json.Marshal(sb.String())
	if err != nil {
		t.Fatal(err)
	}
	frame := Frame{
		Type:   FrameResponse,
		ID:     9,
		Result: rawStr,
	}

	rawBody, _, err := encodeFrame(frame, false)
	if err != nil {
		t.Fatalf("encodeFrame raw: %v", err)
	}
	if len(rawBody) < minCompressBytes {
		t.Fatalf("test setup error: payload %d bytes < minCompressBytes %d", len(rawBody), minCompressBytes)
	}
	probe, err := compressDeflate(rawBody)
	if err != nil {
		t.Fatalf("compressDeflate probe: %v", err)
	}
	if len(probe) < len(rawBody) {
		t.Fatalf("test setup error: expected incompressible payload, got raw=%d compressed=%d", len(rawBody), len(probe))
	}

	body, compressed, err := encodeFrame(frame, true)
	if err != nil {
		t.Fatalf("encodeFrame compress=true: %v", err)
	}
	if compressed {
		t.Fatal("incompressible payload must fall back to uncompressed")
	}
	if !bytes.Equal(body, rawBody) {
		t.Fatal("fallback body must equal raw JSON body")
	}

	var wire bytes.Buffer
	if err := writeFrameBodyWithFlags(&wire, body, compressed); err != nil {
		t.Fatal(err)
	}
	if binary.BigEndian.Uint32(wire.Bytes()[:4])&frameFlagCompressed != 0 {
		t.Fatal("bit 31 must not be set on uncompressed fallback")
	}
	got, err := ReadFrame(&wire)
	if err != nil || !bytes.Equal(got.Result, frame.Result) {
		t.Fatalf("ReadFrame fallback = %v", err)
	}
}

func TestZipBombProtection(t *testing.T) {
	t.Run("exceeds MaxPayloadFrameBytes", func(t *testing.T) {
		var compressed bytes.Buffer
		zw, err := flate.NewWriter(&compressed, flate.BestSpeed)
		if err != nil {
			t.Fatal(err)
		}
		chunk := bytes.Repeat([]byte("A"), 64*1024)
		for written := 0; written <= MaxPayloadFrameBytes+64*1024; written += len(chunk) {
			if _, err := zw.Write(chunk); err != nil {
				t.Fatal(err)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		if compressed.Len() >= MaxControlFrameBytes {
			t.Fatalf("expected small zip bomb wire size, got %d", compressed.Len())
		}

		var wire bytes.Buffer
		if err := writeFrameBodyWithFlags(&wire, compressed.Bytes(), true); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadFrame(&wire); !errors.Is(err, ErrFrameTooLarge) {
			t.Fatalf("zip bomb err = %v, want ErrFrameTooLarge", err)
		}
	})

	t.Run("compressed control frame exceeds MaxControlFrameBytes", func(t *testing.T) {
		oversizedReq, err := json.Marshal(Frame{
			Type:   FrameRequest,
			ID:     1,
			Method: "test",
			Params: json.RawMessage(`"` + strings.Repeat("a", MaxControlFrameBytes+1024) + `"`),
		})
		if err != nil {
			t.Fatal(err)
		}
		compressed, err := compressDeflate(oversizedReq)
		if err != nil {
			t.Fatal(err)
		}
		if len(compressed) >= MaxControlFrameBytes {
			t.Fatalf("expected compressed control frame < MaxControlFrameBytes, got %d", len(compressed))
		}

		var wire bytes.Buffer
		if err := writeFrameBodyWithFlags(&wire, compressed, true); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadFrame(&wire); !errors.Is(err, ErrFrameTooLarge) {
			t.Fatalf("compressed oversized request err = %v, want ErrFrameTooLarge", err)
		}
	})

	t.Run("compressed zero-length header rejected", func(t *testing.T) {
		var wire bytes.Buffer
		var hdr [4]byte
		binary.BigEndian.PutUint32(hdr[:], frameFlagCompressed)
		wire.Write(hdr[:])
		if _, err := ReadFrame(&wire); !errors.Is(err, ErrInvalidFrame) {
			t.Fatalf("compressed zero-length err = %v, want ErrInvalidFrame", err)
		}
	})
}

func TestCorruptCompressedPayloadFailsWithErrInvalidFrame(t *testing.T) {
	corrupt := bytes.Repeat([]byte{0xff, 0xfe, 0xfd, 0x00}, 16)
	var wire bytes.Buffer
	if err := writeFrameBodyWithFlags(&wire, corrupt, true); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFrame(&wire); !errors.Is(err, ErrInvalidFrame) {
		t.Fatalf("corrupt compressed payload err = %v, want ErrInvalidFrame", err)
	}
}

func TestCompressedFrameRejectsTrailingBytes(t *testing.T) {
	frame := Frame{
		Type:   FrameResponse,
		ID:     12,
		Result: json.RawMessage(`"` + strings.Repeat("valid-compressible-payload-", 40) + `"`),
	}
	body, compressed, err := encodeFrame(frame, true)
	if err != nil {
		t.Fatalf("encodeFrame: %v", err)
	}
	if !compressed {
		t.Fatal("expected frame to be compressed")
	}

	// Valid compressed frame with zero trailing bytes succeeds.
	var validWire bytes.Buffer
	if err := writeFrameBodyWithFlags(&validWire, body, true); err != nil {
		t.Fatalf("writeFrameBodyWithFlags: %v", err)
	}
	got, err := ReadFrame(&validWire)
	if err != nil {
		t.Fatalf("ReadFrame valid compressed frame: %v", err)
	}
	if got.ID != frame.ID || !bytes.Equal(got.Result, frame.Result) {
		t.Fatalf("decoded frame mismatch: got id=%d len=%d, want id=%d len=%d", got.ID, len(got.Result), frame.ID, len(frame.Result))
	}

	// Appending 1 trailing byte and bumping header length by 1 must fail with ErrInvalidFrame.
	var junkWire bytes.Buffer
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], frameFlagCompressed|uint32(len(body)+1))
	junkWire.Write(hdr[:])
	junkWire.Write(body)
	junkWire.WriteByte(0x00)
	if _, err := ReadFrame(&junkWire); !errors.Is(err, ErrInvalidFrame) || !strings.Contains(err.Error(), "trailing") {
		t.Fatalf("trailing junk err = %v, want ErrInvalidFrame with trailing error", err)
	}
}

func TestHelloAndAskPassNeverCompressed(t *testing.T) {
	bigText := strings.Repeat("compressible-secret-payload-", 128)

	cPipe, sPipe := net.Pipe()
	cTap := &wireRecorder{ReadWriteCloser: cPipe}
	sTap := &wireRecorder{ReadWriteCloser: sPipe}

	var serverConn *Conn
	serverMux := NewMux()
	serverMux.Handle(MethodSessionHello, func(ctx context.Context, req *Request) (any, error) {
		// Enabling deflate inside session.Hello must NOT compress HelloResponse.
		serverConn.SetDeflate(true)
		return HelloResponse{
			ProtocolVersion: ProtocolVersion,
			ServerVersion:   "1.0.0",
			Capabilities:    []string{CapabilityBatchOps, CapabilityDeflate, CapabilitySlimWire},
			Roots:           []string{bigText},
		}, nil
	})
	serverMux.Handle(MethodAskPassPrompt, func(ctx context.Context, req *Request) (any, error) {
		return AskPassPromptResponse{Value: bigText}, nil
	})
	serverMux.Handle("diff.Large", func(ctx context.Context, req *Request) (any, error) {
		return map[string]string{"diff": bigText}, nil
	})

	serverConn = NewConn(sTap, WithMux(serverMux))
	clientConn := NewConn(cTap)
	t.Cleanup(func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
	})

	// Enable deflate on client up front to verify Hello and AskPass requests stay uncompressed too.
	clientConn.SetDeflate(true)
	if !clientConn.DeflateEnabled() {
		t.Fatal("DeflateEnabled() = false, want true")
	}

	var helloResp HelloResponse
	if err := clientConn.Call(context.Background(), MethodSessionHello, HelloRequest{
		ProtocolVersion: ProtocolVersion,
		ClientVersion:   "1.0.0",
		Capabilities:    []string{CapabilityDeflate, CapabilitySlimWire},
		Roots:           []string{bigText},
	}, &helloResp); err != nil {
		t.Fatalf("session.Hello: %v", err)
	}
	if !serverConn.DeflateEnabled() {
		t.Fatal("server DeflateEnabled() = false after Hello")
	}

	var askResp AskPassPromptResponse
	if err := clientConn.Call(context.Background(), MethodAskPassPrompt, AskPassPromptRequest{
		ParentRequestID: 1,
		Prompt:          bigText,
		IsSecret:        true,
	}, &askResp); err != nil {
		t.Fatalf("askpass.Prompt: %v", err)
	}
	if askResp.Value != bigText {
		t.Fatal("askpass response mismatch")
	}

	var diffResp map[string]string
	if err := clientConn.Call(context.Background(), "diff.Large", map[string]string{"body": bigText}, &diffResp); err != nil {
		t.Fatalf("diff.Large: %v", err)
	}
	if diffResp["diff"] != bigText {
		t.Fatal("diff.Large response mismatch")
	}

	clientHdrs := cTap.headers()
	serverHdrs := sTap.headers()
	if len(clientHdrs) != 3 || len(serverHdrs) != 3 {
		t.Fatalf("headers count client=%d server=%d, want 3 each", len(clientHdrs), len(serverHdrs))
	}

	// Frame 0: session.Hello -> uncompressed both ways.
	if clientHdrs[0]&frameFlagCompressed != 0 {
		t.Fatalf("Hello request was compressed: 0x%08x", clientHdrs[0])
	}
	if serverHdrs[0]&frameFlagCompressed != 0 {
		t.Fatalf("Hello response was compressed: 0x%08x", serverHdrs[0])
	}
	// Frame 1: askpass.Prompt -> uncompressed both ways.
	if clientHdrs[1]&frameFlagCompressed != 0 {
		t.Fatalf("AskPass request was compressed: 0x%08x", clientHdrs[1])
	}
	if serverHdrs[1]&frameFlagCompressed != 0 {
		t.Fatalf("AskPass response was compressed: 0x%08x", serverHdrs[1])
	}
	// Frame 2: diff.Large -> compressed both ways.
	if clientHdrs[2]&frameFlagCompressed == 0 {
		t.Fatalf("diff.Large request was not compressed: 0x%08x", clientHdrs[2])
	}
	if serverHdrs[2]&frameFlagCompressed == 0 {
		t.Fatalf("diff.Large response was not compressed: 0x%08x", serverHdrs[2])
	}
}

func TestLastReadAtAdvancesOnPartialFrameChunks(t *testing.T) {
	cPipe, sPipe := net.Pipe()
	defer sPipe.Close()

	gotEvent := make(chan string, 1)
	conn := NewConn(cPipe, WithEventHandler(func(topic string, payload json.RawMessage) {
		gotEvent <- topic
	}))
	t.Cleanup(func() { _ = conn.Close() })

	t0 := conn.LastReadAt()
	if t0.IsZero() {
		t.Fatal("initial LastReadAt must be non-zero")
	}

	var frameBuf bytes.Buffer
	if err := WriteFrame(&frameBuf, Frame{
		Type:    FrameEvent,
		Topic:   TopicEvent,
		Payload: json.RawMessage(`"` + strings.Repeat("chunk", 100) + `"`),
	}); err != nil {
		t.Fatal(err)
	}
	raw := frameBuf.Bytes()

	waitAdvance := func(prev time.Time, label string) time.Time {
		t.Helper()
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			cur := conn.LastReadAt()
			if cur.After(prev) {
				return cur
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("LastReadAt did not advance after %s: prev=%v cur=%v", label, prev, conn.LastReadAt())
		return time.Time{}
	}

	// Write header + first partial chunk after a brief pause so clock advances.
	time.Sleep(10 * time.Millisecond)
	if _, err := sPipe.Write(raw[:16]); err != nil {
		t.Fatal(err)
	}
	t1 := waitAdvance(t0, "chunk 1")

	// Write second partial chunk before frame is complete.
	time.Sleep(10 * time.Millisecond)
	if _, err := sPipe.Write(raw[16:128]); err != nil {
		t.Fatal(err)
	}
	t2 := waitAdvance(t1, "chunk 2")

	// Write remaining bytes to finish the frame.
	time.Sleep(10 * time.Millisecond)
	if _, err := sPipe.Write(raw[128:]); err != nil {
		t.Fatal(err)
	}
	select {
	case topic := <-gotEvent:
		if topic != TopicEvent {
			t.Fatalf("topic = %q, want %q", topic, TopicEvent)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for chunked event")
	}
	_ = waitAdvance(t2, "final chunk")
}

func TestBackwardCompatibilityCompressedAndUncompressedPeers(t *testing.T) {
	bigPayload := strings.Repeat("backward-compatible-diff-line\n", 200)

	// 1. Compressed server talking to raw ReadFrame / uncompressed client.
	cPipe, sPipe := net.Pipe()
	defer cPipe.Close()

	mux := NewMux()
	mux.Handle("diff.Get", func(ctx context.Context, req *Request) (any, error) {
		if err := req.EmitStream("preview", map[string]string{"chunk": bigPayload}); err != nil {
			return nil, err
		}
		return map[string]string{"full": bigPayload}, nil
	})
	server := NewConn(sPipe, WithMux(mux))
	server.SetDeflate(true)
	t.Cleanup(func() { _ = server.Close() })

	// Uncompressed peer sends a raw WriteFrame request and reads compressed stream + response with ReadFrame.
	if err := WriteFrame(cPipe, Frame{
		Type:   FrameRequest,
		ID:     7,
		Method: "diff.Get",
	}); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}

	streamFrame, err := ReadFrame(cPipe)
	if err != nil {
		t.Fatalf("ReadFrame stream: %v", err)
	}
	if streamFrame.Type != FrameStream || streamFrame.ID != 7 || streamFrame.Kind != "preview" {
		t.Fatalf("unexpected stream frame: %+v", streamFrame)
	}
	var preview map[string]string
	if err := json.Unmarshal(streamFrame.Payload, &preview); err != nil || preview["chunk"] != bigPayload {
		t.Fatalf("stream payload mismatch: err=%v len=%d", err, len(preview["chunk"]))
	}

	respFrame, err := ReadFrame(cPipe)
	if err != nil {
		t.Fatalf("ReadFrame response: %v", err)
	}
	if respFrame.Type != FrameResponse || respFrame.ID != 7 {
		t.Fatalf("unexpected response frame: %+v", respFrame)
	}
	var full map[string]string
	if err := json.Unmarshal(respFrame.Result, &full); err != nil || full["full"] != bigPayload {
		t.Fatalf("response payload mismatch: err=%v len=%d", err, len(full["full"]))
	}

	// 2. Uncompressed client Conn talking to deflate-capable server Conn (server deflate off vs on).
	client, srv := newPipePair(t, mux)
	srv.SetDeflate(true)
	// client keeps deflate disabled (simulating an older client sending uncompressed requests).
	var gotStreams int
	var out map[string]string
	if err := client.CallStream(context.Background(), "diff.Get", map[string]string{"q": bigPayload}, &out, func(kind string, payload json.RawMessage) {
		if kind == "preview" {
			gotStreams++
		}
	}); err != nil {
		t.Fatalf("uncompressed client -> compressed server CallStream: %v", err)
	}
	if gotStreams != 1 || out["full"] != bigPayload {
		t.Fatalf("CallStream mismatch: streams=%d len=%d", gotStreams, len(out["full"]))
	}

	// 3. HelloRequest JSON backward compatibility: missing capabilities field unmarshals cleanly.
	var oldHello HelloRequest
	if err := json.Unmarshal([]byte(`{"protocol_version":1,"client_version":"0.6.1"}`), &oldHello); err != nil {
		t.Fatalf("unmarshal old HelloRequest: %v", err)
	}
	if oldHello.ProtocolVersion != 1 || len(oldHello.Capabilities) != 0 {
		t.Fatalf("unexpected old HelloRequest: %+v", oldHello)
	}
}
