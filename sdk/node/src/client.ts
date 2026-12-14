import type { components } from "./generated/schema.js";
import { NotifexConfigError, NotifexError, NotifexNetworkError, type Problem } from "./errors.js";
import {
  notificationOf, notificationRefs, runOf, runSummaryOf, triggerBody, whoamiOf, workflowOf,
  type ListRunsParams, type Notification, type Run, type RunPage, type TriggerInput, type TriggerResult, type WhoAmI, type Workflow,
} from "./types.js";
import { uuidv7 } from "./uuid.js";

type S = components["schemas"];

/** The SDK version, sent as Notifex-Client: sdk:node/<VERSION>. */
export const VERSION = "0.1.0";

export interface RetryPolicy {
  /** Counts the first try; 1 disables retries. Default 3. */
  maxAttempts: number;
  /** Full-jitter exponential backoff bounds. Defaults 200 ms and 5 s. */
  baseDelayMs: number;
  maxDelayMs: number;
  /** The longest Retry-After waited out; a longer one is thrown. Default 30 s. */
  maxRetryAfterMs: number;
}

export const DEFAULT_RETRY: Readonly<RetryPolicy> = Object.freeze({ maxAttempts: 3, baseDelayMs: 200, maxDelayMs: 5000, maxRetryAfterMs: 30_000 });

export interface NotifexOptions {
  /** Default: process.env.NOTIFEX_API_KEY. */
  apiKey?: string;
  /** https, or http only for localhost, 127.0.0.1 and [::1]. Default: process.env.NOTIFEX_API_URL. */
  baseUrl?: string;
  /** Bounds each attempt. Default 30 s. Bound a whole call with `signal`. */
  timeoutMs?: number;
  retry?: Partial<RetryPolicy>;
  /** Replaces the global fetch (proxies, tests). */
  fetch?: typeof fetch;
  /** @internal Test seam: waits between attempts. Resolves false when aborted. */
  sleep?: (ms: number, signal?: AbortSignal) => Promise<boolean>;
}

export interface CallOptions {
  /** Aborts the call, retries included. */
  signal?: AbortSignal;
}

type Mode = "safe" | "unsent";

interface Req {
  method: "GET" | "POST";
  path: string;
  query?: URLSearchParams;
  body?: unknown;
  idempotencyKey?: string;
  mode?: Mode;
}

const LOOPBACK = new Set(["localhost", "127.0.0.1", "[::1]"]);
// Connection failures that prove the request never left (undici error codes).
const NEVER_SENT = new Set(["ECONNREFUSED", "ENOTFOUND", "EAI_AGAIN", "UND_ERR_CONNECT_TIMEOUT"]);
const INSPECT = Symbol.for("nodejs.util.inspect.custom");

function sleep(ms: number, signal?: AbortSignal): Promise<boolean> {
  return new Promise((resolve) => {
    if (signal?.aborted) return resolve(false);
    const t = setTimeout(() => { signal?.removeEventListener("abort", onAbort); resolve(true); }, ms);
    const onAbort = () => { clearTimeout(t); resolve(false); };
    signal?.addEventListener("abort", onAbort, { once: true });
  });
}

function parseBase(raw: string | undefined): string {
  if (!raw?.trim()) throw new NotifexConfigError("notifex: no base URL (baseUrl or NOTIFEX_API_URL)");
  let u: URL;
  try {
    u = new URL(raw.trim());
  } catch {
    throw new NotifexConfigError("notifex: base URL must be absolute, like https://api.example.com");
  }
  if (u.protocol === "http:" ? !LOOPBACK.has(u.hostname) : u.protocol !== "https:") {
    throw new NotifexConfigError("notifex: base URL must use https (plain http only for localhost)");
  }
  if (u.username || u.password || u.search || u.hash) {
    throw new NotifexConfigError("notifex: base URL must not carry credentials, a query or a fragment");
  }
  return u.origin + u.pathname.replace(/\/+$/, "");
}

function retryAfterMs(v: string | null, now: number): number | undefined {
  if (!v) return undefined;
  if (/^\d+$/.test(v)) return Number(v) * 1000;
  const t = Date.parse(v);
  return Number.isNaN(t) || t <= now ? undefined : t - now;
}

function neverSent(err: unknown): boolean {
  const code = (err as { cause?: { code?: string } })?.cause?.code;
  return code !== undefined && NEVER_SENT.has(code);
}

/** Client for the Notifex data plane (ADR-018). Safe to share. */
export class Notifex {
  readonly #key: string; // never logged, printed or put in an error
  readonly #base: string;
  readonly #timeoutMs: number;
  readonly #retry: RetryPolicy;
  readonly #fetch: typeof fetch;
  readonly #sleep: (ms: number, signal?: AbortSignal) => Promise<boolean>;

  constructor(opts: NotifexOptions = {}) {
    const key = (opts.apiKey ?? process.env["NOTIFEX_API_KEY"] ?? "").trim();
    if (!key) throw new NotifexConfigError("notifex: no API key (apiKey or NOTIFEX_API_KEY)");
    this.#key = key;
    this.#base = parseBase(opts.baseUrl ?? process.env["NOTIFEX_API_URL"]);
    this.#timeoutMs = opts.timeoutMs ?? 30_000;
    const r = opts.retry ?? {};
    this.#retry = {
      maxAttempts: r.maxAttempts && r.maxAttempts > 0 ? r.maxAttempts : DEFAULT_RETRY.maxAttempts,
      baseDelayMs: r.baseDelayMs && r.baseDelayMs > 0 ? r.baseDelayMs : DEFAULT_RETRY.baseDelayMs,
      maxDelayMs: r.maxDelayMs && r.maxDelayMs > 0 ? r.maxDelayMs : DEFAULT_RETRY.maxDelayMs,
      maxRetryAfterMs: r.maxRetryAfterMs && r.maxRetryAfterMs > 0 ? r.maxRetryAfterMs : DEFAULT_RETRY.maxRetryAfterMs,
    };
    this.#fetch = opts.fetch ?? globalThis.fetch;
    this.#sleep = opts.sleep ?? sleep;
  }

  /** Never shows the API key. */
  toString(): string {
    return `Notifex(${this.#base}, key redacted)`;
  }
  toJSON(): string {
    return this.toString();
  }
  [INSPECT](): string {
    return this.toString();
  }

  /** Identifies the API key: a connectivity and credential check. */
  async whoami(opts: CallOptions = {}): Promise<WhoAmI> {
    return whoamiOf(await this.#do<S["WhoAmI"]>({ method: "GET", path: "/v1/whoami" }, opts));
  }

  /**
   * Triggers a workflow. Always sends an idempotency key (generated when
   * absent) and reuses it on every retry, so a retried trigger never runs
   * twice. Check `rejected()` for notifications refused at accept.
   */
  async trigger(input: TriggerInput, opts: CallOptions = {}): Promise<TriggerResult> {
    if (!input?.workflow) throw new NotifexConfigError("notifex: workflow is required");
    if (!input.recipients?.length) throw new NotifexConfigError("notifex: at least one recipient is required");
    const idempotencyKey = input.idempotencyKey || uuidv7();
    const w = await this.#do<S["TriggerResponse"]>({ method: "POST", path: "/v1/trigger", body: triggerBody(input), idempotencyKey }, opts);
    const notifications = notificationRefs(w.notifications);
    return { runId: w.run_id, status: w.status, notifications, idempotencyKey, rejected: () => notifications.filter((n) => n.error) };
  }

  /** Describes a workflow of the key's application: status, payload schema, channels. */
  async getWorkflow(key: string, opts: CallOptions = {}): Promise<Workflow> {
    return workflowOf(await this.#do<S["DataPlaneWorkflow"]>({ method: "GET", path: `/v1/workflows/${this.#id("workflow key", key)}` }, opts));
  }

  /** Lists the key's environment's runs, newest first. */
  async listRuns(params: ListRunsParams = {}, opts: CallOptions = {}): Promise<RunPage> {
    const q = new URLSearchParams();
    if (params.workflow) q.set("workflow", params.workflow);
    if (params.status) q.set("status", params.status);
    if (params.from) q.set("from", params.from.toISOString());
    if (params.to) q.set("to", params.to.toISOString());
    if (params.limit) q.set("limit", String(params.limit));
    if (params.after) q.set("after", params.after);
    const w = await this.#do<S["RunList"]>({ method: "GET", path: "/v1/runs", query: q }, opts);
    const page: RunPage = { runs: w.data.map(runSummaryOf) };
    if (w.next_cursor) page.nextCursor = w.next_cursor;
    return page;
  }

  /** Returns a run of the key's environment with its notifications. */
  async getRun(id: string, opts: CallOptions = {}): Promise<Run> {
    return runOf(await this.#do<S["Run"]>({ method: "GET", path: `/v1/runs/${this.#id("run id", id)}` }, opts));
  }

  /** Cancels a run's pending notifications. Idempotent. Terraform keys can't cancel. */
  async cancelRun(id: string, opts: CallOptions = {}): Promise<Run> {
    return runOf(await this.#do<S["Run"]>({ method: "POST", path: `/v1/runs/${this.#id("run id", id)}/cancel` }, opts));
  }

  /** Returns a notification with its timeline. */
  async getNotification(id: string, opts: CallOptions = {}): Promise<Notification> {
    return notificationOf(await this.#do<S["Notification"]>({ method: "GET", path: `/v1/notifications/${this.#id("notification id", id)}` }, opts));
  }

  /**
   * Re-sends a failed, expired or sent_unconfirmed notification as a new one.
   * It has no idempotency key, so it is retried only when the request
   * provably wasn't processed (429, or a connection that never opened);
   * after a timeout, check with getRun before replaying again.
   */
  async replayNotification(id: string, opts: CallOptions = {}): Promise<Notification> {
    return notificationOf(await this.#do<S["Notification"]>(
      { method: "POST", path: `/v1/notifications/${this.#id("notification id", id)}/replay`, mode: "unsent" }, opts));
  }

  #id(name: string, v: string): string {
    if (!v) throw new NotifexConfigError(`notifex: ${name} is required`);
    return encodeURIComponent(v);
  }

  #backoff(attempt: number): number {
    const ceiling = Math.min(this.#retry.maxDelayMs, this.#retry.baseDelayMs * 2 ** Math.min(attempt - 1, 30));
    return Math.floor(Math.random() * ceiling);
  }

  async #do<T>(r: Req, opts: CallOptions): Promise<T> {
    const url = this.#base + r.path + (r.query && [...r.query].length ? `?${r.query}` : "");
    const headers: Record<string, string> = {
      Authorization: `Bearer ${this.#key}`,
      "Notifex-Client": `sdk:node/${VERSION}`,
      "User-Agent": `notifex-node/${VERSION}`,
      Accept: "application/json",
    };
    if (r.body !== undefined) headers["Content-Type"] = "application/json";
    if (r.idempotencyKey) headers["Idempotency-Key"] = r.idempotencyKey;
    const body = r.body === undefined ? undefined : JSON.stringify(r.body);
    const mode = r.mode ?? "safe";
    const aborted = () => new NotifexNetworkError(`notifex: ${r.method} ${r.path}: aborted`, { cause: opts.signal?.reason });

    for (let attempt = 1; ; attempt++) {
      if (opts.signal?.aborted) throw aborted();
      const signals = [AbortSignal.timeout(this.#timeoutMs), ...(opts.signal ? [opts.signal] : [])];
      let res: Response;
      try {
        res = await this.#fetch(url, { method: r.method, headers, body: body ?? null, signal: AbortSignal.any(signals), redirect: "error" });
      } catch (err) {
        if (opts.signal?.aborted) throw aborted();
        if (attempt >= this.#retry.maxAttempts || (mode === "unsent" && !neverSent(err))) {
          throw new NotifexNetworkError(`notifex: ${r.method} ${r.path}: ${(err as Error)?.message ?? "network error"}`, { cause: err });
        }
        if (!(await this.#sleep(this.#backoff(attempt), opts.signal))) throw aborted();
        continue;
      }
      if (res.ok) {
        return (await res.json()) as T;
      }
      const e = await this.#error(res);
      const retryable = res.status === 429 || (mode === "safe" && res.status >= 500);
      if (attempt >= this.#retry.maxAttempts || !retryable) throw e;
      let wait: number;
      if (e.retryAfterMs !== undefined) {
        if (e.retryAfterMs > this.#retry.maxRetryAfterMs) throw e;
        wait = e.retryAfterMs;
      } else if (e.retryAt) {
        const d = e.retryAt.getTime() - Date.now();
        if (d > this.#retry.maxRetryAfterMs) throw e;
        wait = d > 0 ? d : this.#backoff(attempt);
      } else {
        wait = this.#backoff(attempt);
      }
      if (!(await this.#sleep(wait, opts.signal))) throw aborted();
    }
  }

  async #error(res: Response): Promise<NotifexError> {
    let code = `http_${res.status}`;
    let message = res.statusText || "error";
    let requestId = res.headers.get("x-request-id") ?? undefined;
    let retryAt: Date | undefined;
    let details: Problem[] = [];
    try {
      const w = (await res.json()) as S["Error"];
      if (w?.error?.code) {
        ({ code, message } = w.error);
        requestId = w.error.request_id ?? requestId;
        retryAt = w.error.retry_after ? new Date(w.error.retry_after) : undefined;
        details = (w.error.details ?? []).map((d) => {
          const p: Problem = { field: d.field, message: d.message };
          if (d.line !== undefined) p.line = d.line;
          if (d.column !== undefined) p.column = d.column;
          return p;
        });
      }
    } catch {
      // not JSON: keep the HTTP status
    }
    return new NotifexError({ status: res.status, code, message, requestId, retryAfterMs: retryAfterMs(res.headers.get("retry-after"), Date.now()), retryAt, details });
  }
}
