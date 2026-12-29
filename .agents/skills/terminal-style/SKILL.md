---
name: terminal-style
description: How cooktuff looks and sounds in the terminal (mascot, logo, palette, animation, agent mode, voice). Load when writing or changing anything the CLI prints, such as output, messages, colors, art, or animation.
---

# Terminal style

Follow this reference for everything cooktuff prints.
`cooktuff` reads as "cook stuff", and "tuff" is slang for "cool". The tool is serious about the work and relaxed about the wording.

## Principles

1. Output for people can have art, color, and motion. Output for agents is plain text and nothing else.
2. Every message says what happened first. Humor comes second and is optional.
3. Art is small: it fits 12 columns by 6 rows and works in one color.
4. Color adds meaning but never carries it alone. Every status also has a word.
5. Motion is rare, short, and never delays the result.

## Mascot

The chef: a chef hat above a small face. 12 columns by 6 rows, drawn with the half blocks `▀` (U+2580) and `▄` (U+2584), the full block `█` (U+2588), and spaces. Draw it in one color.

```text
 ▄▄██▄▄██▄▄
████████████
 ▀████████▀
  ▄▄▄▄▄▄▄▄
  █▄████▄█
  ▀█▄▄▄▄█▀
```

Art lines have no trailing spaces, so lines in a block can differ in length. The renderer pads each line on the right to the block's widest line.

## Logo

Wordmark, 39 columns by 3 rows:

```text
               █     █         ▄▀▀  ▄▀▀
▄▀▀▀ ▄▀▀▄ ▄▀▀▄ █▄▄▀ ▀█▀▀ █  █ ▀█▀▀ ▀█▀▀
▀▄▄▄ ▀▄▄▀ ▀▄▄▀ █ ▀▄  ▀▄▄ ▀▄▄█  █    █
```

Compact form, one line, for terminals narrower than 40 columns. The mark is the chef hat:

```text
▀███▀ cooktuff
```

The compact form is also the default header. Use the wordmark only in the init intro and in `--version` output for people.

## Palette

Five colors. Each hex value is also an exact ANSI 256 color, so truecolor and 256-color terminals show the same thing.

| Name | Role | Hex | ANSI 256 | Contrast on `#000000` | Contrast on `#ffffff` |
|------|------|-----|----------|-----------------------|-----------------------|
| Beet | primary: mascot, logo, headings | `#d700af` | 163 | 4.51 | 4.66 |
| Blueberry | accent: spinner, links, hints | `#5f5fff` | 63 | 4.57 | 4.60 |
| Basil | success | `#008700` | 28 | 4.47 | 4.70 |
| Mustard | warning | `#af5f00` | 130 | 4.46 | 4.71 |
| Chili | error | `#ff0000` | 196 | 5.25 | 4.00 |

Rules:

- Body text uses the terminal's default foreground. Never set a background color.
- Use color for the status word or symbol, not for whole paragraphs.
- Always pair a status color with a word: `ok`, `warning`, `error`.

How contrast was checked: a script computed the WCAG 2.x contrast ratio (relative luminance formula) of each color against four backgrounds. Every color is at least 4.0:1 on pure black `#000000` and pure white `#ffffff`, and at least 3.2:1 on a typical dark theme `#1e1e1e` and a typical light theme `#fafafa`. No single color can reach 4.5:1 on both `#1e1e1e` and white, so the floor is 3:1, the WCAG minimum for large text and interface components. That is why body text keeps the terminal default. Check any new color the same way.

## Animation

Animation is allowed in exactly three places.

| Place | What moves | Limit |
|-------|-----------|-------|
| Spinner | One character, next to the current step | 100 ms per frame. Shown only after the step has run for 200 ms. Stops when the step ends. |
| Init intro | Mascot, then wordmark | 1200 ms total. Plays once per `init` run. |
| Success | Mascot, two or three frames | 600 ms total. |

Spinner frames, in order, repeating:

```text
▖ ▘ ▝ ▗
```

Rules:

- Never animate when output is not a terminal.
- Work starts immediately. An animation never makes a command wait.
- When an animation ends, it leaves one static line that says the result.
- Nothing else moves: no progress bars that bounce, no typing effects, no blinking text.

## Agent mode

Agents pay for every token. In agent mode there is no art, no color, and no animation. Output is short plain lines.

| Trigger | Effect |
|---------|--------|
| Output is not a terminal (pipe, file, agent harness) | Full agent mode |
| `--plain` flag | Full agent mode, even in a terminal |
| `NO_COLOR` environment variable is set and not empty | No color. Art and animation stay, in the default foreground. |

Agent mode lines:

- Format: `<command>: <result>`, one fact per line.
- ASCII only. No block characters, no symbols, no blank decoration lines.
- No humor.
- Errors go to stderr and start with `cooktuff:`, the same as for people.

## Voice

- Command names stay plain: `init`, `doctor`, `sync`. No kitchen names for commands or flags.
- Light kitchen humor is allowed only in messages for people.
- Never use humor in errors or in agent mode. An error says what failed and why.
- One short joke per message at most. The fact still comes through if the reader skips the joke.

Examples:

| Situation | For people | For agents |
|-----------|------------|------------|
| `init` starts | Preheating. Setting up Claude Code and Codex. | `init: started` |
| `init` succeeds | Order up. 2 harnesses are ready. | `init: ok, 2 harnesses configured` |
| `sync` has no changes | Nothing to reheat. Everything is up to date. | `sync: up to date` |
| `doctor` finds a warning | warning: Codex config is missing. Run `cooktuff sync` to put it back on the stove. | `doctor: warning: codex config missing` |
| Any error | `cooktuff: read config: permission denied` | `cooktuff: read config: permission denied` |
