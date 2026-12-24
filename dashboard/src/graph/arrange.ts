import { time } from "../format";
import type { Health, State } from "../report";

export const RADIUS = 28;
const MIDDLE = 92;
const COLUMNS = { watch: 44, parent: 152, worker: 266 };

export interface Look {
  tone: "good" | "warn" | "bad" | "quiet" | "info";
  label: string;
  flows?: boolean;
}

export interface Point {
  x: number;
  y: number;
}

export interface Part extends Point {
  role: "watch" | "parent" | "worker" | "next";
  name: string;
  version?: string;
  look: Look;
  note?: string;
  link?: { from: Point; look: Look };
}

const UP: Look = { tone: "good", label: "動作中", flows: true };
const UNKNOWN: Look = { tone: "quiet", label: "不明" };
const STATES: Record<State, Look> = {
  up: UP,
  silent: { tone: "warn", label: "応答なし" },
  down: { tone: "bad", label: "停止中" },
};
const DEPLOYS = new Map<string, Look>([
  ["preparing", { tone: "warn", label: "起動中", flows: true }],
  ["waiting", { tone: "info", label: "切り替え待ち", flows: true }],
  ["failed", { tone: "bad", label: "デプロイ失敗" }],
]);

export function arrange(health: Health, state: State, reported: boolean): Part[] {
  const { deploy } = health;
  const daemon = reported ? STATES[state] : UNKNOWN;
  const alive = reported && state === "up";
  const watch: Part = {
    role: "watch",
    x: COLUMNS.watch,
    y: MIDDLE,
    name: "見張り",
    look: reported ? UP : { ...UNKNOWN, label: "報告なし" },
  };
  const parent: Part = {
    role: "parent",
    x: COLUMNS.parent,
    y: MIDDLE,
    name: "親プロセス",
    version: health.supervisorVersion || "不明",
    look: alive ? UP : UNKNOWN,
    link: { from: watch, look: daemon },
  };
  const worker: Part = {
    role: "worker",
    x: COLUMNS.worker,
    y: deploy ? 34 : MIDDLE,
    name: deploy ? "旧ワーカー" : "ワーカー",
    version: health.version || "不明",
    look: daemon,
    note: `${time(health.startedAt)} 起動`,
    link: { from: parent, look: daemon },
  };
  if (!deploy) return [watch, parent, worker];

  const known = alive || deploy.state === "failed";
  const look = known
    ? (DEPLOYS.get(deploy.state) ?? { tone: "quiet", label: deploy.state })
    : UNKNOWN;
  const next: Part = {
    role: "next",
    x: COLUMNS.worker,
    y: 150,
    name: "新ワーカー",
    version: deploy.version || "—",
    look,
    note: time(deploy.at),
    link: { from: parent, look },
  };
  return [watch, parent, worker, next];
}
