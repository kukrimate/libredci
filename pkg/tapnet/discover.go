// SPDX-License-Identifier: GPL-2.0-only

package tapnet

import (
	"fmt"
	"math/big"
	"slices"

	"libredci/pkg/jtag"
	"libredci/pkg/model"
)

// measureLen is the length of the scans that measure the chain.
const measureLen = 256

// highestBit returns the index of the highest bit of v equal to b in the
// low n bits, or -1.
func highestBit(v *big.Int, n int, b uint) int {
	for i := n - 1; i >= 0; i-- {
		if v.Bit(i) == b {
			return i
		}
	}
	return -1
}

// chainLen holds the scans that measure a chain's total IR length and, with
// every TAP in BYPASS, its DR length.
type chainLen struct{ ir, dr *jtag.Scan }

// measure emits the scans: an IR scan of ones after a single zero, which
// leaves every IR at all ones (BYPASS), then the same pattern through the
// BYPASS registers. The zero comes out after as many bits as the chain is
// long.
func measure(b *jtag.Builder) chainLen {
	in := ones(measureLen)
	in.SetBit(in, 0, 0)
	noCap := b.NoIRCapture
	b.NoIRCapture = false
	var m chainLen
	m.ir = b.IR(measureLen, in)
	b.NoIRCapture = noCap
	m.dr = b.DR(measureLen, in)
	b.Idle(4)
	return m
}

// lengths returns the measured IR and DR lengths; ok is false if TDO
// carried no ones (held low).
func (m chainLen) lengths() (ir, dr int, ok bool) {
	if m.ir.Out.Sign() == 0 || m.dr.Out.Sign() == 0 {
		return 0, 0, false
	}
	return highestBit(m.ir.Out, measureLen, 0), highestBit(m.dr.Out, measureLen, 0), true
}

func irSum(taps []*model.TAP) int {
	n := 0
	for _, t := range taps {
		n += t.IRLen
	}
	return n
}

// Splice is what setting select bits of a parent TAP added to the chain.
type Splice struct {
	Bit  int   // the probed select bit
	With []int // other select bits set together with it (known TAPs)
	// IRLen and DRLen are the IR bits and BYPASS bits the probed bit
	// added (beyond the TAPs at With). IRLen 0: nothing answered.
	IRLen, DRLen int
	// IRCapture is the IR capture value of what the probed bit added.
	IRCapture uint64
	// Stuck: TDO carried no ones while it was spliced in. StuckHigh: the
	// chain read shorter than without it, with only ones beyond the TAPs
	// on its TDO side (TDO held high).
	Stuck, StuckHigh bool
	// IDCode is the DR read with the IDCODE instruction, if read: only
	// when the bit added a single TAP with an IR of at least 4 bits.
	IDCode   uint32
	IDCodeOK bool
}

// ProbeSplice sets bit (and the select bits of the TAPs in with, which
// must be known TAPs on the same select register) in parent's select
// register, measures what that added to the chain, reads the added TAP's
// IDCODE with instruction idcodeIR, and removes it again. It returns an
// error if the chain is not back to the root TAP alone afterwards.
func (s *Session) ProbeSplice(parent *model.TAP, selectIR uint64, width, bit int, with []*model.TAP, idcodeIR uint64) (*Splice, error) {
	r := &Splice{Bit: bit}
	withBit := func(w *model.TAP) int {
		l := w.Via.(model.Spliced)
		return l.Bit - (l.Width - width)
	}
	for _, w := range with {
		r.With = append(r.With, withBit(w))
	}

	// First transaction: splice in the path to parent and the group, and
	// measure the chain before and after the group.
	b, err := s.enter(parent)
	if err != nil {
		return nil, err
	}
	c, undos, err := s.splicePath(b, parent.Path())
	if err != nil {
		return nil, err
	}
	pc, ok := c.(physical)
	if !ok {
		return nil, fmt.Errorf("tapnet: %s is not on the physical chain", parent.Name)
	}
	before := measure(b)
	mask := new(big.Int).SetBit(new(big.Int), bit, 1)
	for _, b := range r.With {
		mask.SetBit(mask, b, 1)
	}
	pc.loadIR(b, new(big.Int).SetUint64(selectIR))
	total, val, _ := pc.drLayout(width, mask)
	b.DR(total, val)
	b.Idle(4)
	after := measure(b)
	if err := s.run(parent.Chain, b); err != nil {
		return nil, err
	}
	ir0, dr0, ok := before.lengths()
	if !ok || ir0 != irSum(pc.taps) {
		return nil, fmt.Errorf("tapnet: chain to %s measures IR %d bits, model has %d", parent.Name, ir0, irSum(pc.taps))
	}

	// The group in chain order (TDI first): select bits ascending, the
	// probed TAP among the known ones.
	cand := &model.TAP{Name: fmt.Sprintf("%s.bit%d", parent.Name, bit), IRLen: 8}
	type member struct {
		t   *model.TAP
		bit int
	}
	members := []member{{cand, bit}}
	for _, w := range with {
		members = append(members, member{w, withBit(w)})
	}
	slices.SortFunc(members, func(a, b member) int { return a.bit - b.bit })
	var group []*model.TAP
	for _, m := range members {
		group = append(group, m.t)
	}
	withIR := irSum(with)

	ir1, dr1, ok := after.lengths()
	switch {
	case !ok:
		r.Stuck = true
	case ir1 < ir0 || dr1 < dr0:
		r.StuckHigh = true
	default:
		r.IRLen = ir1 - ir0 - withIR
		r.DRLen = dr1 - dr0 - len(with)
		if r.IRLen > 0 {
			cand.IRLen = r.IRLen
		}
		// IR capture bits of the candidate: below it on the TDO side are
		// the group members after it and the TAPs after the group.
		at := pc.target + 1
		ci := slices.Index(group, cand)
		off := irSum(group[ci+1:]) + irSum(pc.taps[at:])
		if r.IRLen > 0 {
			r.IRCapture = bits(after.ir.Out, off, r.IRLen).Uint64()
		}
	}

	// Second transaction: read the IDCODE, remove the group and the path,
	// and check that only the root is left.
	if err := s.Drv.SelectChain(parent.Chain); err != nil {
		return nil, err
	}
	b = jtag.NewBuilderInIdle()
	b.NoIRCapture = true
	at := pc.target + 1
	taps := slices.Insert(slices.Clone(pc.taps), at, group...)
	var idSc *jtag.Scan
	var idExt func(*big.Int) *big.Int
	if !r.Stuck && !r.StuckHigh && r.IRLen >= 4 && r.DRLen == 1 && idcodeIR != 0 {
		t := physical{taps: taps, target: at + slices.Index(group, cand)}
		t.loadIR(b, new(big.Int).SetUint64(idcodeIR))
		total, val, ext := t.drLayout(32, new(big.Int))
		idSc, idExt = b.DR(total, val), ext
		b.Idle(4)
	}
	rm := physical{taps: taps, target: pc.target}
	rm.loadIR(b, new(big.Int).SetUint64(selectIR))
	total, val, _ = rm.drLayout(width, new(big.Int))
	b.DR(total, val)
	unsplice(b, undos)
	final := measure(b)
	if err := s.run(parent.Chain, b); err != nil {
		return nil, err
	}
	if idSc != nil {
		r.IDCode, r.IDCodeOK = uint32(idExt(idSc.Out).Uint64()), true
	}
	root := parent.Path()[0]
	if irf, _, ok := final.lengths(); !ok || irf != root.IRLen {
		return r, fmt.Errorf("tapnet: chain not restored after probing %s bit %d (IR %d bits, want %d)", parent.Name, bit, irf, root.IRLen)
	}
	return r, nil
}

// DRLength measures the length of tap's DR at instruction ir,
// relative to its BYPASS register. The scans shift zeros into it.
func (s *Session) DRLength(tap *model.TAP, ir uint64) (int, error) {
	in := big.NewInt(1)
	var sel, byp *jtag.Scan
	err := s.Do(tap, func(o *Ops) {
		o.IR(ir)
		o.c.routeDR(o.b)
		sel = o.b.DR(measureLen, in)
		o.IR(ones(tap.IRLen).Uint64())
		o.c.routeDR(o.b)
		byp = o.b.DR(measureLen, in)
	})
	if err != nil {
		return 0, err
	}
	hs, hb := highestBit(sel.Out, measureLen, 1), highestBit(byp.Out, measureLen, 1)
	if hs < 0 || hb < 0 {
		return 0, fmt.Errorf("tapnet: %s: TDO carried no ones", tap.Name)
	}
	return hs - hb + 1, nil
}

// DiscoverConfig says how Discover walks a TAP network of select registers.
type DiscoverConfig struct {
	SelectIR uint64 // instruction of the select register
	IDCodeIR uint64 // instruction selecting IDCODE on found TAPs
	// Odd also probes odd select bits.
	Odd bool
	// Recurse says whether to probe below a found TAP with this IDCODE.
	Recurse func(idcode uint32) bool
}

// Found is one Discover result: a select register, or a probed bit of one.
type Found struct {
	Depth int
	Name  string
	// Width is set for a TAP whose select register was measured.
	Width int
	// Splice is set for a probed bit; Known is the model TAP at that bit.
	Splice *Splice
	Known  *model.TAP
}

// knownAt returns parent's model children on its select register selectIR,
// by select bit. A model width larger than the measured one shifts the bits
// down (the extra bits pass through).
func knownAt(parent *model.TAP, selectIR uint64, width int) map[int]*model.TAP {
	m := map[int]*model.TAP{}
	for _, c := range parent.Children {
		if l, ok := c.Via.(model.Spliced); ok && l.SelectIR == selectIR && l.Width >= width {
			m[l.Bit-(l.Width-width)] = c
		}
	}
	return m
}

// adopt adds a found TAP to the model below parent.
func (s *Session) adopt(parent *model.TAP, t *model.TAP) {
	parent.Children = append(parent.Children, t)
	s.Plat.Init()
}

// Discover measures parent's select register and probes each of its bits
// (the highest even bit first, as the parent's retime TAP, which then goes
// in together with every other bit), recursing below the TAPs cfg.Recurse
// accepts. TAPs it finds are added to the model. report is called for each
// select register and bit.
func (s *Session) Discover(parent *model.TAP, cfg DiscoverConfig, depth int, report func(Found)) error {
	w, err := s.DRLength(parent, cfg.SelectIR)
	if err != nil {
		return err
	}
	report(Found{Depth: depth, Name: parent.Name, Width: w})
	if w <= 1 {
		return nil
	}
	known := knownAt(parent, cfg.SelectIR, w)
	name := func(bit int) string {
		if k := known[bit]; k != nil {
			return k.Name
		}
		return fmt.Sprintf("%s.b%d", parent.Name, bit)
	}
	link := func(bit int, with ...string) model.Spliced {
		return model.Spliced{SelectIR: cfg.SelectIR, Width: w, Bit: bit, With: with}
	}

	var retime *model.TAP
	rbit := w - 2
	if rbit%2 != 0 {
		rbit = w - 1
	}
	if k := known[rbit]; k != nil && k.Name == parent.Name+".retime" {
		retime = k
	} else {
		sp, err := s.ProbeSplice(parent, cfg.SelectIR, w, rbit, nil, cfg.IDCodeIR)
		rname := name(rbit)
		if known[rbit] == nil {
			rname = parent.Name + ".retime"
		}
		if err != nil {
			report(Found{Depth: depth + 1, Name: rname, Splice: sp})
			return err
		}
		if !sp.Stuck && sp.IRLen > 0 && sp.DRLen == 1 && sp.IDCodeOK && sp.IDCode&1 == 1 {
			retime = known[rbit]
			if retime == nil {
				retime = &model.TAP{Name: parent.Name + ".retime", IRLen: sp.IRLen,
					IDCode: sp.IDCode, IDCodeIR: cfg.IDCodeIR, Optional: true, Via: link(rbit)}
				s.adopt(parent, retime)
			}
		}
		report(Found{Depth: depth + 1, Name: rname, Splice: sp, Known: known[rbit]})
	}
	step := 2
	if cfg.Odd {
		step = 1
	}
	for bit := 0; bit < w; bit += step {
		if retime != nil && bit == rbit {
			if known[bit] != nil {
				sp, err := s.ProbeSplice(parent, cfg.SelectIR, w, bit, nil, cfg.IDCodeIR)
				report(Found{Depth: depth + 1, Name: name(bit), Splice: sp, Known: known[bit]})
				if err != nil {
					return err
				}
			}
			continue
		}
		if bit == rbit && retime == nil && known[bit] == nil {
			continue // probed above
		}
		var with []*model.TAP
		var withNames []string
		if retime != nil {
			with, withNames = []*model.TAP{retime}, []string{retime.Name}
		}
		sp, err := s.ProbeSplice(parent, cfg.SelectIR, w, bit, with, cfg.IDCodeIR)
		report(Found{Depth: depth + 1, Name: name(bit), Splice: sp, Known: known[bit]})
		if err != nil {
			return err
		}
		if sp.Stuck || sp.StuckHigh || sp.IRLen <= 0 || sp.DRLen != 1 || !sp.IDCodeOK || sp.IDCode&1 == 0 {
			continue
		}
		t := known[bit]
		if t == nil {
			t = &model.TAP{Name: name(bit), IRLen: sp.IRLen, IDCode: sp.IDCode, IDCodeIR: cfg.IDCodeIR,
				Optional: true, Via: link(bit, withNames...)}
			s.adopt(parent, t)
		}
		if sp.IRLen != 8 || cfg.Recurse == nil || !cfg.Recurse(sp.IDCode) {
			continue
		}
		if err := s.Discover(t, cfg, depth+1, report); err != nil {
			return err
		}
	}
	return nil
}
