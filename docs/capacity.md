# How many calls one node carries

Measured on 31 December 2026 with LittleTAD 0.5.1 and
[tests/load/run.sh](../tests/load/run.sh): real SIP calls with sound both
ways, the node pinned to **one core** of an Apple M2 Pro (in a Linux virtual
machine, OrbStack). The most a node can be started with is 256 calls.

| What 250 callers do | Of the core | Sound |
|---|---|---|
| listen to a recording, G.711 | 45% | all of it, in time |
| listen to a recording, G.722 | 31% | all of it, in time |
| leave a message, all at once | 37% | all of it, in time |
| talk in 50 rooms of 5 | 68% | all of it, in time |
| talk in one room, all of them or 3 | 92–98% | **the limit**: single calls lose 13–19% |

| One room, everybody talks | Of the core |
|---|---|
| 10 | 4% |
| 50 | 15% |
| 100 | 31% |
| 200 | 75% |

So one such core carries all the calls a node can have, unless they are all
in one room: there it ends between 200 and 250. Memory is 20 MB and about 0.2 MB more for each call. The network
needs about 90 kbit/s each way for a call: 22 Mbit/s for 250.

## What it means for other machines

- This is a fast core. `run.sh` says how fast yours is: "at speed 0.50" is
  half of the one here, and the same calls then take twice the share of it.
- **Not measured:** a Raspberry Pi, a NAS, a small cloud server. Run the
  script there: it needs Docker, Go and at least two cores.
- The four threads that mix the sound share the work evenly, so a second core
  should help. This was not measured either.
- A cloud server that shares its core with others may be late now and then
  even when it has little to do.

## Limits you meet earlier

| Limit | Default | Where |
|---|---|---|
| calls at once | 25 in the Compose files, 10 without | `TAD_MAX_CALLS`, up to 256 |
| ports for sound, 2 for each call | 4000–4049 in the Compose files | `TAD_RTP_PORTS`, and the same range under `ports` |
| people in a room | 10 | the limit of the room, on the "Rooms" tab |
| lines of your provider or router | often 2 | your contract |

At home the line is the limit, not the computer.

## Measure it yourself

```bash
tests/load/run.sh                              # the table above, about 4 minutes
tests/load/run.sh play -calls 100 -codec G722  # one row
tests/load/run.sh room -calls 60 -room 20 -talk 3
```

A row is good if every call gets its sound ("worst call" 99% or more),
nothing is lost, and few packets come more than 60 ms after the one before:
phones hide shorter gaps. "We were late" is about the program that calls. If
that is as large as the gaps, the machine was busy with something else, and
the run says nothing about the node.

Not covered: calling out and bridging, speech from text, many calls starting
in the same second (these came 25 a second), and hours of running.
