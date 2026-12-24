import { page } from "./page.js";
import { parseReport } from "./report.js";
import { RANGES } from "./timeline.js";

const MAX_BODY = 32 * 1024;

const HEADERS = {
  "Content-Type": "text/html; charset=utf-8",
  "Cache-Control": "no-store",
  "Content-Security-Policy": "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'",
  "Referrer-Policy": "no-referrer",
  "X-Content-Type-Options": "nosniff",
};

export async function handle(request, reports, access, now) {
  if (!access) {
    return new Response("Cloudflare Access を通っていません", { status: 403 });
  }
  const url = new URL(request.url);
  if (url.pathname !== "/") {
    return new Response("ありません", { status: 404 });
  }
  if (request.method === "GET") {
    const asked = url.searchParams.get("range");
    const range = Object.hasOwn(RANGES, asked) ? asked : "24h";
    return new Response(page(await reports.get(now - RANGES[range].span), now, range), { headers: HEADERS });
  }
  if (request.method !== "POST") {
    return new Response("使えないメソッドです", { status: 405, headers: { Allow: "GET, POST" } });
  }
  if (request.headers.get("Content-Type") !== "application/json") {
    return new Response("application/json で送ってください", { status: 415 });
  }
  const body = await request.text();
  if (body.length > MAX_BODY) {
    return new Response("大きすぎます", { status: 413 });
  }
  const report = parseReport(body);
  if (!report) {
    return new Response("読めない状態です", { status: 400 });
  }
  await reports.put({ receivedAt: now, report });
  return new Response(null, { status: 204 });
}
