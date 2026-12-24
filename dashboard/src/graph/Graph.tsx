import { useRef, useState } from "react";
import { type Part, type Point, RADIUS } from "./arrange";
import { useFadeOnChange, useGlide, usePresence } from "./motion";
import { type Actor, advance, open, remove } from "./stage";

const SMALL = 0.2;

const short = (v: string) => (v.length > 9 ? `${v.slice(0, 8)}…` : v);
const live = (flows: boolean | undefined) => (flows ? " live" : "");

function Label({ className, y, value }: { className: string; y: number; value: string }) {
  const ref = useRef<SVGTextElement>(null);
  useFadeOnChange(ref, value);
  return (
    <text ref={ref} className={className} y={y}>
      {value}
    </text>
  );
}

function Eye() {
  return (
    <>
      <path className="eye" d="M-13 0Q0 -14 13 0Q0 14 -13 0Z" />
      <circle className="pupil" r="4" />
    </>
  );
}

function origin({ x, y, link }: Part, phase: Actor["phase"]): number[] {
  return phase === "entering" && link ? [link.from.x, link.from.y, SMALL] : [x, y, 1];
}

function Node({ part, phase, onLeft }: Omit<Actor, "id"> & { onLeft: () => void }) {
  const { x, y, name, version, look, note = "" } = part;
  const ref = useRef<SVGGElement>(null);
  const [left, top, scale] = useGlide([x, y, phase === "leaving" ? SMALL : 1], origin(part, phase));
  usePresence(ref, phase, onLeft);
  return (
    <g
      ref={ref}
      className={`node ${look.tone}${live(look.flows)}`}
      transform={`translate(${left} ${top}) scale(${scale})`}
    >
      <title>{[name, version, look.label, note].filter(Boolean).join(" ")}</title>
      <circle className="halo" r={RADIUS} />
      <circle className="ring" r={RADIUS} />
      {version === undefined ? <Eye /> : <Label className="version" y={4} value={short(version)} />}
      <Label className="name" y={43} value={name} />
      <Label className="label" y={57} value={look.label} />
      <Label className="note" y={70} value={note} />
    </g>
  );
}

export function edgePaths(from: Point, to: Point): { line: string; tip: string } {
  const bend = (from.x + to.x) / 2;
  return {
    line: `M${from.x} ${from.y}C${bend} ${from.y} ${bend} ${to.y} ${to.x} ${to.y}`,
    tip: `M${to.x - 5} ${to.y - 5}L${to.x + 1} ${to.y}L${to.x - 5} ${to.y + 5}`,
  };
}

function Edge({
  part,
  link,
  phase,
}: {
  part: Part;
  link: NonNullable<Part["link"]>;
  phase: Actor["phase"];
}) {
  const { look } = link;
  const from = { x: link.from.x + RADIUS + 3, y: link.from.y };
  const end = [part.x - RADIUS - 5, part.y];
  const ref = useRef<SVGGElement>(null);
  const [x = from.x, y = from.y] = useGlide(end, phase === "entering" ? [from.x, from.y] : end);
  usePresence(ref, phase);
  const { line, tip } = edgePaths(from, { x, y });
  return (
    <g ref={ref} className={`edge ${look.tone}${live(look.flows)}`}>
      <path className="line" d={line} />
      <path className="flow" d={line} />
      <path className="tip" d={tip} />
    </g>
  );
}

export function Graph({ parts }: { parts: Part[] }) {
  const [stage, setStage] = useState(() => open(parts));
  if (stage.parts !== parts) setStage(advance(stage, parts));
  return (
    <svg className="graph" viewBox="0 0 320 228" role="group" aria-label="プロセスのつながり">
      <defs>
        <pattern id="dots" width="16" height="16" patternUnits="userSpaceOnUse">
          <circle cx="8" cy="8" r=".8" />
        </pattern>
      </defs>
      <rect className="canvas" width="320" height="228" rx="8" />
      <rect width="320" height="228" rx="8" fill="url(#dots)" />
      <g>
        {stage.actors.map(
          ({ id, part, phase }) =>
            part.link && <Edge key={id} part={part} link={part.link} phase={phase} />,
        )}
      </g>
      <g>
        {stage.actors.map(({ id, part, phase }) => (
          <Node
            key={id}
            part={part}
            phase={phase}
            onLeft={() => setStage((now) => remove(now, id))}
          />
        ))}
      </g>
    </svg>
  );
}
