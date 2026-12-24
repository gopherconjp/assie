import { document } from "./document";
import { type Entry, parseReport, type Snapshot } from "./report";

const MAX_BODY = 32 * 1024;

const COMMON = {
  "Cache-Control": "no-store",
  "X-Content-Type-Options": "nosniff",
};

const FILE = {
  ...COMMON,
  "Cache-Control": "private, max-age=31536000, immutable",
};

const HTML = {
  ...COMMON,
  "Content-Type": "text/html; charset=utf-8",
  "Content-Security-Policy":
    "default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'",
  "Referrer-Policy": "no-referrer",
};

export interface ClientFile {
  path: string;
  type: string;
  body: string;
}

export interface Context {
  latest: {
    put(entry: Entry): Promise<void>;
    get(): Promise<Entry | undefined>;
  };
  access: unknown;
  client: ClientFile[];
  now: number;
}

async function snapshot({ latest, client, now }: Context): Promise<Snapshot> {
  return { build: client.map((f) => f.path).join(" "), now, entry: (await latest.get()) ?? null };
}

function notAllowed(allow: string): Response {
  return new Response("使えないメソッドです", { status: 405, headers: { Allow: allow } });
}

async function receive(request: Request, { latest, now }: Context): Promise<Response> {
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
  await latest.put({ receivedAt: now, report });
  return new Response(null, { status: 204 });
}

export async function handle(request: Request, context: Context): Promise<Response> {
  if (!context.access) {
    return new Response("Cloudflare Access を通っていません", { status: 403 });
  }
  const { pathname } = new URL(request.url);
  const file = context.client.find((f) => f.path === pathname);
  if (file) {
    if (request.method !== "GET") return notAllowed("GET");
    return new Response(file.body, { headers: { ...FILE, "Content-Type": file.type } });
  }
  switch (pathname) {
    case "/":
      if (request.method === "GET") {
        return new Response(document(await snapshot(context), context.client), { headers: HTML });
      }
      return request.method === "POST" ? receive(request, context) : notAllowed("GET, POST");
    case "/latest":
      if (request.method !== "GET") return notAllowed("GET");
      return Response.json(await snapshot(context), { headers: COMMON });
    default:
      return new Response("ありません", { status: 404 });
  }
}
