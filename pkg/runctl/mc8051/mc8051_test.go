// SPDX-License-Identifier: GPL-2.0-only

package mc8051

import (
	"slices"
	"testing"
)

// The sequence builders produce the words used on a Kaby Point PMC.
func TestSequences(t *testing.T) {
	for _, c := range []struct {
		name string
		got  []uint16
		want []uint16
	}{
		{"read direct", seqReadDirect(0x83), []uint16{0x00e5, 0x1483, 0x0074, 0x3100}},
		{"write direct", seqWriteDirect(0xf0, 0x5a), []uint16{0x0075, 0x00f0, 0x005a, 0x2000}},
		{"read indirect", seqReadIndirect(0xfe),
			[]uint16{0x00e8, 0x1478, 0x18fe, 0x00e6, 0x0074, 0x1100, 0x0078, 0x2200}},
		{"write indirect", seqWriteIndirect(0xfe, 0x5a),
			[]uint16{0x00e8, 0x1478, 0x18fe, 0x0076, 0x005a, 0x0074, 0x0100, 0x0078, 0x2200}},
		{"write xdata", seqWriteXData(0x0325, 0x5a),
			[]uint16{0x00e5, 0x1483, 0x00e5, 0x1882, 0x0090, 0x1c03, 0x0025, 0x0074, 0x005a,
				0x00f0, 0x0074, 0x0100, 0x0090, 0x0200, 0x2300}},
		{"block xdata", seqBlockXData(0x0300),
			[]uint16{0x00e5, 0x1483, 0x00e5, 0x1882, 0x0090, 0x1c03, 0x2000, 0x00e0, 0x00a3,
				0x3000, 0x0074, 0x0100, 0x0090, 0x0200, 0x2300}},
		{"set pc", seqSetPC(0x0831), []uint16{0x0002, 0x0008, 0x2031}},
		{"block code", seqBlockCode(0x0cad),
			[]uint16{0x00e5, 0x1483, 0x00e5, 0x1882, 0x0090, 0x1c0c, 0x20ad, 0x00e4, 0x0093,
				0x00a3, 0x3000, 0x0074, 0x0100, 0x0090, 0x0200, 0x2300}},
	} {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s: %#04x, want %#04x", c.name, c.got, c.want)
		}
	}
	if seqBlockXData(0)[xdataBody] != 0x00e0 || seqBlockXData(0)[xdataRestore] != 0x0074 ||
		seqBlockCode(0)[codeBody] != 0x00e4 || seqBlockCode(0)[codeRestore] != 0x0074 {
		t.Error("block slots do not match the sequences")
	}
}

func TestSplit(t *testing.T) {
	for _, c := range []struct {
		addr uint64
		n    int
		ok   bool
	}{
		{SpaceCode + 0xfff0, 0x10, true},
		{SpaceCode + 0xfff0, 0x11, false},
		{SpaceXData + 0x0325, 1, true},
		{SpaceIData + 0xff, 1, true},
		{SpaceDirect + 0xff, 2, false},
		{0x4000000, 1, false},
	} {
		if _, _, err := split(c.addr, c.n); (err == nil) != c.ok {
			t.Errorf("split(%#x, %d): %v", c.addr, c.n, err)
		}
	}
}

// Trigger values used on a Kaby Point PMC.
func TestTrigger(t *testing.T) {
	for _, c := range []struct {
		addr uint64
		kind string
		want uint64
		ok   bool
	}{
		{SpaceCode + 0x0844, "x", 0x8010000844, true},
		{SpaceXData + 0x0320, "r", 0xa110000320, true},
		{SpaceXData + 0x0320, "w", 0xb110000320, true},
		{SpaceDirect + 0x39, "w", 0xd110000039, true},
		{SpaceIData + 0xfe, "r", 0xc1100000fe, true},
		{SpaceDirect + 0xa8, "r", 0xe1100000a8, true},
		{SpaceDirect + 0xa8, "w", 0xf1100000a8, true},
		{SpaceCode + 0x0844, "rw", 0, false},
		{SpaceXData + 0x0320, "x", 0, false},
	} {
		got, err := trigger(c.addr, c.kind, 1)
		if (err == nil) != c.ok || got != c.want {
			t.Errorf("trigger(%#x, %q) = %#x, %v; want %#x", c.addr, c.kind, got, err, c.want)
		}
	}
	if a, ok := trapAddr(0x8010000844); !ok || a != 0x844 {
		t.Errorf("trapAddr(0x8010000844) = %#x, %v", a, ok)
	}
	if _, ok := trapAddr(0xb110000320); ok {
		t.Error("trapAddr accepts a data breakpoint")
	}
	if _, err := trigger(SpaceCode, "x", 2); err == nil {
		t.Error("trigger with length 2 accepted")
	}
}
