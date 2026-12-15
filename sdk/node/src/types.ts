import type { components } from "./generated/schema.js";

type S = components["schemas"];

/** One addressee. Give the fields the workflow's channels need. */
export interface Recipient {
  /** Your reference for this recipient, echoed back. */
  id?: string;
  /** Email and Outlook. */
  email?: string;
  /** SMS, E.164. */
  phone?: string;
  /** WhatsApp, E.164. */
  whatsapp?: string;
  /** Push, up to 10. */
  pushTokens?: string[];
  /** Slack user id. */
  slackUser?: string;
  /** Template locale, e.g. "en-IN". */
  locale?: string;
  /** IANA zone for quiet hours. */
  timezone?: string;
}

export interface TriggerInput {
  workflow: string;
  recipients: Recipient[];
  /** Validated against the workflow's payload schema. */
  payload?: Record<string, unknown>;
  /** Your metadata, never rendered. */
  context?: Record<string, unknown>;
  /** Narrows the workflow's channels. */
  channels?: string[];
  /** At most 7 days ahead; past means now. */
  scheduleAt?: Date | string;
  /** Makes retries safe. Generated when absent and returned in the result. */
  idempotencyKey?: string;
}

export interface ErrorDetail {
  code: string;
  message: string;
  /** When a limit resets (platform_sms_daily_limit). */
  retryAt?: Date;
}

export interface NotificationResult {
  id: string;
  channel: string;
  recipientRef?: string;
  status: string;
  /** Set when it was rejected at accept or failed. */
  error?: ErrorDetail;
}

export interface TriggerResult {
  runId: string;
  status: string;
  notifications: NotificationResult[];
  /** The key sent, generated if you gave none. */
  idempotencyKey: string;
  /** Notifications refused at accept; the others go out. */
  rejected(): NotificationResult[];
}

export interface Counts {
  total: number;
  pending: number;
  sent: number;
  delivered: number;
  failed: number;
  canceled: number;
  other: number;
}

export interface Run {
  id: string;
  workflow: string;
  status: string;
  source: string;
  createdAt: Date;
  scheduleAt?: Date;
  terminalAt?: Date;
  counts?: Counts;
  notifications: NotificationResult[];
}

export interface RunSummary {
  id: string;
  workflow: string;
  status: string;
  source: string;
  environment?: string;
  createdAt: Date;
  scheduleAt?: Date;
  terminalAt?: Date;
  counts: Counts;
}

export interface RunPage {
  runs: RunSummary[];
  /** Absent on the last page. */
  nextCursor?: string;
}

export interface ListRunsParams {
  workflow?: string;
  status?: string;
  from?: Date;
  to?: Date;
  /** 1-200, default 50. */
  limit?: number;
  /** RunPage.nextCursor of the previous page. */
  after?: string;
}

export interface NotificationEvent {
  type: string;
  at: Date;
  /** Redacted; never recipient data. */
  detail?: Record<string, unknown>;
}

/** A notification with its timeline. The recipient is masked; payload and rendered content are never returned. */
export interface Notification {
  id: string;
  runId: string;
  channel: string;
  status: string;
  recipientMasked: string;
  recipientRef?: string;
  attempt: number;
  /** The payload was purged; replay is no longer possible. */
  payloadExpired: boolean;
  replayOf?: string;
  lastError?: ErrorDetail;
  createdAt: Date;
  terminalAt?: Date;
  events: NotificationEvent[];
}

/** A workflow as callers see it: no ids, no template content. */
export interface Workflow {
  key: string;
  name: string;
  description?: string;
  status: string;
  payloadSchema?: Record<string, unknown>;
  /** Channels of enabled actions. */
  channels: string[];
  exposedToTerraform: boolean;
}

export interface WhoAmI {
  tenantId: string;
  applicationId: string;
  environmentId: string;
  environment: string;
  apiKeyId: string;
  apiKeyPrefix: string;
  scopes: string[];
}

// ---- conversions from wire types (internal)

const date = (s: string | null | undefined): Date | undefined => (s ? new Date(s) : undefined);

/** Assigns only defined values, as exactOptionalPropertyTypes wants. */
function defined<T extends object>(o: T): T {
  for (const k of Object.keys(o) as (keyof T)[]) if (o[k] === undefined) delete o[k];
  return o;
}

export function errorOf(e: S["ErrorDetail"] | null | undefined): ErrorDetail | undefined {
  if (!e) return undefined;
  return defined({ code: e.code, message: e.message, retryAt: date(e.retry_after) }) as ErrorDetail;
}

export function notificationRefs(ns: S["NotificationRef"][]): NotificationResult[] {
  return ns.map((n) => defined({ id: n.id, channel: n.channel, recipientRef: n.recipient_ref, status: n.status, error: errorOf(n.error) }) as NotificationResult);
}

export function countsOf(c: S["RunCounts"]): Counts {
  return { total: c.total, pending: c.pending, sent: c.sent, delivered: c.delivered, failed: c.failed, canceled: c.canceled, other: c.other };
}

export function runOf(r: S["Run"]): Run {
  return defined({
    id: r.id, workflow: r.workflow, status: r.status, source: r.source, createdAt: new Date(r.created_at),
    scheduleAt: date(r.schedule_at), terminalAt: date(r.terminal_at), counts: r.counts ? countsOf(r.counts) : undefined,
    notifications: notificationRefs(r.notifications),
  }) as Run;
}

export function runSummaryOf(r: S["RunSummary"]): RunSummary {
  return defined({
    id: r.id, workflow: r.workflow, status: r.status, source: r.source, environment: r.environment,
    createdAt: new Date(r.created_at), scheduleAt: date(r.schedule_at), terminalAt: date(r.terminal_at), counts: countsOf(r.counts),
  }) as RunSummary;
}

export function notificationOf(n: S["Notification"]): Notification {
  return defined({
    id: n.id, runId: n.run_id, channel: n.channel, status: n.status, recipientMasked: n.recipient_masked,
    recipientRef: n.recipient_ref, attempt: n.attempt, payloadExpired: n.payload_expired, replayOf: n.replay_of ?? undefined,
    lastError: errorOf(n.last_error), createdAt: new Date(n.created_at), terminalAt: date(n.terminal_at),
    events: n.events.map((e) => defined({ type: e.type, at: new Date(e.at), detail: e.detail as Record<string, unknown> | undefined }) as NotificationEvent),
  }) as Notification;
}

export function workflowOf(w: S["DataPlaneWorkflow"]): Workflow {
  return defined({
    key: w.key, name: w.name, description: w.description, status: w.status,
    payloadSchema: (w.payload_schema ?? undefined) as Record<string, unknown> | undefined, channels: [...w.channels], exposedToTerraform: w.exposed_to_terraform,
  }) as Workflow;
}

export function whoamiOf(w: S["WhoAmI"]): WhoAmI {
  return { tenantId: w.tenant_id, applicationId: w.application_id, environmentId: w.environment_id, environment: w.environment,
    apiKeyId: w.api_key_id, apiKeyPrefix: w.api_key_prefix, scopes: [...w.scopes] };
}

export function triggerBody(t: TriggerInput): S["TriggerRequest"] {
  const recipients = t.recipients.map((r) => defined({
    id: r.id, email: r.email, phone: r.phone, whatsapp: r.whatsapp, push_tokens: r.pushTokens?.length ? r.pushTokens : undefined,
    slack_user: r.slackUser, locale: r.locale, timezone: r.timezone,
  }));
  const at = t.scheduleAt === undefined ? undefined : t.scheduleAt instanceof Date ? t.scheduleAt.toISOString() : t.scheduleAt;
  return defined({
    workflow: t.workflow, recipients, payload: t.payload, context: t.context,
    channels: t.channels?.length ? t.channels : undefined, schedule_at: at,
  }) as unknown as S["TriggerRequest"];
}
