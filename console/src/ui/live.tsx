// What shows live data and jobs in flight: gauges, sparklines, a job's stages, the aura.

import { Animated, Canvas, type CanvasRenderingContext2D, computed, createAnimatedValue, Easing, effect, type MotionOptions, reduceMotion, Shader, signal, Text, token, View } from "nsh";
import { clamp01 } from "../core/format";
import { Band, Tick, type Tone } from "./controls";
import { drift, follow, spring, springTo, tint } from "./motion";

/** A progress bar whose fill springs to each new value and whose color eases. A negative value
 * is work of unknown length: a band of light sweeps along it. */
export function Gauge(props: { value: number; tone: Tone | "ram"; label: string }) {
  const width = signal(0);
  const at = follow(() => clamp01(props.value), "glide", 0.01);
  const fill = () => ({ ram: "bg-chart-ram", clay: "bg-clay", destructive: "bg-destructive", success: "bg-success", warning: "bg-warning", info: "bg-info", idle: "bg-idle" })[props.tone];
  return (
    <View
      class="h-1.5 overflow-hidden rounded-full bg-lift"
      role="progressbar"
      accessibilityLabel={props.label}
      accessibilityValue={props.value < 0 ? undefined : { min: 0, max: 100, now: Math.round(clamp01(props.value) * 100) }}
      onLayout={(e) => width.set(e.bounds.size.width)}
    >
      <If when={props.value >= 0} else={<Band class="absolute inset-0" />}>
        <View class={`h-full rounded-full ${tint()} ${fill()}`} style={{ width: width(), translate: [at.sub(1).mul(width()), 0] }} />
      </If>
    </View>
  );
}

const SAMPLES = 48;

/** The last two minutes of a share of something, 0 to 1. A new sample slides in from the right
 * edge rather than the line jumping a step every 2.5 s, then a ring ripples from it. When
 * `active` is false (scrolled out of view or window hidden) or reduced motion is enabled, it
 * settles directly at the endpoint and requests no animation frames. */
export function Spark(props: { at: number; values: number[]; color: "chart-vram" | "chart-ram" | "chart-disk"; active?: boolean }) {
  const slide = createAnimatedValue(0);
  const ripple = createAnimatedValue(1);
  let lastAt = 0;
  effect(() => {
    const quiet = reduceMotion() || props.active === false;
    if (quiet) {
      slide.set(0);
      ripple.set(1);
    }
    const at = props.at;
    if (!at || at === lastAt) return;
    const hadPrev = lastAt !== 0;
    lastAt = at;
    if (!hadPrev || quiet) return;
    slide.set(1);
    void slide.timing(0, { duration: 700, easing: Easing.bezier(0.2, 0, 0, 1), frameRate: 60 });
    ripple.set(0);
    void ripple.timing(1, { duration: 900, easing: Easing.out(Easing.cubic), frameRate: 60 });
  });
  const draw = (cx: CanvasRenderingContext2D, { width, height }: { width: number; height: number }) => {
    const color = token(props.color);
    cx.strokeStyle = token("border-strong");
    cx.lineWidth = 1;
    cx.beginPath();
    cx.moveTo(0, height - 0.5);
    cx.lineTo(width, height - 0.5);
    cx.stroke();
    const v = props.values;
    if (v.length < 2) return;
    const step = width / (SAMPLES - 1);
    const x = (i: number) => width - (v.length - 1 - i) * step;
    const y = (i: number) => 4 + (height - 8) * (1 - v[i]!);
    // Horizontal tangents at half a step: the curve never passes a sample's own value.
    const line = () => {
      cx.moveTo(x(0), y(0));
      for (let i = 1; i < v.length; i++) cx.bezierCurveTo(x(i) - step / 2, y(i - 1), x(i) - step / 2, y(i), x(i), y(i));
    };
    const quiet = reduceMotion() || props.active === false;
    cx.save();
    cx.beginPath();
    cx.rect(0, 0, width, height);
    cx.clip();
    if (!quiet) cx.translate(slide.mul(step), 0);
    const under = cx.createLinearGradient(0, 0, 0, height);
    under.addColorStop(0, `${color.slice(0, 7)}48`);
    under.addColorStop(1, `${color.slice(0, 7)}04`);
    cx.fillStyle = under;
    cx.beginPath();
    line();
    cx.lineTo(x(v.length - 1), height);
    cx.lineTo(x(0), height);
    cx.closePath();
    cx.fill();
    cx.strokeStyle = color;
    cx.lineWidth = 2;
    cx.lineJoin = "round";
    cx.beginPath();
    line();
    cx.stroke();
    const last = v.length - 1;
    if (!quiet) {
      cx.fillStyle = ripple.interpolate({ inputRange: [0, 1], outputRange: [`${color.slice(0, 7)}60`, `${color.slice(0, 7)}00`] });
      cx.beginPath();
      cx.arc(x(last) - 4, y(last), ripple.mul(10).add(3), 0, Math.PI * 2);
      cx.fill();
    }
    cx.fillStyle = color;
    cx.beginPath();
    cx.arc(x(last) - 4, y(last), 3, 0, Math.PI * 2);
    cx.fill();
    cx.restore();
  };
  return <Canvas class="h-16" draw={draw} accessibilityElementsHidden />;
}

function StageNode(props: { n: number; state: "done" | "on" | "failed" | "todo" }) {
  const ring = () => ({ done: "border-transparent bg-success/18", on: "border-warning", failed: "border-destructive", todo: "border-border-strong" })[props.state];
  return (
    <View class="size-[22px] items-center justify-center">
      <If when={props.state === "on" && !reduceMotion()}>
        <View class="absolute inset-0 rounded-full bg-warning/40 animate-ping" style={{ animationDuration: 1600, animationFrameRate: 30 }} />
      </If>
      <View class={`size-[22px] items-center justify-center rounded-full border-[1.5px] ${drift()} ${ring()}`}>
        <If
          when={props.state === "done"}
          else={
            <Text class={`text-note font-semibold ${tint()} ${{ on: "text-warning", failed: "text-destructive", todo: "text-muted-foreground", done: "" }[props.state]}`}>
              {props.state === "failed" ? "!" : String(props.n)}
            </Text>
          }
        >
          <Tick size={12} />
        </If>
      </View>
    </View>
  );
}

/** The line from one stage to the next: it fills as the stage completes, and carries a band of
 * light while the stage runs. */
function StageLine(props: { done: boolean; on: boolean }) {
  const width = signal(0);
  const at = follow(() => (props.done ? 1 : 0), "glide");
  return (
    <View class="h-0.5 overflow-hidden rounded-full bg-border-strong" onLayout={(e) => width.set(e.bounds.size.width)}>
      <View class="h-full rounded-full bg-success" style={{ width: width(), translate: [at.sub(1).mul(width()), 0] }} />
      <If when={props.on}><Band class="absolute inset-0" /></If>
    </View>
  );
}

/** A job's stages in a row, each name under its node: those done ticked, the one running ringed,
 * the rest hollow. With `failed`, the current stage is where the job stopped. */
export function StageTrack(props: { names: readonly string[]; at: number; failed?: boolean }) {
  const state = (i: number) => (i < props.at ? "done" : i > props.at ? "todo" : props.failed ? "failed" : "on");
  const last = (i: number) => i === props.names.length - 1;
  return (
    <View class="flex-row items-start" accessible accessibilityLabel={`第 ${props.at + 1} 步，共 ${props.names.length} 步：${props.names[props.at]}`}>
      <Each of={props.names}>
        {(name, i) => (
          <View class={`gap-1.5 ${last(i()) ? "" : "flex-1"}`}>
            <View class="flex-row items-center gap-2">
              <StageNode n={i() + 1} state={state(i())} />
              <If when={!last(i())}>
                <View class="mr-2 flex-1"><StageLine done={i() < props.at} on={i() === props.at && !props.failed} /></View>
              </If>
            </View>
            <Text
              class={`text-note ${tint()} ${
                { done: "text-foreground-2", on: "font-semibold text-foreground", failed: "font-semibold text-destructive", todo: "text-muted-foreground" }[state(i())]}`}
            >
              {name()}
            </Text>
          </View>
        )}
      </Each>
    </View>
  );
}

// A slow drift of warm light along the card's top, two octaves of value noise bent by a third.
// `burst` runs a ring of light out from the headline once, when the job lands.
const AURA = /* wgsl */ `
struct Uniforms { a: vec4f, b: vec4f, done: vec4f, level: f32, burst: f32 }

fn hash(p: vec2f) -> f32 {
  let q = fract(p * vec2f(123.34, 456.21));
  let r = q + dot(q, q + 45.32);
  return fract(r.x * r.y);
}
fn noise(p: vec2f) -> f32 {
  let i = floor(p);
  let f = fract(p);
  let u = f * f * (3.0 - 2.0 * f);
  return mix(mix(hash(i), hash(i + vec2f(1.0, 0.0)), u.x),
             mix(hash(i + vec2f(0.0, 1.0)), hash(i + vec2f(1.0, 1.0)), u.x), u.y);
}
fn shade(uv: vec2f) -> vec4f {
  let p = uv * nsh.size / 170.0;
  let t = nsh.time * 0.32;
  let bend = noise(p * 0.8 + vec2f(t * 0.6, -t));
  let n = 0.65 * noise(p + vec2f(t, bend * 1.6)) + 0.35 * noise(p * 2.3 - vec2f(t * 1.4, bend));
  let fall = pow(1.0 - uv.y, 2.2);
  let light = smoothstep(0.32, 0.95, n) * fall * uniforms.level;
  let warm = mix(uniforms.a.rgb, uniforms.b.rgb, smoothstep(0.3, 0.8, bend));

  let origin = vec2f(60.0, 96.0);
  let d = distance(uv * nsh.size, origin);
  let reach = uniforms.burst * length(nsh.size) * 1.05;
  let ring = exp(-pow((d - reach) / 46.0, 2.0)) * (1.0 - uniforms.burst) * step(0.001, uniforms.burst);

  let alpha = clamp(light * 0.55 + ring * 0.6, 0.0, 1.0);
  let color = (warm * light * 0.55 + uniforms.done.rgb * ring * 0.6) / max(alpha, 0.0001);
  return vec4f(color, alpha);
}`;

/** The light over the model card while a job runs on it. It fades in with the job, answers its
 * end with one ring of light when `landed` turns true, and is gone from the tree at rest. */
export function Aura(props: { on: boolean; landed: boolean }) {
  const there = signal(false);
  const level = createAnimatedValue(0);
  const burst = createAnimatedValue(0);
  const wanted = computed(() => props.on && !reduceMotion());
  let was = false;
  let run = 0;
  effect(() => {
    const on = wanted();
    if (on === was) return;
    was = on;
    const mine = ++run;
    if (on) {
      there.set(true);
      burst.set(0);
      springTo(level, 1, "glide");
      return;
    }
    const out = Animated.parallel([
      Animated.timing(level, { toValue: 0, duration: 900 }),
      ...(props.landed ? [Animated.timing(burst, { toValue: 1, duration: 1100, easing: Easing.out(Easing.cubic) })] : []),
    ]);
    void out.start(() => mine === run && there.set(false));
  });
  return (
    <If when={there()}>
      <Shader
        class="absolute inset-0 pointer-events-none"
        source={AURA}
        renderScale={0.5}
        uniforms={{ a: token("clay"), b: token("warning"), done: token("success"), level, burst }}
        accessibilityElementsHidden
      />
    </If>
  );
}

/** For what pops when it comes: a badge on a button. */
export const popping: MotionOptions = { spring: spring.pop, enter: { keyframes: { scale: [0.2, 1], opacity: [0, 1] } } };
