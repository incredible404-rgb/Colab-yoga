// Wearing a look. Its colors and fonts are the runtime's theme, so another look makes nothing anew:
// the views stay and their classes read other values. What was there before is dissolved from the
// control that asked, by a wave of light that bends the page as it passes: a shader over two pictures
// of the window, on the GPU. A click while one runs sends another after it.
//
// (ScreenTransition, made for a whole surface, draws nothing on Windows with nsh 0.11.1; the
// window's own content is wrapped instead.)

import { batch, computed, effect, type JSX, reduceMotion, setColorScheme, setTheme, ShaderTransition, signal, Text, token, untracked, type ViewRef } from "nsh";
import { useConsole } from "../context";
import { type Appearance, type Mode, serifOf, themeOf } from "../core/look";
import { atOnce } from "./motion";

const SPREAD = 760;

const WAVE = /* wgsl */ `
struct Uniforms { at: vec2f, light: vec4f }
fn shade(uv: vec2f) -> vec4f {
  let p = uv * nsh.size;
  let far = max(max(distance(uniforms.at, vec2f(0.0)), distance(uniforms.at, nsh.size)),
                max(distance(uniforms.at, vec2f(nsh.size.x, 0.0)), distance(uniforms.at, vec2f(0.0, nsh.size.y))));
  let t = 1.0 - pow(1.0 - nsh.progress, 2.4);
  let away = p - uniforms.at;
  let d = length(away) - t * (far + 90.0);
  let calm = 1.0 - nsh.progress;
  let front = exp(-pow(d / 38.0, 2.0)) * calm;
  let bent = uv - normalize(away + vec2f(0.001)) * front * 12.0 / nsh.size;
  let color = mix(sample_from(bent), sample_to(bent), smoothstep(1.2, -1.2, d));
  return vec4f(color.rgb + uniforms.light.rgb * front * 0.2, color.a);
}`;

/** Where the next look spreads from, in the window. */
const origin = signal<readonly [number, number]>([0, 0]);

/** Makes `change` of the look spread from the middle of `from`. */
export async function spreadFrom(from: ViewRef | undefined, change: () => void): Promise<void> {
  const at = reduceMotion() ? null : await from?.measure();
  batch(() => {
    if (at) origin.set([at.pagePosition.x + at.bounds.size.width / 2, at.pagePosition.y + at.bounds.size.height / 2]);
    change();
  });
}

/** Whether headings are set in the serif face. */
const serif = signal(false);

function wear(look: Appearance, mode: Mode): void {
  setTheme(themeOf(look));
  setColorScheme(mode);
  serif.set(serifOf(look));
}

/** The window's content, in the console's look. */
export function Look(props: { children: JSX.Element }) {
  const c = useConsole();
  untracked(() => wear(c.look(), c.theme()));
  let worn = untracked(() => c.look());
  let mode = untracked(() => c.theme());
  const waves = signal(0);
  effect(() => {
    const [look, side] = [c.look(), c.theme()];
    if (look === worn && side === mode) return;
    [worn, mode] = [look, side];
    atOnce(() => batch(() => {
      wear(look, side);
      waves.update((n) => n + 1);
    }));
  });
  const at = computed(() => [...origin()]);
  return (
    <ShaderTransition class="flex-1" source={WAVE} fallback="none" value={waves()} duration={reduceMotion() ? 0 : SPREAD} uniforms={{ at: at(), light: token("accent") }}>
      {props.children}
    </ShaderTransition>
  );
}

const faces = {
  head: { serif: "text-head", sans: "text-[16px] leading-[24px]" },
  title: { serif: "text-title", sans: "text-[20px] leading-[29px]" },
  headline: { serif: "text-[26px] leading-[34px]", sans: "text-[23px] leading-[34px]" },
  display: { serif: "text-display", sans: "text-[31px] leading-[41px]" },
} as const;

/** The classes of a heading. The sans face is bold and says as much in a smaller size; a line of
 * either is about as high, so that the page stays where it is as they change. */
export const titleFace = (size: keyof typeof faces): string =>
  `font-title ${serif() ? `${faces[size].serif} font-medium` : `${faces[size].sans} font-semibold`}`;

export function Title(props: { text: string; size: keyof typeof faces; class?: string }) {
  return <Text role="header" class={`${titleFace(props.size)} ${props.class ?? "text-foreground"}`}>{props.text}</Text>;
}
