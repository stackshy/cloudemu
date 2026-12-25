package servetest

import (
	"errors"
	"fmt"
	"math"
)

// CBOR major types (RFC 8949 section 3.1).
const (
	cborUint = iota
	cborNegInt
	cborBytes
	cborText
	cborArray
	cborMap
	cborTag
	cborSimple
)

const (
	cborMajorShift = 5
	cborInfoMask   = 0x1f
	cborInfo1      = 24 // a 1-byte argument follows
	cborInfo2      = 25
	cborInfo4      = 26
	cborInfo8      = 27
	cborIndefinite = 31
	cborBreak      = 0xff
	cborFalse      = 20
	cborTrue       = 21
	cborNull       = 22
	cborUndefined  = 23
	bitsPerByte    = 8
)

var (
	errCBORTruncated   = errors.New("truncated CBOR body")
	errCBORTrailing    = errors.New("bytes after the CBOR value")
	errCBORReserved    = errors.New("reserved CBOR additional information")
	errCBORRange       = errors.New("CBOR negative integer out of range")
	errCBORUnsupported = errors.New("unsupported CBOR simple value")
)

// cborDecoder reads a CBOR body into the values encoding/json writes, so a
// golden can show it as sorted JSON: map keys come out of the CBOR encoder in
// random order. Half-precision floats are not supported; error bodies carry
// none.
type cborDecoder struct {
	b   []byte
	pos int
}

func decodeCBOR(b []byte) (any, error) {
	d := &cborDecoder{b: b}

	v, err := d.value()
	if err != nil {
		return nil, err
	}

	if d.pos != len(d.b) {
		return nil, fmt.Errorf("%w: %d", errCBORTrailing, len(d.b)-d.pos)
	}

	return v, nil
}

func (d *cborDecoder) next(n int) ([]byte, error) {
	if n < 0 || n > len(d.b)-d.pos {
		return nil, errCBORTruncated
	}

	out := d.b[d.pos : d.pos+n]
	d.pos += n

	return out, nil
}

// head reads an item's initial byte and argument. For an indefinite length
// the argument is unused.
func (d *cborDecoder) head() (major, info byte, arg uint64, err error) {
	b, err := d.next(1)
	if err != nil {
		return 0, 0, 0, err
	}

	major, info = b[0]>>cborMajorShift, b[0]&cborInfoMask

	size := map[byte]int{cborInfo1: 1, cborInfo2: 2, cborInfo4: 4, cborInfo8: 8}[info]

	switch {
	case info < cborInfo1 || info == cborIndefinite:
		return major, info, uint64(info), nil
	case size == 0:
		return 0, 0, 0, fmt.Errorf("%w: %d", errCBORReserved, info)
	}

	raw, err := d.next(size)
	if err != nil {
		return 0, 0, 0, err
	}

	for _, c := range raw {
		arg = arg<<bitsPerByte | uint64(c)
	}

	return major, info, arg, nil
}

func (d *cborDecoder) value() (any, error) {
	major, info, arg, err := d.head()
	if err != nil {
		return nil, err
	}

	return d.item(major, info, arg)
}

func (d *cborDecoder) item(major, info byte, arg uint64) (any, error) {
	switch major {
	case cborUint:
		return arg, nil
	case cborNegInt:
		if arg > math.MaxInt64 {
			return nil, errCBORRange
		}

		return -1 - int64(arg), nil
	case cborBytes, cborText:
		return d.str(major, info, arg)
	case cborArray:
		return d.array(info, arg)
	case cborMap:
		return d.mapping(info, arg)
	case cborTag:
		v, err := d.value()
		if err != nil {
			return nil, err
		}

		return map[string]any{fmt.Sprintf("tag %d", arg): v}, nil
	}

	return cborSimpleValue(info, arg)
}

// atBreak consumes the break byte that ends an indefinite-length item.
func (d *cborDecoder) atBreak() bool {
	if d.pos < len(d.b) && d.b[d.pos] == cborBreak {
		d.pos++
		return true
	}

	return false
}

func (d *cborDecoder) str(major, info byte, arg uint64) (any, error) {
	var out []byte

	if info != cborIndefinite {
		if arg > math.MaxInt32 {
			return nil, errCBORTruncated
		}

		b, err := d.next(int(arg))
		if err != nil {
			return nil, err
		}

		out = b
	}

	for info == cborIndefinite && !d.atBreak() {
		chunk, err := d.value()
		if err != nil {
			return nil, err
		}

		switch c := chunk.(type) {
		case string:
			out = append(out, c...)
		case []byte:
			out = append(out, c...)
		}
	}

	if major == cborText {
		return string(out), nil
	}

	return append([]byte(nil), out...), nil
}

func (d *cborDecoder) array(info byte, arg uint64) (any, error) {
	out := []any{}

	for i := uint64(0); info == cborIndefinite || i < arg; i++ {
		if info == cborIndefinite && d.atBreak() {
			break
		}

		v, err := d.value()
		if err != nil {
			return nil, err
		}

		out = append(out, v)
	}

	return out, nil
}

func (d *cborDecoder) mapping(info byte, arg uint64) (any, error) {
	out := map[string]any{}

	for i := uint64(0); info == cborIndefinite || i < arg; i++ {
		if info == cborIndefinite && d.atBreak() {
			break
		}

		k, err := d.value()
		if err != nil {
			return nil, err
		}

		v, err := d.value()
		if err != nil {
			return nil, err
		}

		out[fmt.Sprint(k)] = v
	}

	return out, nil
}

func cborSimpleValue(info byte, arg uint64) (any, error) {
	switch info {
	case cborFalse:
		return false, nil
	case cborTrue:
		return true, nil
	case cborNull, cborUndefined:
		return nil, nil
	case cborInfo4:
		return float64(math.Float32frombits(uint32(arg))), nil //nolint:gosec // head read exactly 4 bytes
	case cborInfo8:
		return math.Float64frombits(arg), nil
	}

	return nil, fmt.Errorf("%w: %d", errCBORUnsupported, info)
}
