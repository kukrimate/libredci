// SPDX-License-Identifier: GPL-2.0-only

// Package mc8051 implements run control for 8051 microcontrollers with an
// M8051EW on-chip debug unit, such as the PMC of Kaby Point.
//
// The TAP reports its debug status in the IR capture. Halting, resuming
// and stepping are IR scans. While halted, registers and memory are accessed by stuffing 8051
// instructions into the debug unit's sequence buffer. See
// docs/runctl/mc8051.md.
package mc8051

import (
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"libredci/pkg/model"
	"libredci/pkg/runctl"
	"libredci/pkg/tapnet"
)

// TAP instructions.
const (
	irStatus = 0x50 // shifted to read the status; 8-bit DR: the result register
	irSeqGo  = 0x58 // run the sequence from the selected slot
	irResume = 0x68 // leave probe mode
	irHalt   = 0x69 // enter probe mode
	irStep   = 0x6a // execute one instruction
	irSeq    = 0x80 // | slot: select a slot; 0x80 also resets the write pointer
	irTrig   = 0xa0 // | n: 40-bit DR: trigger n
	irPC     = 0xd0 // 24-bit DR: GETPC
)

// Status bits (IR capture). Bits 1:0 read 0b01; halted is bits 2:0 = 0b101.
const (
	stDebugAck     = 1 << 2
	stDebugReq     = 1 << 3
	stTraceWrapped = 1 << 4
	stTraceRun     = 1 << 5
	stSeqRun       = 1 << 6 // command sequence running
	stTrigBrk      = 1 << 7 // trigger breakpoint, or break-in
)

// Sequence words are control<<8 | byte. Control bits:
const (
	cEnd   = 0x2000 // the sequence ends after this word
	cStore = 0x1000 // store A into the slot in bits 11:10 (0: the result)
)

// st stores A (as of one word before) into slot n: 0 is the result
// register, 1-3 are scratch.
func st(n int) uint16 { return cStore | uint16(n)<<10 }

// ld replaces the word's byte with scratch slot n (1-3).
func ld(n int) uint16 { return uint16(n) << 8 }

// 8051 opcodes and SFRs.
const (
	opNOP       = 0x00
	opLJMP      = 0x02
	opINCDPTR   = 0xa3
	opMOVCADPTR = 0x93 // MOVC A,@A+DPTR
	opMOVDPTR   = 0x90 // MOV DPTR,#imm16
	opMOVXRd    = 0xe0 // MOVX A,@DPTR
	opMOVXWr    = 0xf0 // MOVX @DPTR,A
	opCLRA      = 0xe4
	opMOVADir   = 0xe5 // MOV A,direct
	opMOVAImm   = 0x74 // MOV A,#imm
	opMOVDirImm = 0x75 // MOV direct,#imm
	opMOVAR0    = 0xe8 // MOV A,R0
	opMOVR0Imm  = 0x78 // MOV R0,#imm
	opMOVAAtR0  = 0xe6 // MOV A,@R0
	opMOVAtR0I  = 0x76 // MOV @R0,#imm

	sfrSP  = 0x81
	sfrDPL = 0x82
	sfrDPH = 0x83
	sfrPSW = 0xd0
	sfrA   = 0xe0
	sfrB   = 0xf0
)

// Memory spaces, selected by bits 31:24 of a ReadMemory/WriteMemory
// address.
const (
	SpaceCode   = 0x0000000 // program memory (read only)
	SpaceXData  = 0x1000000 // external data memory (MOVX)
	SpaceIData  = 0x2000000 // internal RAM, indirect (0x00-0xff)
	SpaceDirect = 0x3000000 // direct addresses: lower RAM and SFRs (0x00-0xff)
)

var errUnsupported = errors.New("mc8051: not supported")

// timeout bounds waiting for a halt or a sequence; haltRetry is the
// interval between halt requests.
const (
	timeout   = 500 * time.Millisecond
	haltRetry = 20 * time.Millisecond
)

var _ runctl.Debugger = (*Thread)(nil)

func halted(st uint64) bool { return st&7 == 1|stDebugAck }

func init() {
	runctl.Register("mc8051", func(s *tapnet.Session, tap *model.TAP, th model.Thread) (runctl.Thread, error) {
		t := &Thread{s: s, tap: tap, name: th.Name}
		if th.Config != nil {
			c, ok := th.Config.(Config)
			if !ok {
				return nil, fmt.Errorf("mc8051: %s: configuration %T is not an mc8051.Config", th.Name, th.Config)
			}
			t.cfg = c
		}
		return t, nil
	})
}

// Config describes how an M8051EW core is configured (model.Thread.Config).
type Config struct {
	Triggers int  // on-chip triggers (0-4)
	EOR      byte // SFR address of the Extended Operation register; 0 if unknown
}

// Thread is an 8051 core reached through its debug TAP.
type Thread struct {
	s    *tapnet.Session
	tap  *model.TAP
	name string
	cfg  Config
	// newPC is a PC written while halted; GETPC reads the old value until
	// the core executes.
	newPC *uint64
	// trapDirty: a trigger was cleared while the core ran, TRAP_EN is
	// updated on the next resume or step.
	trapDirty bool
}

func (t *Thread) Name() string { return t.name }

// Status returns the debug status: the IR capture while shifting IR 0x50.
func (t *Thread) Status() (uint64, error) { return t.s.IRCapture(t.tap, irStatus) }

// Halted reports DebugAck with a valid status.
func (t *Thread) Halted() (bool, error) {
	st, err := t.Status()
	return halted(st), err
}

func (t *Thread) pc() (uint64, error) {
	if t.newPC != nil {
		return *t.newPC, nil
	}
	v, err := t.s.IRDR(t.tap, irPC, 24, new(big.Int))
	if err != nil {
		return 0, err
	}
	return v.Uint64(), nil
}

func (t *Thread) stop(reason string) (runctl.StopInfo, error) {
	pc, err := t.pc()
	if err != nil {
		return runctl.StopInfo{}, err
	}
	return runctl.StopInfo{PC: pc, Reason: reason}, nil
}

// Halt requests probe mode, repeating the request until DebugAck is set.
func (t *Thread) Halt() (runctl.StopInfo, error) {
	t.newPC = nil
	var st uint64
	var err error
	for deadline := time.Now().Add(timeout); ; time.Sleep(haltRetry) {
		if st, err = t.s.IRCapture(t.tap, irHalt); err != nil {
			return runctl.StopInfo{}, err
		}
		if halted(st) || time.Now().After(deadline) {
			break
		}
	}
	if !halted(st) {
		return runctl.StopInfo{}, fmt.Errorf("mc8051: %s did not halt (status %#x)", t.name, st)
	}
	reason := "halt request"
	if err := t.untrap(&reason); err != nil {
		return runctl.StopInfo{}, err
	}
	return t.stop(fmt.Sprintf("%s (status %#x)", reason, st))
}

// Resume leaves probe mode and checks that the core ran: it runs, or a
// breakpoint has already halted it again. From a breakpoint address it
// first steps over the breakpoint.
func (t *Thread) Resume() error {
	if err := t.updateTrapEn(); err != nil {
		return err
	}
	if t.newPC != nil {
		if _, err := t.stepOver(); err != nil {
			return err
		}
	}
	t.newPC = nil
	if _, err := t.s.IRCapture(t.tap, irResume); err != nil {
		return err
	}
	st, err := t.Status()
	if err != nil {
		return err
	}
	if halted(st) && st&stTrigBrk == 0 && t.trapped() == nil {
		return fmt.Errorf("mc8051: %s did not resume (status %#x)", t.name, st)
	}
	return nil
}

// Step executes one instruction and waits for the core to halt again.
func (t *Thread) Step() (runctl.StopInfo, error) {
	if err := t.updateTrapEn(); err != nil {
		return runctl.StopInfo{}, err
	}
	stepped, err := t.stepOver()
	if err != nil {
		return runctl.StopInfo{}, err
	}
	if !stepped {
		t.newPC = nil
		if _, err := t.s.IRCapture(t.tap, irStep); err != nil {
			return runctl.StopInfo{}, err
		}
	}
	si, stopped, err := t.wait(timeout, !stepped)
	if err != nil {
		return si, err
	}
	if !stopped {
		return si, fmt.Errorf("mc8051: %s did not stop after a step", t.name)
	}
	if !strings.HasPrefix(si.Reason, "breakpoint") {
		si.Reason = "step"
	}
	return si, nil
}

// stepOver steps with the breakpoint disarmed when the PC was set to an
// execution breakpoint's address, and reports whether it stepped.
func (t *Thread) stepOver() (bool, error) {
	if t.newPC == nil {
		return false, nil
	}
	pc := *t.newPC
	trigs, err := t.triggers()
	if err != nil {
		return false, err
	}
	for slot, v := range trigs {
		if a, ok := trapAddr(v); !ok || a != pc {
			continue
		}
		if err := t.writeTrigger(slot, 0); err != nil {
			return false, err
		}
		t.newPC = nil
		if _, err := t.s.IRCapture(t.tap, irStep); err != nil {
			return false, err
		}
		for deadline := time.Now().Add(timeout); ; {
			h, err := t.Halted()
			if err != nil {
				return false, err
			}
			if h {
				break
			}
			if time.Now().After(deadline) {
				return false, fmt.Errorf("mc8051: %s did not stop after a step", t.name)
			}
		}
		return true, t.writeTrigger(slot, v)
	}
	return false, nil
}

// Wait polls the status until the core is halted or timeout expires. A
// halt on an execution breakpoint sets the PC back to the breakpoint.
func (t *Thread) Wait(timeout time.Duration) (runctl.StopInfo, bool, error) {
	return t.wait(timeout, true)
}

func (t *Thread) wait(timeout time.Duration, untrap bool) (runctl.StopInfo, bool, error) {
	for deadline := time.Now().Add(timeout); ; {
		st, err := t.Status()
		if err != nil {
			return runctl.StopInfo{}, false, err
		}
		if halted(st) {
			reason := "halted"
			if st&stTrigBrk != 0 {
				reason = "breakpoint"
			} else if untrap {
				if err := t.untrap(&reason); err != nil {
					return runctl.StopInfo{}, true, err
				}
			}
			si, err := t.stop(fmt.Sprintf("%s (status %#x)", reason, st))
			return si, true, err
		}
		if time.Now().After(deadline) {
			return runctl.StopInfo{}, false, nil
		}
	}
}

// Triggers: mode<<32 | flag<<24 | data<<20 | bank<<16 | addr. Mode bit 7
// activates the trigger, bits 6:5 select the space, bit 4 writes rather
// than reads, bit 0 asserts DebugReq (halts the core); with mode bits 3:0
// clear the trigger stuffs a TRAP (0xa5) instead, which halts the core
// before the instruction when TRAP_EN is set. Flag bit 4 enables the
// address compare.
const (
	trigActive  = 0x80 << 32
	trigDbgReq  = 0x01 << 32
	trigWrite   = 0x10 << 32
	trigCode    = 0 << 37
	trigXData   = 1 << 37
	trigIData   = 2 << 37
	trigDirect  = 3 << 37
	trigAddrCmp = 0x10 << 24

	trapEn = 0x10 // Extended Operation register: opcode 0xa5 is TRAP
)

// trigger returns the trigger value for a breakpoint (see SetBreakpoint).
func trigger(addr uint64, kind string, length int) (uint64, error) {
	if length != 1 {
		return 0, fmt.Errorf("mc8051: breakpoint length %d: only 1 is supported", length)
	}
	space, off, err := split(addr, 1)
	if err != nil {
		return 0, err
	}
	var access uint64
	switch {
	case kind == "x" && space == SpaceCode:
		return trigActive | trigCode | trigAddrCmp | off, nil
	case kind != "r" && kind != "w":
		return 0, fmt.Errorf("mc8051: no %q breakpoint at %#x", kind, addr)
	case space == SpaceXData:
		access = trigXData
	case space == SpaceDirect && off >= 0x80:
		access = trigDirect
	case space == SpaceIData || space == SpaceDirect:
		access = trigIData
	default:
		return 0, fmt.Errorf("mc8051: no %q breakpoint at %#x", kind, addr)
	}
	if kind == "w" {
		access |= trigWrite
	}
	return trigActive | trigDbgReq | access | trigAddrCmp | off, nil
}

// trapAddr returns the address of an execution (TRAP) breakpoint.
func trapAddr(v uint64) (uint64, bool) {
	const mask = 0xff<<32 | trigAddrCmp
	return v & 0xffff, v&mask == trigActive|trigAddrCmp
}

// triggers reads the triggers, writing each value back.
func (t *Thread) triggers() ([]uint64, error) {
	vs := make([]uint64, t.cfg.Triggers)
	for slot := range vs {
		v, err := t.s.IRDR(t.tap, irTrig|uint64(slot), 40, new(big.Int))
		if err != nil {
			return vs, err
		}
		if _, err := t.s.IRDR(t.tap, irTrig|uint64(slot), 40, v); err != nil {
			return vs, err
		}
		vs[slot] = v.Uint64()
	}
	return vs, nil
}

// untrap sets the PC back to an execution breakpoint the core halted on,
// and sets *reason to "breakpoint".
func (t *Thread) untrap(reason *string) error {
	pc := t.trapped()
	if pc == nil {
		return nil
	}
	if _, err := t.exec(seqSetPC(uint16(*pc))); err != nil {
		return err
	}
	t.newPC = pc
	*reason = "breakpoint"
	return nil
}

// trapped returns the breakpoint address when the core halted on a TRAP:
// GETPC is then one past an execution breakpoint.
func (t *Thread) trapped() *uint64 {
	if t.newPC != nil {
		return nil
	}
	pc, err := t.pc()
	if err != nil {
		return nil
	}
	trigs, err := t.triggers()
	if err != nil {
		return nil
	}
	for _, v := range trigs {
		if a, ok := trapAddr(v); ok && a+1 == pc {
			return &a
		}
	}
	return nil
}

func (t *Thread) writeTrigger(slot int, v uint64) error {
	if slot < 0 || slot >= t.cfg.Triggers {
		return fmt.Errorf("mc8051: %s: no breakpoint slot %d (%d triggers)", t.name, slot, t.cfg.Triggers)
	}
	_, err := t.s.IRDR(t.tap, irTrig|uint64(slot), 40, new(big.Int).SetUint64(v))
	return err
}

// setTrapEn sets TRAP_EN while an execution breakpoint is armed and clears
// it otherwise. The core must be halted.
func (t *Thread) setTrapEn() error {
	t.trapDirty = false
	trigs, err := t.triggers()
	if err != nil {
		return err
	}
	var want byte
	for _, v := range trigs {
		if _, ok := trapAddr(v); ok {
			want = trapEn
		}
	}
	if t.cfg.EOR == 0 {
		if want != 0 {
			return fmt.Errorf("mc8051: %s: execution breakpoints need the EOR address", t.name)
		}
		return nil
	}
	eor, err := t.readDirect(t.cfg.EOR)
	if err != nil || eor&trapEn == want {
		return err
	}
	return t.writeDirect(t.cfg.EOR, eor&^trapEn|want)
}

// updateTrapEn applies a pending TRAP_EN update on a halted core.
func (t *Thread) updateTrapEn() error {
	if !t.trapDirty {
		return nil
	}
	h, err := t.Halted()
	if err != nil || !h {
		return err
	}
	return t.setTrapEn()
}

// SetBreakpoint arms a trigger while the core is halted. kind is "x"
// (execution, code space), "r" or "w" (read or write: XDATA, internal RAM,
// or an SFR at direct addresses from 0x80); length is 1. The core halts
// before the instruction at an execution breakpoint, with TRAP_EN set
// while one is armed, and after the instruction following a data access.
func (t *Thread) SetBreakpoint(slot int, addr uint64, kind string, length int) error {
	v, err := trigger(addr, kind, length)
	if err != nil {
		return err
	}
	if _, ok := trapAddr(v); ok && t.cfg.EOR == 0 {
		return fmt.Errorf("mc8051: %s: execution breakpoints need the EOR address", t.name)
	}
	if h, err := t.Halted(); err != nil || !h {
		if err == nil {
			err = fmt.Errorf("mc8051: %s is not halted", t.name)
		}
		return err
	}
	if _, ok := trapAddr(v); ok {
		eor, err := t.readDirect(t.cfg.EOR)
		if err != nil {
			return err
		}
		if err := t.writeDirect(t.cfg.EOR, eor|trapEn); err != nil {
			return err
		}
	}
	if err := t.writeTrigger(slot, v); err != nil {
		return err
	}
	return t.setTrapEn()
}

// ClearBreakpoint disarms a trigger. On a running core TRAP_EN is updated
// when the core next resumes or steps.
func (t *Thread) ClearBreakpoint(slot int) error {
	if err := t.writeTrigger(slot, 0); err != nil {
		return err
	}
	h, err := t.Halted()
	if err != nil {
		return err
	}
	if !h {
		t.trapDirty = true
		return nil
	}
	return t.setTrapEn()
}

// seqStatus waits for SeqRun to clear and returns the status.
func (t *Thread) seqStatus() (uint64, error) {
	for deadline := time.Now().Add(timeout); ; {
		st, err := t.Status()
		if err != nil {
			return 0, err
		}
		if st&stSeqRun == 0 {
			return st, nil
		}
		if time.Now().After(deadline) {
			return st, fmt.Errorf("mc8051: %s: sequence still running (status %#x)", t.name, st)
		}
	}
}

// load writes a sequence into the buffer from slot 0. The core must be
// halted.
func (t *Thread) load(words []uint16) error {
	if len(words) > 16 {
		panic("mc8051: sequence longer than 16 words")
	}
	st, err := t.seqStatus()
	if err != nil {
		return err
	}
	if !halted(st) {
		return fmt.Errorf("mc8051: %s is not halted (status %#x)", t.name, st)
	}
	return t.s.Do(t.tap, func(o *tapnet.Ops) {
		o.IR(irSeq)
		for _, w := range words {
			o.DR(16, new(big.Int).SetUint64(uint64(w)))
		}
	})
}

// run executes the loaded sequence from slot and returns the result
// register.
func (t *Thread) run(slot int) (byte, error) {
	err := t.s.Do(t.tap, func(o *tapnet.Ops) {
		o.IR(irSeq | uint64(slot))
		o.IR(irSeqGo)
	})
	if err != nil {
		return 0, err
	}
	if _, err := t.seqStatus(); err != nil {
		return 0, err
	}
	v, err := t.s.IRDR(t.tap, irStatus, 8, new(big.Int))
	if err != nil {
		return 0, err
	}
	return byte(v.Uint64()), nil
}

// exec loads words and runs them from slot 0.
func (t *Thread) exec(words []uint16) (byte, error) {
	if err := t.load(words); err != nil {
		return 0, err
	}
	return t.run(0)
}

// Sequences. A store sees A as it was before the previous word's
// instruction completed, so a store of an instruction's result comes at
// least one word after it. Every sequence restores A, R0 and DPTR through
// the scratch slots.

func seqReadDirect(d byte) []uint16 {
	return []uint16{opMOVADir, st(1) | uint16(d), opMOVAImm, cEnd | st(0) | ld(1)}
}

func seqWriteDirect(d, v byte) []uint16 {
	return []uint16{opMOVDirImm, uint16(d), uint16(v), cEnd | opNOP}
}

func seqReadIndirect(a byte) []uint16 {
	return []uint16{
		opMOVAR0, st(1) | opMOVR0Imm, st(2) | uint16(a), opMOVAAtR0,
		opMOVAImm, st(0) | ld(1), opMOVR0Imm, cEnd | ld(2),
	}
}

func seqWriteIndirect(a, v byte) []uint16 {
	return []uint16{
		opMOVAR0, st(1) | opMOVR0Imm, st(2) | uint16(a), opMOVAtR0I, uint16(v),
		opMOVAImm, ld(1), opMOVR0Imm, cEnd | ld(2),
	}
}

// saveDPTR saves A, DPH and DPL into scratch 1-3 and loads DPTR with addr;
// end marks the last word as the end of the sequence.
func saveDPTR(addr uint16, end uint16) []uint16 {
	return []uint16{
		opMOVADir, st(1) | sfrDPH, opMOVADir, st(2) | sfrDPL,
		opMOVDPTR, st(3) | addr>>8, end | addr&0xff,
	}
}

// restoreAll restores A and DPTR from scratch 1-3.
var restoreAll = []uint16{opMOVAImm, ld(1), opMOVDPTR, ld(2), cEnd | ld(3)}

func seqWriteXData(addr uint16, v byte) []uint16 {
	s := saveDPTR(addr, 0)
	s = append(s, opMOVAImm, uint16(v), opMOVXWr)
	return append(s, restoreAll...)
}

// Block reads: slot 0 saves the registers and loads DPTR, the body slot
// returns one byte and increments DPTR, the restore slot ends the access.
const (
	xdataBody, xdataRestore = 7, 10
	codeBody, codeRestore   = 7, 11
)

func seqBlockXData(addr uint16) []uint16 {
	s := saveDPTR(addr, cEnd)
	s = append(s, opMOVXRd, opINCDPTR, cEnd|st(0)|opNOP)
	return append(s, restoreAll...)
}

func seqBlockCode(addr uint16) []uint16 {
	s := saveDPTR(addr, cEnd)
	s = append(s, opCLRA, opMOVCADPTR, opINCDPTR, cEnd|st(0)|opNOP)
	return append(s, restoreAll...)
}

func (t *Thread) readDirect(d byte) (byte, error) { return t.exec(seqReadDirect(d)) }

func (t *Thread) writeDirect(d, v byte) error {
	_, err := t.exec(seqWriteDirect(d, v))
	return err
}

func (t *Thread) readBlock(seq []uint16, body, restore int, buf []byte) error {
	if err := t.load(seq); err != nil {
		return err
	}
	if _, err := t.run(0); err != nil {
		return err
	}
	for i := range buf {
		v, err := t.run(body)
		if err != nil {
			return err
		}
		buf[i] = v
	}
	_, err := t.run(restore)
	return err
}

// split checks an access and returns its space and offset.
func split(addr uint64, n int) (space, off uint64, err error) {
	space, off = addr&^0xffffff, addr&0xffffff
	size := uint64(0x100)
	switch space {
	case SpaceCode, SpaceXData:
		size = 0x10000
	case SpaceIData, SpaceDirect:
	default:
		return 0, 0, fmt.Errorf("mc8051: no memory space at %#x", addr)
	}
	if off+uint64(n) > size {
		return 0, 0, fmt.Errorf("mc8051: %#x+%#x is outside the %#x-byte space", addr, n, size)
	}
	return space, off, nil
}

// ReadMemory reads a memory space (see SpaceCode etc.).
func (t *Thread) ReadMemory(addr uint64, buf []byte) error {
	space, off, err := split(addr, len(buf))
	if err != nil || len(buf) == 0 {
		return err
	}
	switch space {
	case SpaceCode:
		return t.readBlock(seqBlockCode(uint16(off)), codeBody, codeRestore, buf)
	case SpaceXData:
		return t.readBlock(seqBlockXData(uint16(off)), xdataBody, xdataRestore, buf)
	}
	for i := range buf {
		a := byte(off) + byte(i)
		var v byte
		if space == SpaceIData && a >= 0x80 {
			v, err = t.exec(seqReadIndirect(a))
		} else {
			v, err = t.readDirect(a)
		}
		if err != nil {
			return err
		}
		buf[i] = v
	}
	return nil
}

// WriteMemory writes external data, internal RAM or direct addresses.
func (t *Thread) WriteMemory(addr uint64, buf []byte) error {
	space, off, err := split(addr, len(buf))
	if err != nil {
		return err
	}
	if space == SpaceCode {
		return fmt.Errorf("mc8051: code writes: %w", errUnsupported)
	}
	for i, v := range buf {
		switch {
		case space == SpaceXData:
			_, err = t.exec(seqWriteXData(uint16(off)+uint16(i), v))
		case space == SpaceIData && byte(off)+byte(i) >= 0x80:
			_, err = t.exec(seqWriteIndirect(byte(off)+byte(i), v))
		default:
			err = t.writeDirect(byte(off)+byte(i), v)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

var sfrRegs = map[string]byte{"a": sfrA, "b": sfrB, "psw": sfrPSW, "sp": sfrSP, "dpl": sfrDPL, "dph": sfrDPH}

func (t *Thread) Registers() []string {
	return []string{"pc", "status", "a", "b", "psw", "sp", "dpl", "dph",
		"r0", "r1", "r2", "r3", "r4", "r5", "r6", "r7"}
}

// regAddr returns the direct address of a register: an SFR, or Rn in the
// bank PSW selects.
func (t *Thread) regAddr(name string) (byte, error) {
	if a, ok := sfrRegs[name]; ok {
		return a, nil
	}
	if len(name) == 2 && name[0] == 'r' && name[1] >= '0' && name[1] <= '7' {
		psw, err := t.readDirect(sfrPSW)
		if err != nil {
			return 0, err
		}
		return psw&0x18 + name[1] - '0', nil
	}
	return 0, fmt.Errorf("mc8051: no register %q", name)
}

func (t *Thread) ReadRegister(name string) (uint64, error) {
	switch name {
	case "pc":
		return t.pc()
	case "status":
		return t.Status()
	}
	a, err := t.regAddr(name)
	if err != nil {
		return 0, err
	}
	v, err := t.readDirect(a)
	return uint64(v), err
}

func (t *Thread) ReadRegisters(names []string) ([]uint64, error) {
	vs := make([]uint64, len(names))
	for i, n := range names {
		v, err := t.ReadRegister(n)
		if err != nil {
			return nil, err
		}
		vs[i] = v
	}
	return vs, nil
}

func seqSetPC(pc uint16) []uint16 { return []uint16{opLJMP, pc >> 8, cEnd | pc&0xff} }

// WriteRegister writes the 16-bit pc or an 8-bit register; status is read
// only.
func (t *Thread) WriteRegister(name string, v uint64) error {
	switch name {
	case "status":
		return fmt.Errorf("mc8051: writing %s: %w", name, errUnsupported)
	case "pc":
		if v > 0xffff {
			return fmt.Errorf("mc8051: pc %#x is above 64 KiB", v)
		}
		if _, err := t.exec(seqSetPC(uint16(v))); err != nil {
			return err
		}
		t.newPC = &v
		return nil
	}
	if v > 0xff {
		return fmt.Errorf("mc8051: %s is 8 bits", name)
	}
	a, err := t.regAddr(name)
	if err != nil {
		return err
	}
	return t.writeDirect(a, byte(v))
}

func (t *Thread) IORead(uint16, int) (uint32, error) { return 0, errUnsupported }
func (t *Thread) IOWrite(uint16, int, uint32) error  { return errUnsupported }
