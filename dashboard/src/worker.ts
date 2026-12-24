import { DurableObject } from "cloudflare:workers";
import client from "virtual:client";
import { handle } from "./handler";
import type { Entry } from "./report";

export class Latest extends DurableObject {
  put(entry: Entry): void {
    this.ctx.storage.kv.put("latest", entry);
  }

  get(): Entry | undefined {
    return this.ctx.storage.kv.get<Entry>("latest");
  }
}

export default {
  fetch(request, _env, ctx) {
    return handle(request, {
      latest: ctx.exports.Latest.getByName("latest"),
      access: ctx.access,
      client,
      now: Date.now(),
    });
  },
} satisfies ExportedHandler;
