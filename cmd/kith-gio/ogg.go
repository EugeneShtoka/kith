//go:build gio

package main

import (
	"encoding/binary"
	"errors"
)

// Android's MediaRecorder writes Ogg Opus with each page's granule position one packet
// short: the time its sound starts, where it is to be the time it ends (RFC 7845, 4).
// WhatsApp's app refuses such a file ("something is wrong with the audio file"), so the
// recording is packed again here, its sound untouched.

// oggPagePackets is how many packets a page holds, about what WhatsApp's own notes do.
const oggPagePackets = 20

const (
	oggHeader = 27 // a page's bytes before its segment table
	oggFirst  = 2  // the flag of a stream's first page
	oggLast   = 4  // and of its last
)

var errNotOgg = errors.New("the recording is not whole Ogg Opus")

// repackOpus is data, one Ogg Opus stream, with its pages' granule positions counted
// from the packets themselves.
func repackOpus(data []byte) ([]byte, error) {
	packets, serial, err := oggPackets(data)
	if err != nil {
		return nil, err
	}
	if len(packets) < 3 || string(packets[0][:min(8, len(packets[0]))]) != "OpusHead" {
		return nil, errNotOgg
	}
	out := oggPage(nil, oggFirst, 0, serial, 0, packets[:1])
	out = oggPage(out, 0, 0, serial, 1, packets[1:2])
	granule := uint64(0)
	for seq, rest := uint32(2), packets[2:]; len(rest) > 0; seq++ {
		n, segments := 0, 0
		for n < len(rest) && n < oggPagePackets && segments+len(rest[n])/255+1 <= 255 {
			segments += len(rest[n])/255 + 1
			granule += opusSamples(rest[n])
			n++
		}
		if n == 0 { // no Opus packet is this long
			return nil, errNotOgg
		}
		flags := byte(0)
		if n == len(rest) {
			flags = oggLast
		}
		out = oggPage(out, flags, granule, serial, seq, rest[:n])
		rest = rest[n:]
	}
	return out, nil
}

// oggPackets is the packets of data's pages, and the stream's serial number.
func oggPackets(data []byte) (packets [][]byte, serial uint32, err error) {
	var packet []byte
	for len(data) > 0 {
		if len(data) < oggHeader || string(data[:4]) != "OggS" || len(data) < oggHeader+int(data[26]) {
			return nil, 0, errNotOgg
		}
		serial = binary.LittleEndian.Uint32(data[14:])
		table := data[oggHeader : oggHeader+int(data[26])]
		data = data[oggHeader+len(table):]
		for _, size := range table {
			if len(data) < int(size) {
				return nil, 0, errNotOgg
			}
			packet, data = append(packet, data[:size]...), data[size:]
			if size < 255 { // the packet's last segment
				packets, packet = append(packets, packet), nil
			}
		}
	}
	if len(packet) > 0 {
		return nil, 0, errNotOgg
	}
	return packets, serial, nil
}

// oggPage appends a page of whole packets to out.
func oggPage(out []byte, flags byte, granule uint64, serial, seq uint32, packets [][]byte) []byte {
	start := len(out)
	out = append(out, 'O', 'g', 'g', 'S', 0, flags)
	out = binary.LittleEndian.AppendUint64(out, granule)
	out = binary.LittleEndian.AppendUint32(out, serial)
	out = binary.LittleEndian.AppendUint32(out, seq)
	out = append(out, 0, 0, 0, 0, 0) // the checksum, then the table's length
	for _, p := range packets {
		for n := len(p); ; n -= 255 {
			out = append(out, byte(min(n, 255))) // #nosec G115 -- at most 255
			out[start+26]++
			if n < 255 {
				break
			}
		}
	}
	for _, p := range packets {
		out = append(out, p...)
	}
	binary.LittleEndian.PutUint32(out[start+22:], oggSum(out[start:]))
	return out
}

// oggSum is a page's checksum: CRC-32 with the usual polynomial, but neither reflected
// nor inverted, which hash/crc32 does not compute.
func oggSum(page []byte) uint32 {
	sum := uint32(0)
	for _, b := range page {
		sum ^= uint32(b) << 24
		for range 8 {
			top := sum >> 31
			sum = sum<<1 ^ top*0x04c11db7
		}
	}
	return sum
}

// opusSamples is how long packet's sound is, in samples at 48 kHz (RFC 6716, 3.1).
func opusSamples(packet []byte) uint64 {
	if len(packet) == 0 {
		return 0
	}
	config, frame := packet[0]>>3, uint64(0)
	switch {
	case config < 12: // SILK: 10, 20, 40 or 60 ms
		frame = [4]uint64{480, 960, 1920, 2880}[config%4]
	case config < 16: // hybrid: 10 or 20 ms
		frame = [2]uint64{480, 960}[config%2]
	default: // CELT: 2.5, 5, 10 or 20 ms
		frame = 120 << (config % 4)
	}
	switch packet[0] & 3 {
	case 0:
		return frame
	case 3:
		if len(packet) < 2 {
			return 0
		}
		return frame * uint64(packet[1]&0x3f)
	}
	return 2 * frame
}
