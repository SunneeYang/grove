package rpc

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"sync"
)

const (
	// Bit 31 of the 4-byte big-endian frame header flags raw deflate compression.
	// Safe because MaxPayloadFrameBytes (32 MiB) uses at most 26 bits.
	frameFlagCompressed uint32 = 1 << 31
	frameLengthMask     uint32 = ^frameFlagCompressed

	minCompressBytes   = 512
	minWriteChunkBytes = 512
	maxWriteChunkBytes = 16 << 10
)

var flateWriterPool = sync.Pool{
	New: func() any {
		w, err := flate.NewWriter(io.Discard, flate.BestSpeed)
		if err != nil {
			panic(err)
		}
		return w
	},
}

// WriteFrame encodes frame as [4-byte big-endian uint32 len][JSON body] and writes it to w.
func WriteFrame(w io.Writer, frame Frame) error {
	body, _, err := encodeFrame(frame, false)
	if err != nil {
		return err
	}
	return writeFrameBodyWithFlags(w, body, false)
}

func encodeFrame(frame Frame, compress bool) ([]byte, bool, error) {
	limit, err := frameLimit(frame.Type)
	if err != nil {
		return nil, false, err
	}
	body, err := json.Marshal(frame)
	if err != nil {
		return nil, false, fmt.Errorf("marshal rpc frame: %w", err)
	}
	if len(body) == 0 {
		return nil, false, fmt.Errorf("%w: empty frame", ErrInvalidFrame)
	}
	if len(body) > limit {
		return nil, false, fmt.Errorf("%w: %s frame %d bytes exceeds limit %d", ErrFrameTooLarge, frame.Type, len(body), limit)
	}
	if compress && len(body) >= minCompressBytes {
		compressed, err := compressDeflate(body)
		if err != nil {
			return nil, false, fmt.Errorf("compress rpc frame: %w", err)
		}
		if len(compressed) > 0 && len(compressed) < len(body) {
			return compressed, true, nil
		}
	}
	return body, false, nil
}

func compressDeflate(src []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := flateWriterPool.Get().(*flate.Writer)
	zw.Reset(&buf)
	_, werr := zw.Write(src)
	cerr := zw.Close()
	if werr != nil {
		return nil, werr
	}
	if cerr != nil {
		return nil, cerr
	}
	// Release reference to buf before returning the writer to the pool.
	zw.Reset(io.Discard)
	flateWriterPool.Put(zw)
	return buf.Bytes(), nil
}

func writeFrameBodyWithFlags(w io.Writer, body []byte, compressed bool) error {
	return writeFrameBodyWithProgress(w, body, compressed, nil)
}

func writeFrameBodyWithProgress(w io.Writer, body []byte, compressed bool, onProgress func()) error {
	hdrVal := uint32(len(body))
	if compressed {
		hdrVal |= frameFlagCompressed
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], hdrVal)
	if err := writeAllProgress(w, hdr[:], onProgress); err != nil {
		return err
	}
	return writeAllProgress(w, body, onProgress)
}

// ReadFrame reads a single length-prefixed JSON frame from r, enforcing frame size limits before allocation.
func ReadFrame(r io.Reader) (Frame, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return Frame{}, err
	}
	rawHdr := binary.BigEndian.Uint32(hdr[:])
	compressed := (rawHdr & frameFlagCompressed) != 0
	wireLen := rawHdr & frameLengthMask
	if wireLen == 0 {
		return Frame{}, fmt.Errorf("%w: zero-length frame", ErrInvalidFrame)
	}
	// Reject oversized frames before allocating to prevent OOM from corrupt or hostile headers.
	if wireLen > MaxPayloadFrameBytes {
		return Frame{}, fmt.Errorf("%w: frame length %d exceeds max %d", ErrFrameTooLarge, wireLen, MaxPayloadFrameBytes)
	}
	buf := make([]byte, wireLen)
	if _, err := io.ReadFull(r, buf); err != nil {
		return Frame{}, err
	}
	payload := buf
	if compressed {
		br := bytes.NewReader(buf)
		zr := flate.NewReader(br)
		decompressed, err := io.ReadAll(io.LimitReader(zr, int64(MaxPayloadFrameBytes)+1))
		closeErr := zr.Close()
		if err != nil {
			return Frame{}, fmt.Errorf("%w: decompress frame: %v", ErrInvalidFrame, err)
		}
		if len(decompressed) > MaxPayloadFrameBytes {
			return Frame{}, fmt.Errorf("%w: decompressed frame exceeds max %d", ErrFrameTooLarge, MaxPayloadFrameBytes)
		}
		if closeErr != nil {
			return Frame{}, fmt.Errorf("%w: decompress frame: %v", ErrInvalidFrame, closeErr)
		}
		if br.Len() != 0 {
			return Frame{}, fmt.Errorf("%w: trailing bytes after compressed frame", ErrInvalidFrame)
		}
		payload = decompressed
	}
	var frame Frame
	if err := json.Unmarshal(payload, &frame); err != nil {
		return Frame{}, fmt.Errorf("%w: %v", ErrInvalidFrame, err)
	}
	limit, err := frameLimit(frame.Type)
	if err != nil {
		return Frame{}, err
	}
	if len(payload) > limit {
		return Frame{}, fmt.Errorf("%w: %s frame %d bytes exceeds limit %d", ErrFrameTooLarge, frame.Type, len(payload), limit)
	}
	return frame, nil
}

func writeProgressChunkSize(total int) int {
	// At the 4x frame deadline, an eighth of the frame takes half an idle window.
	return min(max(total/8, minWriteChunkBytes), maxWriteChunkBytes)
}

func writeAllProgress(w io.Writer, data []byte, onProgress func()) error {
	chunkSize := writeProgressChunkSize(len(data))
	if chunkSize <= 0 {
		chunkSize = minWriteChunkBytes
	}
	for len(data) > 0 {
		n, err := w.Write(data[:min(len(data), chunkSize)])
		if n > 0 && onProgress != nil {
			onProgress()
		}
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
