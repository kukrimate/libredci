# Kaby Point PCH

`pkg/pch/kbp` describes chain 0 of a Kaby Point (200-series) PCH. See
[model.md](../model.md) for links, registers and preconditions.

## TAPs

Root `pch`: 8-bit IR, IDCODE `0x?e79a013` (IR `0x02`). All children have 8-bit
IRs and IDCODE instruction `0x0c` (the ISH core TAP: `0x02`), and are
spliced through select instruction `0x11`.

| TAP | Parent | Select bit / width | IDCODE |
|---|---|---|---|
| `pch.master` | `pch` | 0 / 16, with `retime` | `0x02080001` |
| `pch.master.tpsb` | `pch.master` | 2 / 24, with `retime` | `0x00082003` (see below) |
| `pch.master.npk` | `pch.master` | 6 / 24, with `retime` | `0x00082007` (see below) |
| `pch.master.retime` | `pch.master` | 22 / 24 | `0x00082017` |
| `pch.left` | `pch` | 2 / 16, with `retime` | `0x02080003` |
| `pch.left.leg_par` | `pch.left` | 0 / 14, with `retime` | `0x02086101` |
| `pch.left.leg_par.pmc` | `pch.left.leg_par` | 0 / 12, with `retime` | none: PMC debug TAP (see [kbp-pmc.md](kbp-pmc.md)) |
| `pch.left.leg_par.retime` | `pch.left.leg_par` | 10 / 12 | `0x0008600b` |
| `pch.left.retime` | `pch.left` | 12 / 14 | `0x0008610d` |
| `pch.right` | `pch` | 4 / 16, with `retime` | `0x02080005` |
| `pch.bottom` | `pch` | 6 / 16, with `retime` | `0x02080007` |
| `pch.top` | `pch` | 8 / 16, with `retime` | `0x02080009` |
| `pch.top.csme_par` | `pch.top` | 0 / 14 | `0x0208c401` |
| `pch.top.csme_par.csme` | `pch.top.csme_par` | 2 / 14 | `0x0808c001`: CSME core TAP |
| `pch.top.csme_par.retime` | `pch.top.csme_par` | 12 / 14 | `0x0008c00b` |
| `pch.top.ish_par` | `pch.top` | 4 / 14, with `retime` | `0x0208c405` |
| `pch.top.ish_par.ish` | `pch.top.ish_par` | 0 / 12, with `retime` | `0x38289013`: ISH core TAP |
| `pch.top.ish_par.retime` | `pch.top.ish_par` | 10 / 12 | `0x0008c20b` |
| `pch.top.retime` | `pch.top` | 12 / 14 | `0x0008c40d` |
| `pch.agg` | `pch` | 10 / 16, with `retime` | `0x0008000b` |
| `pch.fusectrl` | `pch` | 12 / 16, with `retime` | `0x0008400d` |
| `pch.retime` | `pch` | 14 / 16 | `0x0008000f` |

"With `retime`": the TAP is spliced in together with its parent's retime
TAP (`<parent>.retime`). Unlike Sunrise Point, the root has no TDO hold
to release.

On an OptiPlex 3050 Micro (DCI enabled, Red Unlock), every TAP reads its
IDCODE, with these conditions:

* `pch.master.tpsb` and `pch.master.npk` read 0 unless host firmware
  enables the Trace Hub, as on Sunrise Point-LP ([spt.md](spt.md#taps)).
* `pch.top.ish_par.ish` reads 0 while the descriptor's ISH disable strap
  (PCH strap offset `0x118`, bit 7) is set. With it clear and the ISH PCI
  device enabled by host firmware, it reads `0x28289013` (version 2) with
  no ISH firmware in the ME region; the ISH then runs in its boot ROM.

The CSME, ISH and CPU cores halt and resume on that board.

## PMC

The PMC is an 8051. Its debug TAP, `pch.left.leg_par.pmc`, is the TAP at bit
0 of the first partition of the left region, found by splicing in every
select bit. Its partition, `pch.left.leg_par`, is the legacy partition
(PARLEG). Its DR at `0x0c`, `0x02` and `0x01` is 8 bits and reads `0x43`, so
the model has no IDCODE for it. The thread `pmc` (architecture `mc8051`)
debugs it; the PMC, its firmware and its patches are described in
[kbp-pmc.md](kbp-pmc.md).

## Sideband

`kbp.TPSB` is `pch.master.tpsb`, a generation 2.0 TAP2IOSFSB (see
[ip/iosfsb.md](../ip/iosfsb.md)).

## Unmodelled TAPs

The chain has many more TAPs than this model describes: see
[discover.md](../discover.md#kaby-point).
