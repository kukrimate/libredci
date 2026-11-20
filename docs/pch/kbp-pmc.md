# Kaby Point PMC

The PMC of the Kaby Point PCH is an 8051 (an M8051EW core). Its code is in
mask ROM; the CSME's `bup` module loads a patch for it at boot (below). Its
debug TAP is `pch.left.leg_par.pmc` (see [kbp.md](kbp.md#pmc)); the thread
`pmc` (architecture `mc8051`, see [runctl/mc8051.md](../runctl/mc8051.md))
halts, resumes and steps it, sets breakpoints, and accesses its
registers, code, XDATA and internal RAM.

Tested on an OptiPlex 3050 Micro running Linux, where the PMC halts and
resumes without disturbing the platform.

## Core configuration

| Feature | Kaby Point PMC |
|---|---|
| on-chip triggers | 2: IR `0xa0` (also at `0xb0`) and `0xa1`; `0xa2` and `0xa3` keep no written value |
| EOR (TRAP_EN) | SFR `0xa2` |
| OCD configuration (IR `0x00`–`0x3f`) | `0x43` |
| internal RAM | 256 bytes; the upper 128 bytes are separate from the SFRs at the same direct addresses |
| trace unit | none: the trace address and frame registers keep no written value and read 0, and neither IR `0x65` nor a start-trace trigger sets status bit 5 |
| banking, SFR paging | none: SFRs `0x94`–`0x97` and `0xff` keep no written value; code and XDATA are 64 KiB each |
| patch unit | none at SFRs `0xa1`–`0xa5`: `0xa1` and `0xa3`–`0xa5` keep no written value and `0xa2` is the EOR |

The thread passes `mc8051.Config{Triggers: 2, EOR: 0xa2}`.

## Firmware

The code space is ROM from `0x0000` to `0xdfff`; `0xe000`–`0xffff` shows the
XDATA RAM at the same addresses (a write to XDATA `0xe000` appears at code
`0xe000`, one to XDATA `0xdfff` does not appear at code `0xdfff`). The reset
vector is `LJMP 0x0078`. XDATA holds hardware registers as well as RAM:
XDATA reads and writes reach them, and some have read-only bits.

The firmware idles in the 8051 idle mode at `0xcad: MOV A,PCON; JB
ACC.0,$-5` until an interrupt. GETPC therefore reads `0xcae` almost every
time, running or halted, and `0xcad` after a memory access; halts
elsewhere also occur. Breakpoints match only once an interrupt wakes the
core, for example in the handler at vector `0x33` (`LJMP 0x0831`).

## ROM patches

The CSME's bring-up module (`bup`) loads a patch into the PMC's RAM at
boot, and the PMC ROM installs it with its ROM patch slots.

bup (CSME 11) selects the patch by the PCH's device ID (`0xa28x` for Kaby
Point) from two built in, built Sep 7 2016 and Apr 29 2016, tried in that
order. A patch applies when its header matches the PMC revision (bits 15:8
of the PMC register `0x98`, `0x0a`), the stepping (bits 7:0, any) and the
32-bit word in PMC RAM at the patch base (`9`). bup reads the patch base
from bits 13:0 of the PMC register `0x90` and needs bit 31 clear, copies
the image there, sets bit 0 of register `0x94`, waits for the byte at
base + `0x18` to be non-zero and clears it, and finally sets bit 31 of
`0x94`. Without a matching patch it sets bits 0 and 3 of `0x94`.

The PMC ROM keeps the patch at a fixed address, `0xf280` (in the RAM the
code space shows). At start-up it writes `9` to `0xf280` and publishes the
patch address: XDATA register `0x373` gets bits 13:6 of it (`0xca`), and
bit 0 of XDATA `0x37c` is set when the address is `0xffff` (no patch
area), which another path of the ROM publishes. `0x373 × 64` is `0x3280`,
the patch address's bits 13:0, as bup reads them from register `0x90`;
that `0x373` and `0x37c` bit 0 are bup's register `0x90` is untested.
Header fields are offsets from `0xf280`; 16-bit fields are big endian:

| Offset | Field | Sep 2016 patch |
|---|---|---|
| `0x00` | PMC revision | `0x0a` |
| `0x01`–`0x02` | stepping range | `0x00`–`0xff` |
| `0x03`–`0x04` | range of the RAM word at the base | `9`–`9` |
| `0x06` | size | `0x00b0` |
| `0x08` | offset of the task-table records | `0x0019` |
| `0x0a` | code the ROM calls when it installs the patch | `RET` |
| `0x0d` | offset of the ROM patch list | `0x007f` |
| `0x0f` | offset of a data block copied to XDATA `0xe616` and applied like the ROM patch list | `0` (none) |
| `0x11` | length of that block (at most `0x13f`) | `0` |
| `0x15` | patch version | `2` (Apr 2016: `1`) |
| `0x18` | done byte (bup polls it) | `0` |
| `0x1e` | build date, as text | `Sep 07 2016 09:23:49` |

Task-table records are 5 bytes, `1`, index, flag, address (high, low),
ended by an index of `0xff`; the ROM writes the address and the flag into
its table at XDATA `0xed40 + 3 × index` (address high, low, flag). Both
Kaby Point patches have none.

A ROM patch list entry is 6 bytes: the ROM address to patch and the patch
code address (both little endian), then the offset of the next entry from
this one (big endian, 0 for the last). The ROM programs entry `n` into the
4-byte slot at XDATA `0x0720 + 4n` (ROM address, code address, little
endian) and sets bit `n` of the 16-bit slot mask at XDATA `0x0700`–`0x0701`
(big endian); it has 16 slots. Code reads through the debug unit return
`LJMP` to the code address at an enabled slot's ROM address; that the
core executes it is untested (breakpoints on the patch code did not hit
within 5 s while the firmware idled). The Sep 2016 patch has two:

| Slot | ROM address | ROM bytes | Patch code |
|---|---|---|---|
| 0 | `0x19fc` | `f1 d4 7d` | `0xf305` |
| 1 | `0xc8ca` | `40 05 12` | `0xf31d` |

Clearing the slot mask while the core is halted makes code reads return
the ROM bytes; set it back before resuming.

## Instruction survey

Scanning `0x00` into the 8-bit DR of each instruction in `0x40`–`0x7f`
while halted (one halt per instruction, with an arbitrary sequence buffer)
did this:

| IR | Effect |
|---|---|
| `0x40`–`0x47`, `0x50`–`0x57`, `0x60`–`0x67`, `0x6b` | none visible |
| `0x6a` | none visible (the core is halted again after one instruction) |
| `0x48`–`0x4f`, `0x58`–`0x5f` | SeqRun set (status `0x4d`) and stays set |
| `0x68` | resume |
| `0x69` | halt |
| `0x6c`–`0x6f` | SeqRun set, DebugReq and DebugAck clear (`0x41`); stays set |
| `0x70` | as `0x6c`; GETPC then reads `0x0001` |
| `0x71`–`0x7b` | status `0x09` (DebugReq without DebugAck); the core resumes |
| `0x7c`–`0x7f` | SeqRun set (`0x41` or `0x49`); stays set |

A SeqRun that stays set ends in the watchdog power-off.

## Soft reset

After a soft reset (IR `0x70`) and a resume, the firmware waits for bit 0
of XDATA `0x000c` (at `0xb320`), and the platform powers off about a
minute later.

## Watchdog

The platform powers off when the PMC makes no progress for about 30 s:
halted (with the host cores and the CSME running or halted), or with a
sequence stuck in SeqRun. Resuming the core for 2 s between halts of 20 s
avoids it. Halting the PMC in the first seconds after power-on, while the
platform boots, also ended in a power-off. Keep each halt inside the
budget and resume between them. The shell resumes the PMC when it exits
but does not limit how long the PMC stays halted. Reading the whole code
space takes about 40 s, so read it in 4 KiB parts (about 2.5 s each) with
a resume between them.

## Open questions

* SFR `0xe8` reads `0xff`; what it is is unknown.
* Neither the ROM nor the Kaby Point patches write the done byte at
  `0xf298` by its address; what sets it is unknown.
* What XDATA `0x0710` (reads `1`) does is unknown.
* Which code calls the ROM routines that install a patch (`0x94fb`,
  `0xaff6`) is unknown: they are reached through indirect jumps.
