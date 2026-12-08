// Minimal protobuf wire codec for the Feishu pbbp2.Frame envelope.
package feishu

import (
	"bytes"
	"encoding/binary"
	"errors"
	"unicode/utf8"
)

const MaxFramePayload = 1 << 20
const maxFrameHeaders = 128

var errFrame = errors.New("invalid or oversized Feishu frame")

type Header struct{ Key, Value string }

type Frame struct {
	SeqID, LogID                 uint64
	Service, Method              int32
	Headers                      []Header
	PayloadEncoding, PayloadType string
	Payload                      []byte
	LogIDNew                     string
}

type CallbackResponse struct {
	Code    int               `json:"code"`
	Headers map[string]string `json:"headers"`
	Data    []byte            `json:"data"`
}

func (f Frame) Header(key string) string {
	for _, h := range f.Headers {
		if h.Key == key {
			return h.Value
		}
	}
	return ""
}

func (f *Frame) SetHeader(key, val string) {
	for i := range f.Headers {
		if f.Headers[i].Key == key {
			f.Headers[i].Value = val
			return
		}
	}
	f.Headers = append(f.Headers, Header{key, val})
}

func appendField[T ~string | ~[]byte](out []byte, tag byte, value T) []byte {
	out = append(out, tag)
	out = binary.AppendUvarint(out, uint64(len(value)))
	return append(out, value...)
}

func (f Frame) MarshalBinary() ([]byte, error) {
	if len(f.Headers) > maxFrameHeaders {
		return nil, errFrame
	}
	var out []byte
	for i, n := range []uint64{f.SeqID, f.LogID, uint64(f.Service), uint64(f.Method)} {
		out = binary.AppendUvarint(append(out, byte((i+1)<<3)), n)
	}
	for _, h := range f.Headers {
		if len(h.Key) > MaxFramePayload-len(out) || len(h.Value) > MaxFramePayload-len(out)-len(h.Key) ||
			!utf8.ValidString(h.Key) || !utf8.ValidString(h.Value) {
			return nil, errFrame
		}
		header := appendField(nil, 10, h.Key)
		header = appendField(header, 18, h.Value)
		out = appendField(out, 42, header)
	}
	for i, s := range []string{f.PayloadEncoding, f.PayloadType} {
		if len(s) > MaxFramePayload-len(out) || !utf8.ValidString(s) {
			return nil, errFrame
		}
		if s != "" {
			out = appendField(out, byte((i+6)<<3|2), s)
		}
	}
	if len(f.Payload) > MaxFramePayload-len(out) {
		return nil, errFrame
	}
	if f.Payload != nil {
		out = appendField(out, 66, f.Payload)
	}
	if len(f.LogIDNew) > MaxFramePayload-len(out) || !utf8.ValidString(f.LogIDNew) {
		return nil, errFrame
	}
	if f.LogIDNew != "" {
		out = appendField(out, 74, f.LogIDNew)
	}
	if len(out) > MaxFramePayload {
		return nil, errFrame
	}
	return out, nil
}

type protoField struct {
	id, wire, number uint64
	data             []byte
}

// Consume one complete field, including unknown fields of supported wire types.
func nextField(buf *[]byte) (protoField, error) {
	b := *buf
	tag, n := binary.Uvarint(b)
	f := protoField{id: tag >> 3, wire: tag & 7}
	if n <= 0 || f.id == 0 || f.id >= 1<<29 {
		return f, errFrame
	}
	b = b[n:]
	var size uint64
	switch f.wire {
	case 0:
		f.number, n = binary.Uvarint(b)
		if n <= 0 {
			return f, errFrame
		}
		b = b[n:]
	case 1:
		size = 8
	case 2:
		size, n = binary.Uvarint(b)
		if n <= 0 {
			return f, errFrame
		}
		b = b[n:]
	case 5:
		size = 4
	default:
		return f, errFrame
	}
	if size > uint64(len(b)) {
		return f, errFrame
	}
	f.data = b[:size]
	*buf = b[size:]
	return f, nil
}

func readHeader(b []byte) (Header, error) {
	var h Header
	for len(b) > 0 {
		f, err := nextField(&b)
		if err != nil {
			return h, err
		}
		if f.id != 1 && f.id != 2 {
			continue
		}
		if f.wire != 2 || !utf8.Valid(f.data) {
			return h, errFrame
		}
		if f.id == 1 {
			h.Key = string(f.data)
		} else {
			h.Value = string(f.data)
		}
	}
	return h, nil
}

func (f *Frame) UnmarshalBinary(b []byte) error {
	if len(b) == 0 || len(b) > MaxFramePayload {
		return errFrame
	}
	var v Frame
	// Proto3 writers may omit a zero scalar. The encoder always includes
	// the four scalars required by the official proto2 descriptor.
	for len(b) > 0 {
		x, err := nextField(&b)
		if err != nil {
			return err
		}
		switch {
		case x.id <= 4:
			if x.wire != 0 {
				return errFrame
			}
		case x.id <= 9:
			if x.wire != 2 {
				return errFrame
			}
		}
		if (x.id == 6 || x.id == 7 || x.id == 9) && !utf8.Valid(x.data) {
			return errFrame
		}
		switch x.id {
		case 1:
			v.SeqID = x.number
		case 2:
			v.LogID = x.number
		case 3:
			v.Service = int32(x.number)
		case 4:
			v.Method = int32(x.number)
		case 5:
			if len(v.Headers) >= maxFrameHeaders {
				return errFrame
			}
			h, err := readHeader(x.data)
			if err != nil {
				return err
			}
			v.Headers = append(v.Headers, h)
		case 6:
			v.PayloadEncoding = string(x.data)
		case 7:
			v.PayloadType = string(x.data)
		case 8:
			v.Payload = bytes.Clone(x.data)
		case 9:
			v.LogIDNew = string(x.data)
		}
	}
	*f = v
	return nil
}
