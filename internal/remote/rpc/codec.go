package rpc

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
)

// WriteFrame encodes frame as [4-byte big-endian uint32 len][JSON body] and writes it to w.
func WriteFrame(w io.Writer, frame Frame) error {
	body, err := encodeFrame(frame)
	if err != nil {
		return err
	}
	return writeFrameBody(w, body)
}

func encodeFrame(frame Frame) ([]byte, error) {
	limit, err := frameLimit(frame.Type)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(frame)
	if err != nil {
		return nil, fmt.Errorf("marshal rpc frame: %w", err)
	}
	if len(body) == 0 {
		return nil, fmt.Errorf("%w: empty frame", ErrInvalidFrame)
	}
	if len(body) > limit {
		return nil, fmt.Errorf("%w: %s frame %d bytes exceeds limit %d", ErrFrameTooLarge, frame.Type, len(body), limit)
	}
	return body, nil
}

func writeFrameBody(w io.Writer, body []byte) error {
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(body)))
	if err := writeAll(w, hdr[:]); err != nil {
		return err
	}
	return writeAll(w, body)
}

// ReadFrame reads a single length-prefixed JSON frame from r, enforcing frame size limits before allocation.
func ReadFrame(r io.Reader) (Frame, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Frame{}, err
	}
	length := binary.BigEndian.Uint32(hdr[:])
	if length == 0 {
		return Frame{}, fmt.Errorf("%w: zero-length frame", ErrInvalidFrame)
	}
	// Reject oversized frames before allocating to prevent OOM from corrupt or hostile headers.
	if length > MaxPayloadFrameBytes {
		return Frame{}, fmt.Errorf("%w: frame length %d exceeds max %d", ErrFrameTooLarge, length, MaxPayloadFrameBytes)
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(r, buf); err != nil {
		return Frame{}, err
	}
	var frame Frame
	if err := json.Unmarshal(buf, &frame); err != nil {
		return Frame{}, fmt.Errorf("%w: %v", ErrInvalidFrame, err)
	}
	limit, err := frameLimit(frame.Type)
	if err != nil {
		return Frame{}, err
	}
	if int(length) > limit {
		return Frame{}, fmt.Errorf("%w: %s frame %d bytes exceeds limit %d", ErrFrameTooLarge, frame.Type, length, limit)
	}
	return frame, nil
}

func writeAll(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}
