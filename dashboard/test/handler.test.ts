import { expect, test } from "vitest";
import { handle } from "../src/handler";
import type { Entry, Snapshot } from "../src/report";
import REPORT from "./report.json";

const NOW = Date.parse("2026-12-24T12:00:00Z");
const ACCESS = { aud: "app" };
const CLIENT = [
  { path: "/client-1.js", type: "text/javascript", body: "script" },
  { path: "/client-1.css", type: "text/css", body: "style" },
];

function memory() {
  let kept: Entry | undefined;
  return {
    put: async (v: Entry) => {
      kept = v;
    },
    get: async () => kept,
  };
}

type Memory = ReturnType<typeof memory>;

const send = (request: Request, latest: Memory, access: unknown = ACCESS, now = NOW) =>
  handle(request, { latest, access, client: CLIENT, now });

const get = (path = "/") => new Request(`https://x.test${path}`);

const post = (body: string, type = "application/json") =>
  new Request("https://x.test/", { method: "POST", body, headers: { "Content-Type": type } });

async function shown(report: object, later = 0): Promise<string> {
  const latest = memory();
  expect((await send(post(JSON.stringify(report)), latest)).status).toBe(204);
  return (await send(get(), latest, ACCESS, NOW + later)).text();
}

test("Access を通らない要求は、読みも書きも断る", async () => {
  const latest = memory();
  const requests = [
    get(),
    get("/latest"),
    get("/client-1.js"),
    get("/client-1.css"),
    post(JSON.stringify(REPORT)),
  ];
  for (const request of requests) {
    expect(
      (await handle(request, { latest, access: undefined, client: CLIENT, now: NOW })).status,
    ).toBe(403);
  }
  expect(await latest.get()).toBeUndefined();
});

test("送られた状態を出す", async () => {
  const html = await shown(REPORT);
  for (const want of [
    "動作中",
    "v0.8.0",
    "v0.7.4",
    "切り替え待ち",
    "12/24 19:12 起動",
    "切り替え待ち 12/24 20:00",
    "<dd>1</dd>",
    "<dd>2</dd>",
    "<dd>3</dd>",
    "12/24 18:30",
    "reflect",
  ]) {
    expect(html).toContain(want);
  }
});

test("報告が途切れたら、動作中とは出さない", async () => {
  expect(await shown(REPORT, 3 * 60000)).toContain('state good">動作中');
  const html = await shown(REPORT, 3 * 60000 + 1);
  expect(html).toContain('state quiet">状態不明');
  expect(html).toContain("報告がありません（最後は動作中）");
  expect(html).toContain("3 分前");
});

test("停止と応答なしを出し分け、バージョンと件数がなくても出す", async () => {
  expect(await shown({ state: "down" })).toContain("停止中");
  expect(await shown({ state: "silent" })).toContain("応答なし");
});

test("知らない項目は残さず、文字はそのまま HTML にしない", async () => {
  const latest = memory();
  const errors = [{ at: "x", kind: "</script><script>", err: "発言の中身" }];
  await send(post(JSON.stringify({ ...REPORT, message: "依頼の本文", errors })), latest);
  const kept = JSON.stringify(await latest.get());
  expect(kept).not.toContain("依頼の本文");
  expect(kept).not.toContain("発言の中身");
  const html = await (await send(get(), latest)).text();
  expect(html).toContain("&lt;/script&gt;&lt;script&gt;");
  expect(html).not.toContain("<script>");
  const data = html.match(/id="snapshot">(.*?)<\/script>/)?.[1] ?? "";
  expect((JSON.parse(data) as Snapshot).entry).toEqual(await latest.get());
});

test("読めない要求は断り、前の状態を残す", async () => {
  const latest = memory();
  await send(post(JSON.stringify(REPORT)), latest);
  const before = await latest.get();
  const cases: [Request, number][] = [
    [post("{"), 400],
    [post("null"), 400],
    [post('{"state":"other"}'), 400],
    [post(JSON.stringify(REPORT), "text/plain"), 415],
    [post(`"${"x".repeat(40000)}"`), 413],
    [new Request("https://x.test/", { method: "DELETE" }), 405],
    [new Request("https://x.test/latest", { method: "POST" }), 405],
    [get("/other"), 404],
  ];
  for (const [request, status] of cases) {
    expect((await send(request, latest)).status).toBe(status);
  }
  expect(await latest.get()).toBe(before);
});

test("報告がまだなければ、そう出す", async () => {
  expect(await (await send(get(), memory())).text()).toContain("まだ届いていません");
});

const nodes = async (deploy?: object, state = "up", later = 0) => {
  const html = await shown({ ...REPORT, state, health: { ...REPORT.health, deploy } }, later);
  const edges = [...html.matchAll(/<g [^>]*class="edge (.*?)">/g)].map((m) => m[1]).join(" / ");
  return [...[...html.matchAll(/<title>(?!assie)(.*?)<\/title>/g)].map((m) => m[1]), edges];
};

const lost = (watch: string, worker: string) => [
  watch,
  "親プロセス v0.7.4 不明",
  `旧ワーカー v0.8.0 ${worker} 12/24 19:12 起動`,
  "新ワーカー v0.9.0 不明 12/24 20:00",
];

test("プロセスのつながりと、それぞれの状態を出す", async () => {
  const at = "2026-12-24T20:00:00+09:00";
  const waiting = { state: "waiting", version: "v0.9.0", at };
  const up = ["見張り 動作中", "親プロセス v0.7.4 動作中"];
  const old = "旧ワーカー v0.8.0 動作中 12/24 19:12 起動";
  expect(await nodes()).toEqual([
    ...up,
    "ワーカー v0.8.0 動作中 12/24 19:12 起動",
    "good live / good live",
  ]);
  expect(await nodes({ state: "preparing", at })).toEqual([
    ...up,
    old,
    "新ワーカー — 起動中 12/24 20:00",
    "good live / good live / warn live",
  ]);
  expect(await nodes(waiting)).toEqual([
    ...up,
    old,
    "新ワーカー v0.9.0 切り替え待ち 12/24 20:00",
    "good live / good live / info live",
  ]);
  expect(await nodes({ ...waiting, state: "failed" })).toEqual([
    ...up,
    old,
    "新ワーカー v0.9.0 デプロイ失敗 12/24 20:00",
    "good live / good live / bad",
  ]);
  expect(await nodes(waiting, "silent")).toEqual([
    ...lost("見張り 動作中", "応答なし"),
    "warn / warn / quiet",
  ]);
  expect(await nodes(waiting, "down")).toEqual([
    ...lost("見張り 動作中", "停止中"),
    "bad / bad / quiet",
  ]);
  expect(await nodes(waiting, "up", 3 * 60000 + 1)).toEqual([
    ...lost("見張り 報告なし", "不明"),
    "quiet / quiet / quiet",
  ]);
});

test("エラーは新しい順に、すべて出す", async () => {
  const errors = Array.from({ length: 20 }, (_, i) => ({
    at: REPORT.last_alive,
    kind: `e${i + 1}`,
  }));
  const html = await shown({ ...REPORT, errors });
  const kinds = [...html.matchAll(/<\/time> e(\d+)<\/li>/g)].map((m) => Number(m[1]));
  expect(kinds).toEqual(Array.from({ length: 20 }, (_, i) => 20 - i));
});

test("スクリプトとスタイルを配り、自分の配信元だけを許す", async () => {
  const page = await send(get(), memory());
  expect(page.headers.get("Content-Security-Policy")).toContain("script-src 'self'");
  const html = await page.text();
  for (const { path, type, body } of CLIENT) {
    expect(html).toContain(path);
    const res = await send(get(path), memory());
    expect(res.headers.get("Content-Type")).toBe(type);
    expect(await res.text()).toBe(body);
  }
});
