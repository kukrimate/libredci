# TAP discovery

`dcitool -discover TAP` walks the cluster-TAP select registers below a
modelled TAP and lists what answers, including TAPs the model does not
have. `pkg/tapnet/discover.go` implements it.

```
dcitool -pch kbp -cpu none -discover pch
dcitool -pch kbp -cpu none -discover pch.top -discover-odd
```

## Method

For a TAP with a select register (instruction `0x11`):

1. **Width.** The DR length at `0x11`, less the length at BYPASS, from a
   single one shifted through zeros.
2. **Retime.** The highest even bit is probed first; if a single TAP with
   an IDCODE answers there, it is taken as the TAP's retime and set
   together with every other bit.
3. **Each even bit** (`-discover-odd`: every bit), in its own pair of
   transactions:
   * splice in the path to the parent, measure the chain's IR length (an
     IR scan of ones after a single zero, which leaves every IR at BYPASS)
     and its DR length in BYPASS;
   * set the bit (and the retime's), measure again: the difference is the
     IR and the number of TAPs the bit added, and the IR capture of the
     added TAP is taken from the IR scan;
   * if it added one TAP of at least 4 IR bits, read its DR at the IDCODE
     instruction (`0x0c`);
   * clear the bit, splice the path out, and check that the chain is the
     root TAP alone again.
4. **Recursion** below TAPs whose IDCODE has `0x2` in bits 27:24 (regions
   and partitions). TAPs found are added to the session's model.

Finally it reads the DR of every TAP found at the IEEE IDCODE instruction
`0x02`, with its length. Core TAPs (CSME, ISH) answer there with a JEDEC
IDCODE; fabric TAPs have BYPASS there.

A slot that holds TDO low (no ones come back) is listed as such; so is one
that holds it high (the chain reads shorter, with only ones beyond the TAPs
on its TDO side). Empty slots also hold TDO low, so an empty slot and an
unpowered TAP look the same.

The probe writes only select registers and BYPASS, and the DR at `0x0c`
and `0x02` of the TAPs it finds (with zeros).

## Kaby Point

On an OptiPlex 3050 Micro (Kaby Point A0, Linux running) the walk from
`pch` finds 66 TAPs with an IDCODE behind 27 select registers; the model
([pch/kbp.md](pch/kbp.md)) has 19.

| Level | Select register | Children |
|---|---|---|
| `pch` | 16 bits | master, left, right, bottom, top, agg, fusectrl, retime (bit 14) |
| `pch.master` | 24 bits | 5 IP TAPs (bits 0, 2, 6, 8, 10), bit 12 holds TDO high, retime (22) |
| `pch.left`, `.right`, `.bottom`, `.top` | 14 bits | 5, 6, 5, 5 partitions (even bits from 0), retime (12) |
| partitions | 12 bits | IP TAPs at even bits 0–8, retime (10) |

* Partition IDCODEs count up with the select bit within a region: left
  `0x020861xx`, right `0x020882xx`, bottom `0x0208a3xx`, top `0x0208c4xx`.
  IP TAP IDCODEs are `0x0008` + a partition code + the select bit + 1
  (left `60`–`62`, bottom `a0`–`a3`, top `c0`–`c2`).
* The CSME partition's select register is 12 bits; the model's bits 2 and 12
  of 14 are bits 0 and 10 of 12, and work because the extra bits shift
  through.
* Each child slot is two bits. Setting the odd bit of a slot that holds a
  TAP adds the TAP's IR but no DR bit; with the retime's slot it removes
  the retime. No TAPs are reachable at odd bits.
* Nothing below any partition of the right region, nor below left 6 and 8,
  bottom 4 and 8, top 6 and 8: every slot holds TDO low.
* Not 8-bit IRs: `pch.left.b2` bits 0 and 2 (5 bits, `0x04086101`,
  `0x04086103`), `pch.top.b2` bit 0 (9 bits, `0x0008c101`).
* `pch.left.b0` bit 0 reads `0x00000043` at `0x0c`; its DR at `0x0c`, `0x02`
  and `0x01` is 8 bits with that value. At `0xd0` (GETPC) its DR is 24 bits
  and has read `0x000cae` and `0x000435`.
* At `0x02` only the CSME and ISH cores answer (`0x28289013`); the ISH
  core reads `0x0808c201` at `0x0c`.

## Kaby Lake

The uncore has link-status registers for more endpoints than CBos and cores,
each at the third IR of a group of four; the first two would be the
endpoint's IR and DR select, as for the CBos: cbogt `0x123`, gt `0x127`, mc
`0x12b`, imph `0x12f`, pegl `0x133`, pegr `0x137`, dmil `0x13b`, dmir
`0x13f`, de `0x143`, edc `0x147`, edram `0x14b`, ejunc `0x14f`, eflow
`0x153`, sancomp `0x16b`, ringcomp `0x16f`, pegltap `0x187`. Their layout is
the CBo one shifted by a `dummy_lo` field of 1 to 9 bits.

On a Kaby Lake-S B0 2-core (same board):

* cbogt, de, dmil, dmir, imph and mc exist with power good; the others do
  not (gt under Linux at idle).
* cbogt: 8-bit IR, DR pad 8 (its `dummy_lo`), IDCODE (`0x02`)
  `0x0a691013`.
* de, dmil, dmir, imph: the DR at their DR select is 3 bits in BYPASS (mc
  4), not `dummy_lo` + 1. IDCODE reads with an 8-bit IR at `0x02` or
  `0x0c` return 0. The DR at the IR select instruction reads 0 for every
  endpoint (also the CBos), so it does not show the IR length.

## Future possibilities

* Identify the `pch.left.b0` bit 0 TAP: sample `0xd0` across power-state
  changes (S0ix/S3, wake), compare with the PMC firmware's code; if it is
  the PMC's 8051 debug TAP, port 8051 run control (probe mode `0x69`/`0x68`,
  status in the IR capture).
* Power up the gated domains (right region; left 6/8, bottom 4/8, top 6/8)
  and walk them again: devices enabled in firmware, D0, links up.
* The non-8-bit TAPs (5 and 9 bits) and the TAP holding TDO high at
  `pch.master` bit 12.
* Name the partitions: compare IDCODE partition codes with the newer PCHs'
  data, and with which partitions go dark when a function is disabled.
* CPU endpoints de, dmil, dmir, imph, mc: their IR length and pads, from
  other CPUs' data; gt with the GPU active; the rest on parts that have
  them (eDRAM, PEG).
* Other chips: the same walk on Sunrise Point-LP (T480), and for virtual
  chains, a walk of the uncore's link-status registers instead of select
  registers.
* Add the confirmed TAPs to `pkg/pch/kbp` and `pkg/cpu/skl`.
