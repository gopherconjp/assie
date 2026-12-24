import { DurableObject } from "cloudflare:workers";
import { handle } from "./handler.js";
import { load, prepare, save } from "./history.js";

export class Reports extends DurableObject {
  constructor(ctx, env) {
    super(ctx, env);
    prepare(ctx.storage);
  }

  put(entry) {
    save(this.ctx.storage, entry);
  }

  get(from) {
    return load(this.ctx.storage, from);
  }
}

export default {
  fetch(request, env, ctx) {
    return handle(request, env.REPORTS.getByName("reports"), ctx.access, Date.now());
  },
};
