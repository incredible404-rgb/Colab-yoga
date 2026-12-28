# The console's design

The look is the owner's to choose: a style to start from (black and white with a blue accent, or the
warm grays with clay and serif titles), then a background, an accent, titles and a font. One
background and one accent make a whole palette ([src/core/look.ts](src/core/look.ts)); it is worn as
the runtime's theme, so [theme.json](theme.json) is only the default one, written out for the first
frame. Type sizes are in [nsh.json](nsh.json). `src/ui/` holds the styled controls and is the only
place that names a color; pages are built from it.

## One next step

The top bar reads as a session: wake, load, chat, keep, release. One filled face marks the step
that is yours to take. It is a single view behind the buttons, dim while a job runs, and it slides
to the next step when the job is done. What is done keeps its place, ticked; what cannot be used
is gray and says why under the pointer.

## What failed stays

A failed load, keep-alive, unload or release keeps its reason where it happened, with the one thing to
do about it, until it is over or dismissed. A notification is gone before someone looks back.

## Motion

Parameters live in [src/ui/motion.ts](src/ui/motion.ts). What travels rides a spring, what only
changes color eases, and nothing loops unless a job is running.

| Change | Motion | With reduced motion |
|---|---|---|
| Style, colors, dark or light | A wave of light runs out from the control that asked, bends the page as it passes and leaves the new look behind it; more clicks send more waves | At once |
| Window or page shows | Header, then cards, rise 22 pt and fade in, 55 ms apart | In place at once |
| Page chosen | One highlight slides behind the rows | Jumps |
| Control hovered, pressed | A wash; the control sinks to 0.96 | Wash only |
| A digit changes | It rolls like an odometer: up for what grows, down for what runs out. What changes every second is replaced in place | Replaced |
| A state's words change | The new line rises in as the old one leaves | Replaced |
| Step done | A tick pops in; the filled face slides on | In place at once |
| Wake, load or grab running | An aura drifts over the model card; a band of light runs along the busy step, the current stage's line and the model's row; the stage's ring pulses | Still, in half color |
| A job lands | One ring of light runs out over the card and the aura fades | None |
| A stage completes | Its line fills, its number becomes a tick | In place at once |
| Rows of a card come and go | The rows below glide to their new place | Jump |
| Gauge | Springs to a new value; a step under 1% is placed | Placed |
| Menu, popover, dialog, hint | Grows from its trigger, leaves faster | At once |
| Log drawer | Slides in from the right as the page narrows; in a narrow window the rail makes room | Jumps |
| Toast | Rises on a spring, drops away | In place at once |
| Last five minutes before release | The keep button turns to the warning color and counts down | The same |

Two things to keep:

- **No work at rest.** `tests/console.test.tsx` holds an idle window to zero commits. Measured on
  Windows with nsh 0.11.1, 1200 × 760 at 200%: 6 ms of CPU a second with no machine, 89 ms with a
  model answering (0.10.1, at 2880 × 1704: about 120).
- **The wave costs nothing between changes.** It is a `ShaderTransition` around the window's content;
  with it and without it the figures above are the same. With 0.10 a wrapper like that doubled them:
  measure again after an nsh upgrade. `ScreenTransition` draws nothing on Windows with 0.11.1.
