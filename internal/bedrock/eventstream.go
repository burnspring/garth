package bedrock

import (
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
)

// streamMeter reads the AWS event stream ConverseStream answers with, as it
// passes through, and keeps the usage from its "metadata" event.
//
// A message is: total length (4), headers length (4), prelude CRC (4),
// headers, payload, message CRC (4). A header is a name length (1), the
// name, a value type (1) and the value; ":event-type" is a string (type 7:
// a 2-byte length, then the bytes).
type streamMeter struct {
	buf []byte
	u   Usage
}

const maxEvent = 16 << 20

func (s *streamMeter) Write(p []byte) (int, error) {
	s.buf = append(s.buf, p...)
	for len(s.buf) >= 12 {
		total := int(binary.BigEndian.Uint32(s.buf[0:4]))
		if total < 16 || total > maxEvent {
			s.buf = nil // not an event stream; stop metering, keep passing bytes
			return len(p), nil
		}
		if len(s.buf) < total {
			break
		}
		s.message(s.buf[:total])
		s.buf = s.buf[total:]
	}
	return len(p), nil
}

func (s *streamMeter) message(m []byte) {
	hlen := int(binary.BigEndian.Uint32(m[4:8]))
	if crc32.ChecksumIEEE(m[:8]) != binary.BigEndian.Uint32(m[8:12]) || 12+hlen+4 > len(m) {
		return
	}
	headers := headerMap(m[12 : 12+hlen])
	if headers[":event-type"] != "metadata" {
		return
	}
	var v struct {
		Usage bedrockUsage `json:"usage"`
	}
	if json.Unmarshal(m[12+hlen:len(m)-4], &v) == nil {
		s.u = v.Usage.toUsage()
	}
}

// headerMap reads the string headers, skipping the rest.
func headerMap(b []byte) map[string]string {
	out := map[string]string{}
	for len(b) > 0 {
		n := int(b[0])
		if 1+n+1 > len(b) {
			return out
		}
		name := string(b[1 : 1+n])
		typ := b[1+n]
		b = b[2+n:]
		var size int
		switch typ {
		case 0, 1: // true, false
		case 2:
			size = 1
		case 3:
			size = 2
		case 4:
			size = 4
		case 5, 8:
			size = 8
		case 9:
			size = 16
		case 6, 7: // bytes, string
			if len(b) < 2 {
				return out
			}
			size = int(binary.BigEndian.Uint16(b[:2]))
			b = b[2:]
			if size > len(b) {
				return out
			}
			if typ == 7 {
				out[name] = string(b[:size])
			}
		default:
			return out
		}
		if size > len(b) {
			return out
		}
		b = b[size:]
	}
	return out
}

func (s *streamMeter) usage() Usage { return s.u }

// encodeEvent builds one event-stream message (tests, and the fake Bedrock).
func encodeEvent(eventType string, payload []byte) []byte {
	var h []byte
	for _, kv := range [][2]string{{":event-type", eventType}, {":content-type", "application/json"}, {":message-type", "event"}} {
		h = append(h, byte(len(kv[0])))
		h = append(h, kv[0]...)
		h = append(h, 7)
		h = binary.BigEndian.AppendUint16(h, uint16(len(kv[1])))
		h = append(h, kv[1]...)
	}
	total := 12 + len(h) + len(payload) + 4
	m := binary.BigEndian.AppendUint32(nil, uint32(total))
	m = binary.BigEndian.AppendUint32(m, uint32(len(h)))
	m = binary.BigEndian.AppendUint32(m, crc32.ChecksumIEEE(m[:8]))
	m = append(m, h...)
	m = append(m, payload...)
	return binary.BigEndian.AppendUint32(m, crc32.ChecksumIEEE(m))
}
