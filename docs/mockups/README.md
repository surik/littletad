# Mockups (LittleTAD)

A static HTML sketch, for discussing the design before it is built. Open the
file in a browser; nothing in it is wired to the product. Text is in English.

| File | What |
|---|---|
| `status.html` | The operator status page of the control plane (today `apps/tad-control/cmd/tad-control/status.html`), reorganized around numbers: a problems block first (only when something is wrong), then what happens (live rooms and calls of all nodes together, recently ended calls), then what is set up: SIP accounts (one card each: registration on top, the numbers, prefixes and catch-all it answers below, each with its scenario; local accounts folded away) and nodes as one row each. The numbers in the top bar lead to their sections; the page itself has tabs instead by now. Buttons marked "new" need endpoints that do not exist yet (test call, re-register, resume) |
