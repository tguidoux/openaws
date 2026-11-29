// Package pb is a minimal protobuf wire-format reader used to decode the
// Datadog agent payloads and Prometheus remote_write requests without
// depending on their generated Go packages.
package pb

import (
	"fmt"
	"math"

	"google.golang.org/protobuf/encoding/protowire"
)

// Field is one decoded field. Exactly one of the value members is set,
// according to Type.
type Field struct {
	Num     protowire.Number
	Type    protowire.Type
	Varint  uint64
	Fixed64 uint64
	Fixed32 uint32
	Bytes   []byte
}

// Double returns a fixed64 field as float64.
func (f Field) Double() float64 { return math.Float64frombits(f.Fixed64) }

// Int64 returns a varint field as int64.
func (f Field) Int64() int64 { return int64(f.Varint) }

// Sint32 returns a zig-zag varint field as int32.
func (f Field) Sint32() int32 { return int32(protowire.DecodeZigZag(f.Varint)) }

// String returns a bytes field as string.
func (f Field) String() string { return string(f.Bytes) }

// Each calls fn for every top-level field of msg.
func Each(msg []byte, fn func(f Field) error) error {
	for len(msg) > 0 {
		num, typ, n := protowire.ConsumeTag(msg)
		if n < 0 {
			return fmt.Errorf("protobuf: invalid tag: %w", protowire.ParseError(n))
		}
		msg = msg[n:]
		f := Field{Num: num, Type: typ}
		switch typ {
		case protowire.VarintType:
			f.Varint, n = protowire.ConsumeVarint(msg)
		case protowire.Fixed64Type:
			f.Fixed64, n = protowire.ConsumeFixed64(msg)
		case protowire.Fixed32Type:
			f.Fixed32, n = protowire.ConsumeFixed32(msg)
		case protowire.BytesType:
			f.Bytes, n = protowire.ConsumeBytes(msg)
		default:
			n = protowire.ConsumeFieldValue(num, typ, msg)
		}
		if n < 0 {
			return fmt.Errorf("protobuf: invalid field %d: %w", num, protowire.ParseError(n))
		}
		msg = msg[n:]
		if err := fn(f); err != nil {
			return err
		}
	}
	return nil
}

// Varints decodes a repeated varint field (packed or not) and appends to dst.
func Varints(f Field, dst []uint64) ([]uint64, error) {
	if f.Type == protowire.VarintType {
		return append(dst, f.Varint), nil
	}
	b := f.Bytes
	for len(b) > 0 {
		v, n := protowire.ConsumeVarint(b)
		if n < 0 {
			return dst, fmt.Errorf("protobuf: invalid packed varint")
		}
		dst = append(dst, v)
		b = b[n:]
	}
	return dst, nil
}

// Doubles decodes a repeated double field (packed or not) and appends to dst.
func Doubles(f Field, dst []float64) ([]float64, error) {
	if f.Type == protowire.Fixed64Type {
		return append(dst, f.Double()), nil
	}
	b := f.Bytes
	for len(b) > 0 {
		v, n := protowire.ConsumeFixed64(b)
		if n < 0 {
			return dst, fmt.Errorf("protobuf: invalid packed double")
		}
		dst = append(dst, math.Float64frombits(v))
		b = b[n:]
	}
	return dst, nil
}
