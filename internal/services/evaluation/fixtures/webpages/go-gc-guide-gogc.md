Saved from: https://go.dev/doc/gc-guide
Retrieved: 2026-12-14
Copyright: The Go Authors. License: Content licensed under CC BY 4.0; code licensed under a BSD license.
Excerpt: A Guide to the Go Garbage Collector, section "GOGC"

### GOGC [¶](https://go.dev/doc/gc-guide\#GOGC)

At a high level, GOGC determines the trade-off between GC CPU and memory.

It works by determining the target heap size after each GC cycle, a target value
for the total heap size in the next cycle.
The GC's goal is to finish a collection cycle before the total heap size
exceeds the target heap size.
Total heap size is defined as the live heap size at the end of the previous
cycle, plus any new heap memory allocated by the application since the previous
cycle.
Meanwhile, target heap memory is defined as:

_Target heap memory = Live heap + (Live heap + GC roots) \* GOGC / 100_

As an example, consider a Go program with a live heap size of 8 MiB, 1 MiB
of goroutine stacks, and 1 MiB of pointers in global variables.
Then, with a GOGC value of 100, the amount of new memory that will be allocated
before the next GC runs will be 10 MiB, or 100% of the 10 MiB of work, for a
total heap footprint of 18 MiB.
With a GOGC value of 50, then it'll be 50%, or 5 MiB.
With a GOGC value of 200, it'll be 200%, or 20 MiB.

Note: GOGC includes the root set only as of Go 1.18.
Previously, it would only count the live heap.
Often, the amount of memory in goroutine stacks is quite small and the live
heap size dominates all other sources of GC work, but in cases where programs
had hundreds of thousands of goroutines, the GC was making poor judgements.

The heap target controls GC frequency: the bigger the target, the longer the GC
can wait to start another mark phase and vice versa.
While the precise formula is useful for making estimates, it's best to think of
GOGC in terms of its fundamental purpose: a parameter that picks a point in the
GC CPU and memory trade-off.
The key takeaway is that **doubling GOGC will double heap memory overheads and**
**roughly halve GC CPU cost**, and vice versa.
(To see a full explanation as to why, see the
[appendix](https://go.dev/doc/gc-guide#Additional_notes_on_GOGC).)

Note: the target heap size is just a target, and there are several reasons why
the GC cycle might not finish right at that target.
For one, a large enough heap allocation can simply exceed the target.
However, other reasons appear in GC implementations that go beyond the
[GC model](https://go.dev/doc/gc-guide#Understanding_costs) this guide has been using thus far.
For some more detail, see the [latency section](https://go.dev/doc/gc-guide#Latency), but the
complete details may be found in the [additional\
resources](https://go.dev/doc/gc-guide#Additional_resources).

GOGC may be configured through either the `GOGC` environment
variable (which all Go programs recognize), or through the
[`SetGCPercent`](https://pkg.go.dev/runtime/debug#SetGCPercent)
API in the `runtime/debug` package.

Note that GOGC may also be used to turn off the GC entirely (provided the
[memory limit](https://go.dev/doc/gc-guide#Memory_limit) does not apply) by setting
`GOGC=off` or calling `SetGCPercent(-1)`.
Conceptually, this setting is equivalent to setting GOGC to a value of
infinity, as the amount of new memory before a GC is triggered is unbounded.
