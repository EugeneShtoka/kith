//go:build gio

package main

import (
	"bytes"
	"encoding/binary"
	"slices"
	"testing"
)

// A recording as Android writes it, each packet on a page timed by its start, comes out
// with the same packets, each page timed by its end, its checksum right and the last
// marked; bytes that are not whole Ogg Opus are refused.
func TestARecordingIsTimedByItsPacketsEnds(t *testing.T) {
	packets := [][]byte{append([]byte("OpusHead"), 1, 1, 56, 1, 0x80, 0xbb, 0, 0, 0, 0, 0), []byte("OpusTags\x00\x00\x00\x00\x00\x00\x00\x00")}
	for i := range 50 {
		p := bytes.Repeat([]byte{byte(i)}, []int{3, 100, 255, 600}[i%4])
		p[0] = 15 << 3 // hybrid, one frame of 20 ms
		packets = append(packets, p)
	}
	var android []byte
	for i, p := range packets {
		android = oggPage(android, 0, uint64(max(0, i-2))*960, 7, uint32(i), [][]byte{p})
	}
	out, err := repackOpus(android)
	if err != nil {
		t.Fatal(err)
	}
	got, serial, err := oggPackets(out)
	if err != nil || serial != 7 || !slices.EqualFunc(got, packets, bytes.Equal) {
		t.Fatalf("%d packets of stream %d (%v), want the %d of stream 7 as they were", len(got), serial, err, len(packets))
	}
	var granules []uint64
	var flags []byte
	for page := out; len(page) > 0; {
		size := oggHeader + int(page[26])
		for _, n := range page[oggHeader:size] {
			size += int(n)
		}
		granules, flags = append(granules, binary.LittleEndian.Uint64(page[6:])), append(flags, page[5])
		page = page[size:]
	}
	if want := []uint64{0, 0, 20 * 960, 40 * 960, 50 * 960}; !slices.Equal(granules, want) {
		t.Errorf("granules %v, want %v", granules, want)
	}
	if want := []byte{oggFirst, 0, 0, 0, oggLast}; !slices.Equal(flags, want) {
		t.Errorf("flags %v, want %v", flags, want)
	}
	for _, bad := range [][]byte{nil, []byte("not ogg"), android[:len(android)-1]} {
		if _, err := repackOpus(bad); err == nil {
			t.Errorf("%d broken bytes were packed", len(bad))
		}
	}
}

// The checksum is Ogg's: this page is from a real encoder.
func TestAPagesChecksumIsOggs(t *testing.T) {
	page := []byte("OggS\x00\x02\x00\x00\x00\x00\x00\x00\x00\x00\xc6#{2\x00\x00\x00\x00\x00\x00\x00\x00\x01\x13OpusHead\x01\x018\x01\x80\xbb\x00\x00\x00\x00\x00")
	if got := oggSum(page); got != 0x45bac0cc {
		t.Errorf("checksum %#x, want 0x45bac0cc", got)
	}
}
