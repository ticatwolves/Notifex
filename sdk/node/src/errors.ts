/** Error codes callers commonly branch on (docs/03 §Error codes). */
export const ErrorCodes = {
  validationFailed: "validation_failed",
  unauthenticated: "unauthenticated",
  forbidden: "forbidden",
  workflowNotFound: "workflow_not_found",
  workflowNotActive: "workflow_not_active",
  workflowNotExposed: "workflow_not_exposed",
  idempotencyConflict: "idempotency_conflict",
  scheduleHorizonExceeded: "schedule_horizon_exceeded",
  notFound: "not_found",
  conflict: "conflict",
  payloadExpired: "payload_expired",
  rateLimited: "rate_limited",
  platformSmsDailyLimit: "platform_sms_daily_limit",
  unavailable: "unavailable",
} as const;

/** One issue located in a template (template_invalid). */
export interface Problem {
  field: string;
  message: string;
  line?: number;
  column?: number;
}

/** An error answer from the API. */
export class NotifexError extends Error {
  override readonly name = "NotifexError";
  readonly status: number;
  readonly code: string;
  readonly requestId: string | undefined;
  /** The wait the API asked for (Retry-After), in milliseconds. */
  readonly retryAfterMs: number | undefined;
  /** When a per-notification limit resets (retry_after in the body). */
  readonly retryAt: Date | undefined;
  readonly details: Problem[];

  constructor(init: { status: number; code: string; message: string; requestId?: string | undefined; retryAfterMs?: number | undefined; retryAt?: Date | undefined; details?: Problem[] }) {
    super(`notifex: ${init.status} ${init.code}: ${init.message}${init.requestId ? ` (request ${init.requestId})` : ""}`);
    this.status = init.status;
    this.code = init.code;
    this.requestId = init.requestId;
    this.retryAfterMs = init.retryAfterMs;
    this.retryAt = init.retryAt;
    this.details = init.details ?? [];
  }
}

/** A missing or unsafe client setting, or invalid input caught before any request. */
export class NotifexConfigError extends Error {
  override readonly name = "NotifexConfigError";
}

/** A network failure (no answer from the API). `cause` holds the original error. */
export class NotifexNetworkError extends Error {
  override readonly name = "NotifexNetworkError";
}
