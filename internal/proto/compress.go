package proto

import (
	"bytes"
	"compress/flate"
	"fmt"
	"io"
	"sync"
)

// minCompressSize is the smallest content worth compressing.
//
// Below it the flate stream header and the CPU cost are a larger share of the
// frame than the bytes saved. Content above it is almost always a file chunk or
// a listing body, where the trade is clear.
const minCompressSize = 1 << 10

// compressLevel is deliberately the fastest one. The link, not the CPU, is the
// bottleneck this exists for: a 1 MiB frame at this level compresses many times
// faster than even a fast network can carry it, and the ratio on source code and
// JSON is still several times.
const compressLevel = flate.BestSpeed

// flateWriters keeps the allocator out of the data path. flate.Writer holds a
// sizeable window; creating one per frame would cost more than compressing the
// frame.
var flateWriters = sync.Pool{
	New: func() any {
		w, err := flate.NewWriter(io.Discard, compressLevel)
		if err != nil {
			panic("proto: flate level is invalid: " + err.Error())
		}
		return w
	},
}

// Reuse scratch space only after the synchronous write returns.
var compressedBuffers = sync.Pool{New: func() any { return new(bytes.Buffer) }}

func compressChunk(src []byte) *bytes.Buffer {
	buf := compressedBuffers.Get().(*bytes.Buffer)
	buf.Reset()
	w := flateWriters.Get().(*flate.Writer)
	w.Reset(buf)
	_, err := w.Write(src)
	if err == nil {
		err = w.Close()
	}
	w.Reset(io.Discard)
	flateWriters.Put(w)
	if err != nil || buf.Len() >= len(src) {
		compressedBuffers.Put(buf)
		return nil
	}
	return buf
}

// A flate reader owns a 32 KiB history window. Reuse it across independent
// frames, never the returned content (it can outlive the connection).
type inflater struct {
	input   bytes.Reader
	scratch bytes.Buffer
	reader  io.ReadCloser
}

var inflaters = sync.Pool{New: func() any {
	d := new(inflater)
	// ReadFrom needs MinRead spare bytes to check for EOF. Reserve that
	// space so exact power-of-two chunks do not double the buffer.
	d.scratch.Grow((64 << 10) + bytes.MinRead)
	d.reader = flate.NewReader(&d.input)
	return d
}}

// decompressChunk inflates one compressed chunk, refusing to produce more than
// max bytes.
//
// The limit is not optional: a compressed frame is attacker-reachable data, and
// a small frame can otherwise expand to an arbitrarily large allocation. The
// sender is never allowed to put more than MaxChunk of content in one frame, so
// the same bound applies here.
func decompressChunk(src []byte, max int) ([]byte, error) {
	d := inflaters.Get().(*inflater)
	d.input.Reset(src)
	if err := d.reader.(flate.Resetter).Reset(&d.input, nil); err != nil {
		return nil, err
	}
	defer func() {
		d.reader.Close()
		d.input.Reset(nil)
		inflaters.Put(d)
	}()
	d.scratch.Reset()
	if _, err := d.scratch.ReadFrom(io.LimitReader(d.reader, int64(max)+1)); err != nil {
		return nil, err
	}
	if d.scratch.Len() > max {
		return nil, fmt.Errorf("proto: compressed chunk expands past %d bytes", max)
	}
	return bytes.Clone(d.scratch.Bytes()), nil
}
