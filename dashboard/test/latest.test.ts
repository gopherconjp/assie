import { afterEach, expect, test, vi } from "vitest";
import { fetchLatest } from "../src/latest";

const SNAPSHOT = { build: "a", now: 1, entry: null };

const answer = (res: unknown) => vi.stubGlobal("fetch", async () => res);

afterEach(() => {
  vi.unstubAllGlobals();
});

test("同じ画面のままなら、新しい状態を返す", async () => {
  answer(Response.json(SNAPSHOT));
  expect(await fetchLatest("a")).toEqual(SNAPSHOT);
});

test("画面が新しくなったか、Access の期限が切れたら、読み直す", async () => {
  for (const res of [
    Response.json({ ...SNAPSHOT, build: "b" }),
    { type: "opaqueredirect", status: 0 },
    new Response(null, { status: 401 }),
    new Response(null, { status: 403 }),
  ]) {
    answer(res);
    expect(await fetchLatest("a")).toBe("reload");
  }
});

test("取り直せなければ失敗にする", async () => {
  answer(new Response(null, { status: 500 }));
  await expect(fetchLatest("a")).rejects.toThrow("500");
});
