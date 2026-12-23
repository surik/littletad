# LittleTAD brand notes

A starting point, small on purpose. Change it freely; keep the idea:
a modern, self-hosted version of the little answering machine people had
at home.

## License and use of the name

The files in this directory (the mark, the logo, the banner) are
licensed under [CC BY-NC-ND 4.0](LICENSE), separately from the code, which
is GPL-3.0-or-later. In short: you may share them unchanged, with
credit, for non-commercial purposes. You may not change them or use them
commercially.

The name **LittleTAD**, **TAD** and the mark identify this project. You may
refer to it ("works with LittleTAD", "a fork of LittleTAD"), but a
product or service of your own, or a modified version, gets its own name
and logo. The name is not a registered trademark; this is a request that
goes with the licence, not a legal claim beyond it.

## Names

| Use | Where |
|---|---|
| **LittleTAD** | the project as a whole: README, titles, prose |
| **TAD** | the short name in technical text and conversation |
| `littletad` | the repository, paths and technical identifiers (`/etc/littletad`) |
| `tad-*` | every service: `tad-node`, `tad-control`, and any future one, under `apps/` |
| LilTAD | an optional playful spelling for stickers and avatars; not an abbreviation, never in the official name |

LittleTAD stands for **Little Telephone Answering Device**. A TAD is the
standalone answering machine from before voicemail became a feature of the
phone line.

**Tagline:** A little phone system you can run yourself.
Alternative: A little device for your phone calls.

## The mark

`mark.svg`: a small rounded box (the machine), two tape reels (the
voicemail symbol people still recognise), a slot below them, and one amber
message light. It is two colours of ink on cream plus one accent, flat, no
gradients, so it survives 16 px, one-colour printing and dark mode (put it
on a cream tile there).

| File | Use |
|---|---|
| `mark.svg` | app icon, favicon (a copy is in `apps/tad-control/cmd/tad-control/favicon.svg`), avatar, GitHub organisation picture (square, 64 × 64 viewBox) |
| `logo.svg` | mark and wordmark in a row: docs headers, landing page |
| `banner.svg` | README banner, social preview (1200 × 300; GitHub's social preview wants 1280 × 640: centre it on cream) |

All text in these files is converted to outlines, so it looks the same
everywhere, in print too, and needs no font. The fonts are free, under the
SIL Open Font License. To set the text again: the wordmark is
[Nunito](https://github.com/googlefonts/nunito) ExtraBold (letter spacing −0.5 at
40 px in the logo, −1.5 at 92 px in the banner), the tagline Nunito Regular
30 px, the small line of the banner
[JetBrains Mono](https://github.com/JetBrains/JetBrainsMono) Regular 20 px. The two t of the
wordmark share one crossbar, drawn by hand.

## Colour

| Name | Hex | Role |
|---|---|---|
| Tape cream | `#F4EBD9` | background, the machine's body |
| Ink | `#2B2622` | text, outlines, reels |
| Message light | `#E4572E` | the accent: "TAD", the light, links, the one thing to look at |
| Mustard | `#F2A93B` | second accent: stripes, highlights, warnings |
| Plastic brown | `#6B5E52` | secondary text |

The three stripes at the foot of the banner (mustard, orange, ink) are the
70s–90s reference: use them as a rule or footer, not as decoration
everywhere.

## Voice

Plain, short, friendly. "A call comes in, the machine picks up." Say what
it does before how it does it. No "enterprise-grade", "carrier-class",
"unified communications". Small is the point.

## Avoid

Handset-and-waves telecom clip art, circuit-board backgrounds, neon blue
gradients, a logo that needs more than two colours or more than a glance.

## Later: web interfaces

Cream page, ink text, one orange accent, rounded corners (8–12 px), a
rounded sans for headings and the system font for text. A single red/amber
"message light" dot is a good status indicator: lit means something needs
you. The status page of `tad-control` can take this over without a
redesign: it is already light and plain.
