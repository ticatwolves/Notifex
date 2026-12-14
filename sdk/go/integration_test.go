//go:build integration

package notifex_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	notifex "github.com/ticatwolves/notifex/sdk/go"
)

// TestAgainstTheStack drives every operation against a running API with
// mock vendors: `make sdk-go-integration` (needs `make dev`). It uses the
// seeded "order_shipped" workflow (email and SMS).
func TestAgainstTheStack(t *testing.T) {
	if os.Getenv(notifex.EnvAPIKey) == "" || os.Getenv(notifex.EnvBaseURL) == "" {
		t.Skip("set NOTIFEX_API_URL and NOTIFEX_API_KEY (make sdk-go-integration)")
	}
	c, err := notifex.New()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	me, err := c.WhoAmI(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("key %s… in %s", me.APIKeyPrefix, me.Environment)

	wf, err := c.GetWorkflow(ctx, "order_shipped")
	if err != nil {
		t.Fatal(err)
	}
	if wf.Status != "active" || len(wf.Channels) == 0 {
		t.Fatalf("workflow %+v", wf)
	}
	var apiErr *notifex.Error
	if _, err = c.GetWorkflow(ctx, "no_such_workflow"); !errors.As(err, &apiErr) || apiErr.Code != notifex.CodeWorkflowNotFound {
		t.Fatalf("missing workflow: %v", err)
	}

	in := notifex.TriggerInput{
		Workflow: "order_shipped", Channels: []string{"email"},
		Payload:    map[string]any{"order_id": "SDK-GO-1", "tracking_url": "https://example.test/t"},
		Recipients: []notifex.Recipient{{ID: "with-email", Email: "sdk-go@example.test"}, {ID: "no-address"}},
	}
	res, err := c.Trigger(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if rej := res.Rejected(); len(rej) != 1 || rej[0].RecipientRef != "no-address" || rej[0].Error.Code != "recipient_missing" {
		t.Fatalf("rejected %+v", rej)
	}
	// The same idempotency key returns the same run.
	in.IdempotencyKey = res.IdempotencyKey
	again, err := c.Trigger(ctx, in)
	if err != nil || again.RunID != res.RunID {
		t.Fatalf("idempotent retry: %v, run %s vs %s", err, again.RunID, res.RunID)
	}

	// The good notification is dispatched by the mock vendor.
	var sentID string
	// Longer than the queue's 60 s visibility timeout: right after a dispatcher
	// restart, a message handed to the dead consumer's long poll reappears only then.
	for deadline := time.Now().Add(120 * time.Second); time.Now().Before(deadline); time.Sleep(time.Second) {
		run, err := c.GetRun(ctx, res.RunID)
		if err != nil {
			t.Fatal(err)
		}
		if run.Source != "sdk:go" {
			t.Fatalf("source %q, want sdk:go", run.Source)
		}
		for _, n := range run.Notifications {
			if n.RecipientRef == "with-email" && (n.Status == "sent" || n.Status == "delivered") {
				sentID = n.ID
			}
		}
		if sentID != "" {
			break
		}
	}
	if sentID == "" {
		t.Fatal("the notification wasn't sent within 120 s")
	}
	n, err := c.GetNotification(ctx, sentID)
	if err != nil || n.RecipientMasked == "" || len(n.Events) == 0 {
		t.Fatalf("notification %+v %v", n, err)
	}

	page, err := c.ListRuns(ctx, notifex.ListRunsParams{Workflow: "order_shipped", Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range page.Runs {
		found = found || r.ID == res.RunID
	}
	if !found {
		t.Fatal("the run isn't listed")
	}

	// A scheduled run can be canceled; cancel is idempotent.
	at := time.Now().Add(time.Hour)
	sched, err := c.Trigger(ctx, notifex.TriggerInput{Workflow: "order_shipped", Channels: []string{"email"}, ScheduleAt: &at,
		Payload: in.Payload, Recipients: []notifex.Recipient{{Email: "later@example.test"}}})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		run, err := c.CancelRun(ctx, sched.RunID)
		if err != nil || run.Status != "canceled" {
			t.Fatalf("cancel: %v %+v", err, run)
		}
	}

	// Replaying a failed notification creates a new one linked to it.
	var failedID string
	for _, r := range res.Notifications {
		if r.Error != nil {
			failedID = r.ID
		}
	}
	replay, err := c.ReplayNotification(ctx, failedID)
	if err != nil || replay.ReplayOf != failedID {
		t.Fatalf("replay: %v %+v", err, replay)
	}
}
