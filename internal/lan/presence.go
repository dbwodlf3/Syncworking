package lan

import (
	"encoding/binary"
	"strings"
	"time"
)

const PresenceLifetime = 25 * time.Second

const nearbyRecordName = "_syncworking._udp.local."
const dnsTXT = 16
const dnsIN = 1

// Use a shared mDNS TXT record for presence. There is no advertised project endpoint.
func EncodePresence(fields ...string) []byte {
	packet := make([]byte, 12)
	packet[2] = 0x84 // Response and authoritative answer.
	packet[7] = 1
	for _, label := range strings.Split(strings.TrimSuffix(nearbyRecordName, "."), ".") {
		packet = append(packet, byte(len(label)))
		packet = append(packet, label...)
	}
	packet = append(packet, 0)
	packet = binary.BigEndian.AppendUint16(packet, dnsTXT)
	packet = binary.BigEndian.AppendUint16(packet, dnsIN)
	packet = binary.BigEndian.AppendUint32(packet, uint32(PresenceLifetime.Seconds()))
	lengthOffset := len(packet)
	packet = append(packet, 0, 0)
	for _, field := range fields {
		packet = append(packet, byte(len(field)))
		packet = append(packet, field...)
	}
	binary.BigEndian.PutUint16(packet[lengthOffset:], uint16(len(packet)-lengthOffset-2))
	return packet
}

func ReadPresence(packet []byte, accept func([]string)) {
	if len(packet) < 12 || packet[2]&0xf8 != 0x80 || packet[3]&0x0f != 0 {
		return
	}
	offset := 12
	for range int(binary.BigEndian.Uint16(packet[4:6])) {
		_, next, ok := readNearbyDNSName(packet, offset)
		if !ok || next+4 > len(packet) {
			return
		}
		offset = next + 4
	}
	for range int(binary.BigEndian.Uint16(packet[6:8])) {
		name, next, ok := readNearbyDNSName(packet, offset)
		if !ok || next+10 > len(packet) {
			return
		}
		end := next + 10 + int(binary.BigEndian.Uint16(packet[next+8:]))
		if end > len(packet) {
			return
		}
		if strings.EqualFold(name, nearbyRecordName) && binary.BigEndian.Uint16(packet[next:]) == dnsTXT &&
			binary.BigEndian.Uint16(packet[next+2:])&0x7fff == dnsIN &&
			binary.BigEndian.Uint32(packet[next+4:]) > 0 {
			var fields []string
			for data := packet[next+10 : end]; len(data) > 0; {
				length := int(data[0])
				if length >= len(data) || len(fields) == 5 {
					fields = nil
					break
				}
				fields = append(fields, string(data[1:1+length]))
				data = data[1+length:]
			}
			if len(fields) == 4 || len(fields) == 5 {
				accept(fields)
			}
		}
		offset = end
	}
}

func readNearbyDNSName(packet []byte, offset int) (string, int, bool) {
	var name strings.Builder
	next := 0
	for offset < len(packet) && name.Len() < 255 {
		length := int(packet[offset])
		switch {
		case length == 0:
			if next == 0 {
				next = offset + 1
			}
			return name.String(), next, true
		case length >= 192 && offset+1 < len(packet):
			target := (length&63)<<8 | int(packet[offset+1])
			if target >= offset {
				return "", 0, false
			}
			if next == 0 {
				next = offset + 2
			}
			offset = target
		case length <= 63 && offset+length < len(packet):
			name.Write(packet[offset+1 : offset+1+length])
			name.WriteByte('.')
			offset += 1 + length
		default:
			return "", 0, false
		}
	}
	return "", 0, false
}
