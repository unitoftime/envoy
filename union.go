package envoy

import (
	"fmt"
	"reflect"
	"errors"
	"encoding/binary"
	"math"
)

var ErrBufferEmpty = errors.New("buffer has nothing left to read")
var ErrUvarintCorrupted = errors.New("failed to read uvarint is corrupted")

type Buffer struct {
	buf []byte
	off int
}
func NewBuffer(length int) *Buffer {
	return &Buffer{
		buf: make([]byte, 0, length),
		// endian: binary.LittleEndian, // TODO: Made things a bit slower. retest at scale
	}
}

func NewBufferFrom(dat []byte) *Buffer {
	return &Buffer{
		buf: dat,
		// endian: binary.LittleEndian, // TODO: Made things a bit slower. retest at scale
	}
}

func (b *Buffer) Reset() {
	b.off = 0
	b.buf = b.buf[:0]
}

// Returns all of the bytes in the buffer
func (b *Buffer) Bytes() []byte {
	return b.buf
}

func (b *Buffer) ReadUint8() (uint8, error) {
	if b.off >= len(b.buf) {
		return 0, ErrBufferEmpty
	}
	ret := b.buf[b.off]
	b.off += 1
	return ret, nil
}
func (b *Buffer) ReadUint32() (uint32, error) {
	v, err := b.ReadUint64()
	if err != nil { return 0, err }
	if v > math.MaxUint32 {
		return 0, ErrUvarintCorrupted
	}
	return uint32(v), nil
}
func (b *Buffer) ReadUint64() (uint64, error) {
	ret, n := binary.Uvarint(b.buf[b.off:])
	if n <= 0 {
		return 0, ErrUvarintCorrupted
	}
	b.off += n
	return ret, nil
}
func (b *Buffer) WriteUint8(v uint8) *Buffer {
	b.buf = append(b.buf, v)
	return b
}
func (b *Buffer) WriteUint32(v uint32) *Buffer {
	b.buf = binary.AppendUvarint(b.buf, uint64(v))
	return b
}


type NewEncoder interface {
	EncodeCod([]byte) []byte
}
type NewDecoder interface {
	DecodeCod([]byte) (int, error)
}


type UnionBuilder struct {
	types map[reflect.Type]uint8
	impl []any
}

func NewUnion(structs ...any) *UnionBuilder {
	if len(structs) > 256 {
		panic("TOO MANY STRUCTS")
	}

	types := make(map[reflect.Type]uint8)
	for i := range structs {
		typeStr := reflect.TypeOf(structs[i])
		types[typeStr] = uint8(i)
	}

	return &UnionBuilder {
		types: types,
		impl: structs,
	}
}

// Converts the underlying value inside the to a pointer and returns an interface for that
func valToPtr(val any) any {
	v := reflect.ValueOf(val)
	rVal := reflect.New(v.Type())
	rVal.Elem().Set(v)
	ptrVal := rVal.Interface()
	return ptrVal
}
// Converts the underlying interface with pointer to just the value
func ptrToVal(valPtr any) any {
	return reflect.Indirect(reflect.ValueOf(valPtr)).Interface()
}

func (u *UnionBuilder) Serialize(buf *Buffer, val any) error {
	typeStr := reflect.TypeOf(val)
	typeId, ok := u.types[typeStr]
	if !ok {
		return fmt.Errorf("Unknown Type: %T", val)
	}

	buf.WriteUint8(typeId)
	buf.buf = val.(NewEncoder).EncodeCod(buf.buf)

	return nil
}

func (u *UnionBuilder) Deserialize(buf *Buffer) (any, error) {
	typeId, err := buf.ReadUint8()
	if err != nil { return nil, err }

	idx := int(typeId)
	if idx >= len(u.impl) {
		return nil, fmt.Errorf("Unknown message opcode %d max: %d", idx, len(u.impl)-1)
	}
	val := u.impl[idx]
	valPtr := valToPtr(val)

	n, err := valPtr.(NewDecoder).DecodeCod(buf.buf[buf.off:])
	if err != nil { return nil, err }
	buf.off += n

	return ptrToVal(valPtr), nil
}
