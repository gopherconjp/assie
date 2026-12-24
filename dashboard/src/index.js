import { DurableObject } from "cloudflare:workers";
import { handle } from "./handler.js";

export class Latest extends DurableObject {
  put(entry) {
    this.ctx.storage.kv.put("latest", entry);
  }

  get() {
    return this.ctx.storage.kv.get("latest");
  }
}

export default {
  fetch(request, env, ctx) {
    return handle(request, env.LATEST.getByName("latest"), ctx.access, Date.now());
  },
};
