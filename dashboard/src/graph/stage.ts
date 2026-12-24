import type { Part } from "./arrange";

export interface Actor {
  id: number;
  part: Part;
  phase: "entering" | "staying" | "leaving";
}

export interface Stage {
  parts: Part[];
  actors: Actor[];
  nextId: number;
}

export function open(parts: Part[]): Stage {
  return {
    parts,
    actors: parts.map((part, id) => ({ id, part, phase: "staying" })),
    nextId: parts.length,
  };
}

const find = (parts: Part[], role: Part["role"]) => parts.find((p) => p.role === role);

function promoted(before: Part[], after: Part[]): boolean {
  const next = find(before, "next");
  return Boolean(next && !find(after, "next") && next.version === find(after, "worker")?.version);
}

export function advance({ parts: before, actors, nextId }: Stage, parts: Part[]): Stage {
  const promotes = promoted(before, parts);
  const taken = new Set<Part>();
  const kept = actors.map((actor): Actor => {
    if (actor.phase === "leaving") return actor;
    const { role } = actor.part;
    if (promotes && role === "worker") return { ...actor, phase: "leaving" };
    const part = find(parts, promotes && role === "next" ? "worker" : role);
    if (!part) return { ...actor, phase: "leaving" };
    taken.add(part);
    return { ...actor, part };
  });
  const entered = parts
    .filter((part) => !taken.has(part))
    .map((part, i): Actor => ({ id: nextId + i, part, phase: "entering" }));
  return { parts, actors: [...entered, ...kept], nextId: nextId + entered.length };
}

export function remove(stage: Stage, id: number): Stage {
  return { ...stage, actors: stage.actors.filter((a) => a.id !== id) };
}
