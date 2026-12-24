import { expect, test } from "vitest";
import { arrange } from "../src/graph/arrange";
import { edgePaths } from "../src/graph/Graph";
import { between } from "../src/graph/motion";
import { advance, open, remove, type Stage } from "../src/graph/stage";
import type { Deploy, Health } from "../src/report";

function parts(version: string, next?: string) {
  const deploy: Deploy | null = next ? { state: "waiting", version: next, at: "" } : null;
  const health: Health = {
    version,
    supervisorVersion: "v0.7.4",
    startedAt: "",
    deploy,
    running: 0,
    waiting: 0,
    unanswered: 0,
  };
  return arrange(health, "up", true);
}

const workers = ({ actors }: Stage) =>
  actors
    .filter(({ part }) => part.role === "worker" || part.role === "next")
    .map(({ id, part, phase }) => `${id} ${part.name} ${part.version} ${phase}`);

const during = advance(open(parts("v0.8.0")), parts("v0.8.0", "v0.9.0"));

test("位置の数字だけを、始まりから終わりへ動かす", () => {
  const [from, to] = [
    [152, 92, 0.2],
    [266, 150, 1],
  ];
  expect(between(from, to, 0)).toEqual(from);
  expect(between(from, to, 0.5)).toEqual([209, 121, 0.6]);
  expect(between(from, to, 1)).toEqual(to);
});

test("矢じりは形を保ったまま、線の先に付く", () => {
  const from = { x: 183, y: 92 };
  expect(edgePaths(from, { x: 233, y: 150 }).tip).toBe("M228 145L234 150L228 155");
  expect(edgePaths(from, from).tip).toBe("M178 87L184 92L178 97");
});

test("デプロイが始まると、新ワーカーが加わる", () => {
  expect(workers(during)).toEqual(["3 新ワーカー v0.9.0 entering", "2 旧ワーカー v0.8.0 staying"]);
});

test("新ワーカーがワーカーになったら、同じ丸のまま引き継ぐ", () => {
  const after = advance(during, parts("v0.9.0"));
  expect(workers(after)).toEqual(["3 ワーカー v0.9.0 entering", "2 旧ワーカー v0.8.0 leaving"]);
  expect(workers(remove(after, 2))).toEqual(["3 ワーカー v0.9.0 entering"]);
});

test("取りやめたら、新ワーカーが消える", () => {
  expect(workers(advance(during, parts("v0.8.0")))).toEqual([
    "3 新ワーカー v0.9.0 leaving",
    "2 ワーカー v0.8.0 staying",
  ]);
});

test("新ワーカーを見ないままバージョンが変わったら、引き継いだとはみなさない", () => {
  expect(workers(advance(open(parts("v0.8.0")), parts("v0.9.0")))).toEqual([
    "2 ワーカー v0.9.0 staying",
  ]);
});

test("消えている途中に次のデプロイが来ても、別の丸として加わる", () => {
  const cancelled = advance(during, parts("v0.8.0"));
  expect(workers(advance(cancelled, parts("v0.8.0", "v0.9.1")))).toEqual([
    "4 新ワーカー v0.9.1 entering",
    "3 新ワーカー v0.9.0 leaving",
    "2 旧ワーカー v0.8.0 staying",
  ]);
});
