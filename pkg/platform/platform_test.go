// SPDX-License-Identifier: GPL-2.0-only

package platform

import "testing"

func TestIdentify(t *testing.T) {
	for _, c := range []struct {
		list   []*Chip
		idcode uint32
		want   string
	}{
		{PCHs, 0x9a506013, "spt"}, // SPT-LP C1
		{PCHs, 0x0a507013, ""},    // SPT-H
		{PCHs, 0x0e79a013, "kbp"}, // KBP A0
		{CPUs, 0x9a76d013, "skl"}, // KBL-S B0
		{CPUs, 0xaa76d013, "skl"}, // KBL-R Y0
		{CPUs, 0xba76d013, "skl"}, // CFL-S B0
		{CPUs, 0, ""},
	} {
		got := ""
		if chip := Identify(c.list, c.idcode); chip != nil {
			got = chip.Name
		}
		if got != c.want {
			t.Errorf("Identify(%#08x) = %q, want %q", c.idcode, got, c.want)
		}
	}
}

func TestNewPartial(t *testing.T) {
	cpu, _ := Find(CPUs, "skl")
	p := New(nil, cpu)
	if p.Name != "skl" || len(p.Chains) != 1 || p.Chains[0].Index != 1 || p.CSR == nil {
		t.Errorf("New(nil, skl) = %s, chains %v, CSR %v", p.Name, p.Chains, p.CSR)
	}
	if _, ok := p.TAP("pch"); ok {
		t.Error("New(nil, skl) has a pch TAP")
	}
}
