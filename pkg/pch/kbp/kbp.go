// SPDX-License-Identifier: GPL-2.0-only

// Package kbp describes the JTAG chain of a Kaby Point (200-series) PCH.
//
// docs/pch/kbp.md describes the TAP network.
package kbp

import (
	"libredci/pkg/ip/iosfsb"
	"libredci/pkg/model"
	"libredci/pkg/runctl/mc8051"
)

// TPSB is the PCH's TAP-to-sideband bridge, a generation 2.0 TAP2IOSFSB.
var TPSB = iosfsb.Bridge{TAP: "pch.master.tpsb", Legacy: true}

func f(name string, hi, lo int) model.Field { return model.Field{Name: name, Lo: lo, Hi: hi} }
func bit(name string, b int) model.Field    { return model.Field{Name: name, Lo: b, Hi: b} }

// tap is a PCH TAP below the root with an 8-bit IR, spliced in through its
// parent's select register 0x11 (width bits) by setting bit. with names
// the TAPs spliced in together with it.
func tap(name string, idcode uint32, width, bit int, optional bool, with []string, children ...*model.TAP) *model.TAP {
	return &model.TAP{
		Name: name, IRLen: 8, IDCode: idcode, IDCodeIR: 0x0c, Optional: optional,
		Via:      model.Spliced{SelectIR: 0x11, Width: width, Bit: bit, With: with},
		Children: children,
	}
}

func retimed(parent string) []string { return []string{parent + ".retime"} }

func pch() *model.TAP {
	tpsb := tap(TPSB.TAP, 0x00082003, 24, 2, true, retimed("pch.master"))
	tpsb.Registers = iosfsb.Registers()

	csme := tap("pch.top.csme_par.csme", 0x0808c001, 14, 2, false, nil)
	csme.Threads = []model.Thread{{Name: "csme", Arch: "lakemont"}}

	// The PMC's debug TAP has no IDCODE: its DR at 0x0c is 8 bits.
	pmc := tap("pch.left.leg_par.pmc", 0, 12, 0, false, retimed("pch.left.leg_par"))
	pmc.IDCodeIR = 0
	// The PMC is an M8051EW with two triggers and its EOR at SFR 0xa2.
	pmc.Threads = []model.Thread{{Name: "pmc", Arch: "mc8051",
		Config: mc8051.Config{Triggers: 2, EOR: 0xa2}}}

	ish := tap("pch.top.ish_par.ish", 0x38289013, 12, 0, true, retimed("pch.top.ish_par"))
	ish.IDCodeIR = 0x02
	ish.Threads = []model.Thread{{Name: "ish", Arch: "lakemont"}}

	return &model.TAP{
		Name: "pch", IRLen: 8, IDCode: 0x0e79a013, IDCodeIR: 0x02,
		Registers: []*model.Register{
			{Name: "idcode", IR: 0x02, Bits: 32, Access: model.ReadOnly, Fields: []model.Field{
				bit("one", 0), f("manufacturer", 11, 1), f("part", 27, 12), f("version", 31, 28)}},
		},
		Children: []*model.TAP{
			tap("pch.master", 0x02080001, 16, 0, false, retimed("pch"),
				tpsb,
				tap("pch.master.npk", 0x00082007, 24, 6, true, retimed("pch.master")),
				tap("pch.master.retime", 0x00082017, 24, 22, false, nil),
			),
			tap("pch.left", 0x02080003, 16, 2, false, retimed("pch"),
				tap("pch.left.leg_par", 0x02086101, 14, 0, false, retimed("pch.left"),
					pmc,
					tap("pch.left.leg_par.retime", 0x0008600b, 12, 10, false, nil),
				),
				tap("pch.left.retime", 0x0008610d, 14, 12, false, nil),
			),
			tap("pch.right", 0x02080005, 16, 4, false, retimed("pch")),
			tap("pch.bottom", 0x02080007, 16, 6, false, retimed("pch")),
			tap("pch.top", 0x02080009, 16, 8, false, retimed("pch"),
				tap("pch.top.csme_par", 0x0208c401, 14, 0, false, nil,
					csme,
					tap("pch.top.csme_par.retime", 0x0008c00b, 14, 12, false, nil),
				),
				tap("pch.top.ish_par", 0x0208c405, 14, 4, false, retimed("pch.top"),
					ish,
					tap("pch.top.ish_par.retime", 0x0008c20b, 12, 10, false, nil),
				),
				tap("pch.top.retime", 0x0008c40d, 14, 12, false, nil),
			),
			tap("pch.agg", 0x0008000b, 16, 10, false, retimed("pch")),
			tap("pch.fusectrl", 0x0008400d, 16, 12, false, retimed("pch")),
			tap("pch.retime", 0x0008000f, 16, 14, false, nil),
		},
	}
}

// Chip returns a fresh description of the PCH's chain.
func Chip() model.Chip { return model.Chip{Root: pch()} }
