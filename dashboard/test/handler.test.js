import assert from "node:assert/strict";
import { test } from "node:test";
import { handle } from "../src/handler.js";

const NOW = Date.parse("2026-12-24T12:00:00Z");
const ACCESS = { aud: "app" };

const REPORT = {
  state: "up",
  last_alive: "2026-12-24T21:00:00+09:00",
  health: {
    version: "v0.8.0",
    supervisor_version: "v0.7.4",
    started_at: "2026-12-24T19:12:07+09:00",
    deploy: { state: "waiting", version: "v0.9.0", at: "2026-12-24T20:00:00+09:00" },
    running: 1,
    waiting: 2,
    unanswered: 3,
  },
  errors: [{ at: "2026-12-24T18:30:00+09:00", kind: "reflect" }],
};

function memory() {
  let kept;
  return { put: async (v) => void (kept = v), get: async () => kept };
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
  assert.equal(await latest.get(), undefined);
});

test("送られた状態を出す", async () => {
  const html = await shown(REPORT);
  for (const want of ["動作中", "v0.8.0", "v0.7.4", "作業の終わりを待っている・v0.9.0", "<dd>1</dd>", "<dd>2</dd>", "<dd>3</dd>", "12/24 18:30", "reflect"]) {
    assert.ok(html.includes(want), want);
  }
});

test("合図が途切れたら、動作中とは出さない", async () => {
  assert.ok((await shown(REPORT, 3 * 60000)).includes('state good">動作中'));
  const html = await shown(REPORT, 3 * 60000 + 1);
  assert.ok(html.includes('state quiet">合図なし'));
  assert.ok(html.includes("3 分前"));
});

test("停止と応答なしを出し分け、版と件数がなくても出す", async () => {
  assert.ok((await shown({ state: "down" })).includes("停止中"));
  assert.ok((await shown({ state: "silent" })).includes("応答なし"));
});

test("知らない項目は残さず、文字はそのまま HTML にしない", async () => {
  const latest = memory();
  const sent = { ...REPORT, message: "依頼の本文", errors: [{ at: "x", kind: "<script>" }] };
  await handle(post(JSON.stringify(sent)), latest, ACCESS, NOW);
  assert.ok(!JSON.stringify(await latest.get()).includes("依頼の本文"));
  const html = await (await handle(get(), latest, ACCESS, NOW)).text();
  assert.ok(html.includes("&lt;script&gt;") && !html.includes("<script>"));
});

test("読めない要求は断り、前の状態を残す", async () => {
  const latest = memory();
  await handle(post(JSON.stringify(REPORT)), latest, ACCESS, NOW);
  const before = await latest.get();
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
  assert.equal(await latest.get(), before);
});

test("合図がまだなければ、そう出す", async () => {
  assert.ok((await (await handle(get(), memory(), ACCESS, NOW)).text()).includes("まだ届いていません"));
});
