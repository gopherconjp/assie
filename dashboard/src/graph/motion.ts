import { type RefObject, useEffect, useLayoutEffect, useRef, useState } from "react";

const LASTS = 900;

const calm = () => matchMedia("(prefers-reduced-motion: reduce)").matches;
const ease = (t: number) => (t < 0.5 ? 4 * t ** 3 : 1 - (2 - 2 * t) ** 3 / 2);

export function between(from: number[], to: number[], t: number): number[] {
  return to.map((v, i) => {
    const a = from[i] ?? v;
    return Math.round((a + (v - a) * t) * 100) / 100;
  });
}

export function useGlide(to: number[], start = to): number[] {
  const [shown, setShown] = useState(start);
  const current = useRef(start);
  const target = to.join(" ");

  useLayoutEffect(() => {
    const end = target.split(" ").map(Number);
    const from = current.current;
    if (from.join(" ") === target) return;
    const show = (v: number[]) => {
      current.current = v;
      setShown(v);
    };
    if (calm()) {
      show(end);
      return;
    }
    let began: number | undefined;
    let frame = requestAnimationFrame(function step(now) {
      began ??= now;
      const t = Math.min(1, (now - began) / LASTS);
      show(between(from, end, ease(t)));
      if (t < 1) frame = requestAnimationFrame(step);
    });
    return () => cancelAnimationFrame(frame);
  }, [target]);

  return shown;
}

function fade(el: Element, from: number, to: number): Animation {
  return el.animate([{ opacity: from }, { opacity: to }], {
    duration: calm() ? 0 : LASTS,
    easing: "ease-in-out",
    fill: to ? "none" : "forwards",
  });
}

export function usePresence(
  ref: RefObject<Element | null>,
  phase: "entering" | "staying" | "leaving",
  onLeft?: () => void,
): void {
  const left = useRef(onLeft);
  useEffect(() => {
    left.current = onLeft;
  });
  useLayoutEffect(() => {
    if (!ref.current || phase === "staying") return;
    if (phase === "entering") {
      fade(ref.current, 0, 1);
      return;
    }
    fade(ref.current, 1, 0).onfinish = () => left.current?.();
  }, [ref, phase]);
}

export function useFadeOnChange(ref: RefObject<Element | null>, value: string): void {
  const shown = useRef(value);
  useLayoutEffect(() => {
    if (shown.current === value) return;
    shown.current = value;
    if (ref.current) fade(ref.current, 0, 1);
  }, [ref, value]);
}
