# The console's design

The look is the owner's, unchanged since the first version: warm neutrals with one clay accent, a
serif for titles and a mono for figures. Colors, radii and fonts are tokens in
[theme.json](theme.json); type sizes are in [nsh.json](nsh.json). `src/ui/` holds the styled
controls and is the only place that names a color; pages are built from it.

## One next step

The top bar reads as a session: wake, load, chat, keep, release. One filled face marks the step
that is yours to take. It is a single view behind the buttons, dim while a job runs, and it slides
to the next step when the job is done. What is done keeps its place, ticked; what cannot be used
is gray and says why under the pointer.

## Motion

Parameters live in [src/ui/motion.ts](src/ui/motion.ts). What travels rides a spring, what only
changes color eases, and nothing loops unless a job is running.

| Change | Motion | With reduced motion |
|---|---|---|
| Window or page shows | Header, then cards, rise 22 pt and fade in, 55 ms apart | In place at once |
| Page chosen | One highlight slides behind the two rows | Jumps |
| Control hovered, pressed | A wash; the control sinks to 0.96 | Wash only |
| A digit changes | It rolls like an odometer: up for what grows, down for what runs out | Replaced |
| A state's words change | The new line rises in as the old one leaves | Replaced |
| Step done | A tick pops in; the filled face slides on | In place at once |
| Wake, load or grab running | An aura drifts over the model card; a band of light runs along the busy step, the current stage's line and the model's row; the stage's ring pulses | Still, in half color |
| A job lands | One ring of light runs out over the card and the aura fades | None |
| A stage completes | Its line fills, its number becomes a tick | In place at once |
| Rows of the model card come and go | The rows below glide to their new place | Jump |
| New sample | The line slides in from the right edge, a ring ripples from its head | Redrawn |
| Gauge | Springs to a new value; a step under 1% is placed | Placed |
| Theme | The new ground opens from the button that asked, the theme changes under it, it lifts | At once |
| Menu, popover, dialog, hint | Grows from its trigger, leaves faster | At once |
| Log drawer | Slides in from the right as the page narrows | Jumps |
| Toast | Rises on a spring, drops away | In place at once |
| Last five minutes before release | The keep button turns to the warning color and counts down | The same |

Two things to keep:

- **No work at rest.** `tests/console.test.tsx` holds an idle window to zero commits. On Windows it
  measured 0 ms of CPU a second idle or in the tray, and about 120 ms connected at 2880 × 1704 (the
  previous version: about 180).
- **No effect around the whole window.** A `ShaderTransition` around it made every small redraw a
  full one and doubled that. The theme's curtain is on screen only while it moves.
