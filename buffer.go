package glint

import (
	"encoding/binary"
	"math/bits"
	"net/http"
	"runtime"
	"strconv"
	"sync"
	"time"
	"unsafe"
)

// Buffer accumulates encoded data during serialization. Supports only append operations
// for efficiency.
type Buffer struct {
	Bytes         []byte
	TrustedSchema bool // when true, omits schema body for trusted connections
}

// Reset clears the buffer contents but preserves allocated memory
func (b *Buffer) Reset() {
	b.Bytes = b.Bytes[:0]
	b.TrustedSchema = false
}

var bufpool = sync.Pool{
	New: func() any { return &Buffer{} },
}

// NewBufferFromPool obtains a reset Buffer from the pool. Call ReturnToPool when finished.
// For existing memory, create directly: `buf := Buffer{mySlice[:0]}` - pooling is optional.
func NewBufferFromPool() *Buffer {
	b := bufpool.Get().(*Buffer)
	b.Reset()
	return b
}

// NewBufferFromPoolWithCap acquires a pooled Buffer with guaranteed capacity.
// Call ReturnToPool after use.
func NewBufferFromPoolWithCap(size int) *Buffer {
	b := bufpool.Get().(*Buffer)

	if c := cap(b.Bytes); c < size {
		b.Bytes = make([]byte, 0, size)
	} else if c > 0 {
		b.Reset()
	}

	return b
}

// Trustee interface enables schema trust verification. HTTPTrustee provides a default HTTP-based implementation.
type Trustee interface {
	Hash() uint32
}

// HTTPTrustee implements trust verification via the X-Glint-Trust HTTP header.
// Use with NewBufferWithTrust to enable schema omission for trusted requests.
func HTTPTrustee(r *http.Request) Trustee {
	return httpTrustee{Request: r}
}

// httpTrustee is a default implmentation of a Trustee that uses the X-Glint-Trust header to determine if the schema can be trusted
type httpTrustee struct {
	Request *http.Request
}

// Hash returns the hash in the X-Glint-Trust header
func (h httpTrustee) Hash() uint32 {
	header := h.Request.Header.Get("X-Glint-Trust")
	if header == "" {
		return 0
	}
	trustUint, _ := strconv.ParseUint(header, 10, 32)
	return uint32(trustUint)
}

// NewBufferWithTrust acquires a pooled Buffer and enables trust mode if schema hashes match.
// Remember to call ReturnToPool after use.
func NewBufferWithTrust(r Trustee, e *encoderImpl) *Buffer {
	b := bufpool.Get().(*Buffer)
	b.Reset()

	if binary.LittleEndian.Uint32(e.header.Bytes[1:5]) == r.Hash() {
		b.TrustedSchema = true
	}

	return b
}

// ReturnToPool releases the buffer back to the pool. Using the buffer after this call
// results in undefined behavior.
func (b *Buffer) ReturnToPool() {
	bufpool.Put(b)
}

// AppendString encodes a string with length prefix into the buffer.
func (b *Buffer) AppendString(value string) {
	b.Bytes = appendStringb(b.Bytes, value)
}

// AppendBytes encodes a byte slice with length prefix into the buffer.
func (b *Buffer) AppendBytes(value []byte) {
	b.Bytes = appendBytesb(b.Bytes, value)
}

// AppendUint8 adds a single byte to the buffer.
func (b *Buffer) AppendUint8(value uint8) {
	b.Bytes = append(b.Bytes, value)
}

// AppendUint16 encodes a uint16 as a variable-length integer.
func (b *Buffer) AppendUint16(value uint16) {
	appendVarint(b, uint64(value))
}

// AppendUint32 encodes a uint32 as a variable-length integer.
func (b *Buffer) AppendUint32(value uint32) {
	appendVarint(b, uint64(value))
}

// AppendUint64 encodes a uint64 as a variable-length integer.
func (b *Buffer) AppendUint64(value uint64) {
	appendVarint(b, value)
}

// AppendUint encodes a uint as a variable-length integer.
func (b *Buffer) AppendUint(value uint) {
	appendVarint(b, uint64(value))
}

// appendVarint uses variable-length encoding to minimize bytes used for the value
func appendVarint(b *Buffer, value uint64) {
	b.Bytes = appendVarintb(b.Bytes, value)
}

// appendVarintb performs variable-length encoding directly to a byte slice
func appendVarintb(b []byte, value uint64) []byte {
	for value >= 0b10000000 {
		b = append(b, byte((value&0b01111111)|0b10000000))
		value >>= 7
	}
	b = append(b, byte(value))
	return b
}

func appendVarintZigzag(b *Buffer, value int64) {
	b.Bytes = appendVarintZigzagb(b.Bytes, value)
}

// AppendInt8 adds a signed byte to the buffer.
func (b *Buffer) AppendInt8(value int8) {
	b.Bytes = append(b.Bytes, byte(value))
}

// AppendInt16 encodes a signed int16 using zigzag encoding.
func (b *Buffer) AppendInt16(value int16) {
	appendVarintZigzag(b, int64(value))
}

// AppendInt32 encodes a signed int32 using zigzag encoding.
func (b *Buffer) AppendInt32(value int32) {
	appendVarintZigzag(b, int64(value))
}

// AppendInt64 encodes a signed int64 as a variable-length integer.
func (b *Buffer) AppendInt64(value int64) {
	appendVarint(b, uint64(value))
}

// AppendInt encodes a signed int using zigzag encoding.
func (b *Buffer) AppendInt(value int) {
	appendVarintZigzag(b, int64(value))

}

// AppendFloat32 encodes a float32 by converting to uint32 bits
func (b *Buffer) AppendFloat32(value float32) {
	b.Bytes = appendVarintWideb(b.Bytes, uint64(*(*uint32)(unsafe.Pointer(&value))))
}

// AppendFloat64 encodes a float64 by converting to uint64 bits
func (b *Buffer) AppendFloat64(value float64) {
	b.Bytes = appendVarintWideb(b.Bytes, *(*uint64)(unsafe.Pointer(&value)))
}

// AppendTime encodes a time value using Go's binary marshaling
func (b *Buffer) AppendTime(t time.Time) {
	b.Bytes = appendTimeb(b.Bytes, t)
}

// AppendBool encodes a boolean as a single byte: 1 for true, 0 for false.
func (b *Buffer) AppendBool(value bool) {
	b.Bytes = appendBoolb(b.Bytes, value)
}

// the b-suffixed appenders take and return the slice itself rather than a *Buffer, so a caller can keep
// the slice header in a local across many writes instead of storing it to and loading it back from the
// Buffer on every one

func appendVarintZigzagb(b []byte, value int64) []byte {
	return appendVarintb(b, uint64((value>>63)^(value<<1)))
}

func appendStringb(b []byte, value string) []byte {
	b = appendVarintb(b, uint64(len(value)))
	return append(b, value...)
}

func appendBytesb(b []byte, value []byte) []byte {
	b = appendVarintb(b, uint64(len(value)))
	return append(b, value...)
}

func appendBoolb(b []byte, value bool) []byte {
	if value {
		return append(b, 1)
	}
	return append(b, 0)
}

// appendTimeb appends the time straight after a length placeholder and patches the length in afterwards,
// rather than marshalling to a temporary slice and copying it. the encoding is 15 or 16 bytes, so its
// length is always a single varint byte
func appendTimeb(b []byte, t time.Time) []byte {
	if t.Location() == time.UTC {
		// the same bytes time.AppendBinary writes for utc: version 1, seconds since year 1, nanoseconds, then
		// a zone offset of -1
		b = append(b, 15, 1)
		b = binary.BigEndian.AppendUint64(b, uint64(t.Unix()+62135596800))
		b = binary.BigEndian.AppendUint32(b, uint32(t.Nanosecond()))
		return append(b, 0xff, 0xff)
	}
	n := len(b)
	out, err := t.AppendBinary(append(b, 0))
	if err != nil {
		return b
	}
	out[n] = byte(len(out) - n - 1)
	return out
}

// appendVarintWideb writes the same bytes as appendVarintb, but without a branch and a capacity check per
// byte, which makes it about twice as fast for values that take many bytes. a float's bits put the
// exponent at the top, so floats almost always take 5 (float32) or 9-10 (float64) bytes. it doesn't
// inline, so it's slower than appendVarintb for the one and two byte values most ints and lengths are
func appendVarintWideb(b []byte, v uint64) []byte {
	if cap(b)-len(b) < 10 {
		b = append(b, make([]byte, 10)...)[:len(b)]
	}
	n := len(b)
	l := (bits.Len64(v|1) + 6) / 7 // bytes needed, 7 bits each
	b = b[:n+10]

	// spread the low 56 bits into 8 bytes of 7 bits, then set the continuation bit on all but the last
	x := v&0x7f | (v&(0x7f<<7))<<1 | (v&(0x7f<<14))<<2 | (v&(0x7f<<21))<<3 |
		(v&(0x7f<<28))<<4 | (v&(0x7f<<35))<<5 | (v&(0x7f<<42))<<6 | (v&(0x7f<<49))<<7
	if l <= 8 {
		x |= 0x8080808080808080 & (uint64(1)<<(8*(l-1)) - 1)
		binary.LittleEndian.PutUint64(b[n:], x)
		return b[:n+l]
	}
	binary.LittleEndian.PutUint64(b[n:], x|0x8080808080808080)
	b[n+8] = byte(v>>56) & 0x7f
	if l == 10 {
		b[n+8] |= 0x80
		b[n+9] = byte(v >> 63)
	}
	return b[:n+l]
}

// putVarintb writes the same bytes as appendVarintb, but stores straight into b's spare capacity with no
// capacity or bounds check per byte, which makes it 25-50% faster. the caller must have made sure there
// are at least 10 spare bytes of capacity (see reserveb): nothing here checks, so without them it writes
// past the end of b's backing array
func putVarintb(b []byte, value uint64) []byte {
	n := len(b)
	p := unsafe.Pointer(unsafe.SliceData(b))
	for value >= 0b10000000 {
		*(*byte)(unsafe.Add(p, n)) = byte(value) | 0b10000000
		value >>= 7
		n++
	}
	*(*byte)(unsafe.Add(p, n)) = byte(value)
	return b[:n+1]
}

// putVarintZigzagb is putVarintb for a signed value, zigzag encoded like appendVarintZigzagb
func putVarintZigzagb(b []byte, value int64) []byte {
	return putVarintb(b, uint64((value>>63)^(value<<1)))
}

// reserveb returns b with at least n bytes of spare capacity
//
//go:noinline
func reserveb(b []byte, n int) []byte {
	return append(b, make([]byte, n)...)[:len(b)]
}

// unalignedWords reports whether words can be loaded and stored at any address, which the short string
// copy in Marshal relies on. it's a constant, so the copy compiles away everywhere else
const unalignedWords = runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64"

func copy8(d, s unsafe.Pointer) { *(*uint64)(d) = *(*uint64)(s) }
func copy4(d, s unsafe.Pointer) { *(*uint32)(d) = *(*uint32)(s) }
func copy2(d, s unsafe.Pointer) { *(*uint16)(d) = *(*uint16)(s) }
