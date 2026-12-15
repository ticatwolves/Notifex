import { describe, expect, it } from "vitest";
import { ErrorCodes, Notifex, NotifexError, type TriggerInput } from "../src/index.js";

// Every operation against a running API with mock vendors:
// `make sdk-node-integration` (needs `make dev`). Uses the seeded
// "order_shipped" workflow. Skipped unless NOTIFEX_API_KEY is set.

const run = process.env["NOTIFEX_API_KEY"] && process.env["NOTIFEX_API_URL"] ? describe : describe.skip;

run("against the stack", () => {
  it("every operation", { timeout: 240_000 }, async () => {
    const c = new Notifex();
    const me = await c.whoami();
    expect(me.apiKeyPrefix).toHaveLength(12);

    const wf = await c.getWorkflow("order_shipped");
    expect(wf.status).toBe("active");
    const missing = await c.getWorkflow("no_such_workflow").catch((e: unknown) => e);
    expect(missing).toBeInstanceOf(NotifexError);
    expect((missing as NotifexError).code).toBe(ErrorCodes.workflowNotFound);

    const input: TriggerInput = {
      workflow: "order_shipped", channels: ["email"],
      payload: { order_id: "SDK-NODE-1", tracking_url: "https://example.test/t" },
      recipients: [{ id: "with-email", email: "sdk-node@example.test" }, { id: "no-address" }],
    };
    const res = await c.trigger(input);
    const rej = res.rejected();
    expect(rej.map((n) => [n.recipientRef, n.error?.code])).toEqual([["no-address", "recipient_missing"]]);
    const again = await c.trigger({ ...input, idempotencyKey: res.idempotencyKey });
    expect(again.runId).toBe(res.runId);

    let sentId: string | undefined;
    // Longer than the queue's 60 s visibility timeout: right after a dispatcher restart,
    // a message handed to the dead consumer's long poll reappears only then.
    for (let i = 0; i < 120 && !sentId; i++) {
      const r = await c.getRun(res.runId);
      expect(r.source).toBe("sdk:node");
      sentId = r.notifications.find((n) => n.recipientRef === "with-email" && (n.status === "sent" || n.status === "delivered"))?.id;
      if (!sentId) await new Promise((ok) => setTimeout(ok, 1000));
    }
    expect(sentId, "sent within 120 s").toBeDefined();
    const n = await c.getNotification(sentId!);
    expect(n.recipientMasked).not.toBe("");
    expect(n.events.length).toBeGreaterThan(0);

    const page = await c.listRuns({ workflow: "order_shipped", limit: 50 });
    expect(page.runs.some((r) => r.id === res.runId)).toBe(true);

    const sched = await c.trigger({ ...input, idempotencyKey: undefined, scheduleAt: new Date(Date.now() + 3_600_000), recipients: [{ email: "later@example.test" }] });
    for (let i = 0; i < 2; i++) expect((await c.cancelRun(sched.runId)).status).toBe("canceled");

    const failedId = res.notifications.find((x) => x.error)!.id;
    expect((await c.replayNotification(failedId)).replayOf).toBe(failedId);
  });
});
