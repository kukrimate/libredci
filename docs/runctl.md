# Run control

`pkg/runctl` provides architecture-independent run control: a `Thread` can be
halted and resumed, and its registers, physical memory and I/O ports
accessed. Optional interfaces add MSRs, hardware breakpoints and
single-stepping. Chip descriptions declare the threads on each TAP; an
implementation is selected by the thread's architecture, and
`model.Thread.Config` passes it the core's configuration where it has one.

| Architecture | Threads | Package |
|---|---|---|
| `lakemont` | CSME and ISH cores of SPT (`csme` on `pch.left.csme_par.csme`, `ish` on `pch.lb.ish_par.ish`) | `pkg/runctl/lakemont` |
| `skl-core` | Skylake/Kaby Lake/Coffee Lake cores (`cpu.c<core>t<thread>`) | `pkg/runctl/bigcore` |
| `mc8051` | PMC of KBP (`pmc` on `pch.left.leg_par.pmc`) | `pkg/runctl/mc8051` |

The backends are described in [runctl/lakemont.md](runctl/lakemont.md) (CSME and ISH)
and [runctl/bigcore.md](runctl/bigcore.md) (host cores), and
[runctl/mc8051.md](runctl/mc8051.md) (M8051EW cores).
