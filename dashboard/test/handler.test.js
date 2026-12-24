import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { DatabaseSync } from "node:sqlite";
import { test } from "node:test";
import { handle } from "../src/handler.js";
import { load, prepare, save } from "../src/history.js";

const NOW = Date.parse("2026-12-24T12:00:00Z");
const ACCESS = { aud: "app" };

const REPORT = JSON.parse(readFileSync(new URL("report.json", import.meta.url), "utf8"));

function memory() {
  const db = new DatabaseSync(":memory:");
  const kv = new Map();
  const storage = {
    sql: {
      exec(query, ...values) {
        const rows = db.prepare(query).all(...values);
        return { toArray: () => rows };
      },
    },
    kv: { put: (k, v) => void kv.set(k, structuredClone(v)), get: (k) => kv.get(k) },
  };
  prepare(storage);
  return { put: async (entry) => save(storage, entry), get: async (from) => load(storage, from) };
}

function post(body, type = "application/json") {
  return new Request("https://x.test/", { method: "POST", body, headers: { "Content-Type": type } });
}

const get = () => new Request("https://x.test/");

async function shown(report, later = 0) {
  const latest = memory();
  assert.equal((await handle(post(JSON.stringify(report)), latest, ACCESS, NOW)).status, 204);
  return (await handle(get(), latest, ACCESS, NOW + later)).text();
}

test("Access を通らない要求は、読みも書きも断る", async () => {
  const latest = memory();
  assert.equal((await handle(get(), latest, undefined, NOW)).status, 403);
  assert.equal((await handle(post(JSON.stringify(REPORT)), latest, undefined, NOW)).status, 403);
  assert.deepEqual(await latest.get(0), { entry: undefined, runs: [] });
});

test("送られた状態を出す", async () => {
  const html = await shown(REPORT, 60000);
  for (const want of ["動作中", "v0.8.0", "v0.7.4", "切り替え待ち", "12/24 19:12 起動", "v0.9.0", "<dd>1</dd>", "<dd>2</dd>", "<dd>3</dd>", "12/24 18:30", "reflect"]) {
    assert.ok(html.includes(want), want);
  }
});

test("報告が途切れたら、動作中とは出さない", async () => {
  assert.ok((await shown(REPORT, 3 * 60000)).includes('state good">動作中'));
  const html = await shown(REPORT, 3 * 60000 + 1);
  assert.ok(html.includes('state quiet">状態不明'));
  assert.ok(html.includes("報告がありません（最後は動作中）"));
  assert.ok(html.includes("3 分前"));
});

test("停止と応答なしを出し分け、バージョンと件数がなくても出す", async () => {
  assert.ok((await shown({ state: "down" })).includes("停止中"));
  assert.ok((await shown({ state: "silent" })).includes("応答なし"));
});

test("知らない項目は残さず、文字はそのまま HTML にしない", async () => {
  const latest = memory();
  const sent = { ...REPORT, message: "依頼の本文", errors: [{ at: "x", kind: "<script>" }] };
  await handle(post(JSON.stringify(sent)), latest, ACCESS, NOW);
  assert.ok(!JSON.stringify(await latest.get(0)).includes("依頼の本文"));
  const html = await (await handle(get(), latest, ACCESS, NOW)).text();
  assert.ok(html.includes("&lt;script&gt;") && !html.includes("<script>"));
});

test("読めない要求は断り、前の状態を残す", async () => {
  const latest = memory();
  await handle(post(JSON.stringify(REPORT)), latest, ACCESS, NOW);
  const before = await latest.get(0);
  for (const [request, status] of [
    [post("{"), 400],
    [post("null"), 400],
    [post('{"state":"other"}'), 400],
    [post(JSON.stringify(REPORT), "text/plain"), 415],
    [post(`"${"x".repeat(40000)}"`), 413],
    [new Request("https://x.test/", { method: "DELETE" }), 405],
    [new Request("https://x.test/other"), 404],
  ]) {
    assert.equal((await handle(request, latest, ACCESS, NOW)).status, status);
  }
  assert.deepEqual(await latest.get(0), before);
});

test("報告がまだなければ、そう出す", async () => {
  assert.ok((await (await handle(get(), memory(), ACCESS, NOW)).text()).includes("まだ届いていません"));
});

const MINUTE = 60000;
const DEPLOYED = REPORT.health;

async function history(steps, query = "", later = 0) {
  const kept = memory();
  for (const [minutes, over] of steps) {
    const report = { ...REPORT, ...over, health: { ...DEPLOYED, deploy: undefined, ...over?.health } };
    assert.equal((await handle(post(JSON.stringify(report)), kept, ACCESS, NOW + minutes * MINUTE)).status, 204);
  }
  const html = await (await handle(new Request(`https://x.test/${query}`), kept, ACCESS, NOW + later)).text();
  const lamps = [...html.matchAll(/<span class="name">(.*?)<\/span><b>(.*?)<\/b><span class="lamp [^"]*">(.*?)<\/span>/g)].map((m) => m.slice(1).join(" "));
  const bars = html
    .split('<div class="track">')
    .slice(1)
    .map((track) => [...track.matchAll(/<span class="bar (\w+)"[^>]*flex-grow:(\d+)"/g)].map((m) => `${m[1]} ${m[2] / 60}`));
  return { kept, html, lamps, bars };
}

const every = (from, to, over) => Array.from({ length: to - from + 1 }, (_, i) => [from + i, over]);

test("親プロセスと新旧のワーカーが、それぞれ今立っているかを出す", async () => {
  const lamps = async (deploy, state = "up", later = 0) => (await history([[0, { state, health: { deploy } }]], "", later)).lamps;
  const at = REPORT.last_alive;
  const waiting = { state: "waiting", version: "v0.9.0", at };
  const up = ["親プロセス v0.7.4 動作中", "ワーカー v0.8.0 動作中"];
  assert.deepEqual(await lamps(undefined), [...up, "新ワーカー  デプロイなし"]);
  assert.deepEqual(await lamps({ state: "preparing", at }), [...up, "新ワーカー  起動中"]);
  assert.deepEqual(await lamps(waiting), [...up, "新ワーカー v0.9.0 切り替え待ち"]);
  assert.deepEqual(await lamps({ ...waiting, state: "failed" }), [...up, "新ワーカー v0.9.0 デプロイ失敗"]);
  const unknown = ["親プロセス v0.7.4 不明", "ワーカー v0.8.0 不明", "新ワーカー v0.9.0 不明"];
  assert.deepEqual(await lamps(waiting, "silent"), unknown);
  assert.deepEqual(await lamps(waiting, "down"), unknown);
  assert.deepEqual(await lamps(waiting, "up", 3 * MINUTE + 1), unknown);
});

test("デプロイから切り替わるまでを、同じ時間の帯に並べる", async () => {
  const at = REPORT.last_alive;
  const { bars, html } = await history(
    [
      ...every(-60, -31),
      ...every(-30, -21, { health: { deploy: { state: "preparing", at } } }),
      ...every(-20, -11, { health: { deploy: { state: "waiting", version: "v0.9.0", at } } }),
      ...every(-10, 0, { health: { version: "v0.9.0", started_at: at } }),
    ],
    "?range=1h",
  );
  assert.deepEqual(bars, [["good 60"], ["good 50", "good 10"], ["none 30", "warn 10", "info 10", "none 10"]]);
  assert.ok(html.includes("<b>ワーカー v0.9.0 動作中</b><br>12/24 20:50 〜 12/24 21:00（10 分）・12/24 21:00 起動"));
  assert.ok(html.includes('href="?range=1h" aria-current'));
});

test("止まった時間と、報告のない時間を分けて帯に出す", async () => {
  const { bars } = await history([...every(-50, -41), ...every(-40, -36, { state: "silent" }), ...every(-35, -31, { state: "down" }), ...every(-10, 0)], "?range=1h");
  assert.deepEqual(bars[0], ["quiet 10", "good 10", "quiet 9", "quiet 21", "good 10"]);
  assert.deepEqual(bars[1], ["quiet 10", "good 10", "warn 5", "bad 4", "quiet 21", "good 10"]);
});

test("同じ状態が続く間は 1 行にまとめ、7 日より前は捨てる", async () => {
  const week = 7 * 24 * 60;
  const { kept } = await history([[-week - 1], [-week], [-3], [0]]);
  const { runs } = await kept.get(0);
  assert.deepEqual(runs.map((r) => [(r.since - NOW) / MINUTE, (r.until - NOW) / MINUTE]), [[-week - 1, -week], [-3, 0]]);
  await kept.put({ receivedAt: NOW + 1, report: runs[0] });
  assert.equal((await kept.get(0)).runs[0].until, NOW);
});

test("知らない範囲は 24 時間とみなす", async () => {
  for (const query of ["", "?range=x", "?range=toString"]) {
    assert.ok((await history([[0]], query)).html.includes('href="?range=24h" aria-current'), query);
  }
});

test("エラーは新しい順に、すべて出す", async () => {
  const errors = Array.from({ length: 20 }, (_, i) => ({ at: REPORT.last_alive, kind: `e${i + 1}` }));
  const kinds = [...(await shown({ ...REPORT, errors })).matchAll(/<\/time> e(\d+)<\/li>/g)].map((m) => Number(m[1]));
  assert.deepEqual(kinds, Array.from({ length: 20 }, (_, i) => 20 - i));
});
