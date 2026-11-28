// Command devreceipts plays SES for local load smokes (make load-smoke): it
// publishes an SES "Delivery" event, wrapped like an SNS notification, for
// every platform email of a tenant that is still `sent`, onto the local
// receipts queue. The dispatcher's receipts consumer then applies them the
// way it would in AWS (ADR-015 §2). Local only.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/google/uuid"

	"github.com/ticatwolves/notifex/internal/app"
	"github.com/ticatwolves/notifex/internal/config"
	"github.com/ticatwolves/notifex/internal/db"
	"github.com/ticatwolves/notifex/internal/dispatch/sqsqueue"
)

func main() { os.Exit(run()) }

func run() int {
	slug := flag.String("tenant", "acme-dev", "tenant slug")
	since := flag.String("since", "", "only notifications created at or after this RFC 3339 time")
	queue := flag.String("queue", "notifex-local-receipts-ses", "receipts queue name")
	flag.Parse()
	cfg, err := config.Load("devreceipts", app.Version)
	if err != nil {
		fmt.Fprintln(os.Stderr, "devreceipts: config:", err)
		return 2
	}
	if cfg.Env != config.EnvLocal {
		fmt.Fprintln(os.Stderr, "devreceipts only runs with NOTIFEX_ENV=local")
		return 2
	}
	// Never reach real AWS: the queue must be a local endpoint (ElasticMQ).
	if u, err := url.Parse(cfg.SQSEndpoint); cfg.SQSEndpoint == "" || err != nil ||
		(u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1" && u.Hostname() != "elasticmq") {
		fmt.Fprintln(os.Stderr, "devreceipts needs SQS_ENDPOINT pointing at local ElasticMQ (e.g. http://localhost:9324)")
		return 2
	}
	from, err := time.Parse(time.RFC3339, *since)
	if err != nil {
		fmt.Fprintln(os.Stderr, "devreceipts: -since must be an RFC 3339 time")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	sqlDB, err := db.Open(ctx, cfg.DatabaseURL, db.PoolConfig{})
	if err != nil {
		fmt.Fprintln(os.Stderr, "devreceipts: database:", err)
		return 1
	}
	defer func() { _ = sqlDB.Close() }()
	rows, err := sqlDB.QueryContext(ctx, `SELECT n.tenant_id, n.id FROM notifications n JOIN tenants t ON t.id = n.tenant_id
		WHERE t.slug = $1 AND n.created_at >= $2 AND n.channel = 'email' AND n.credential_mode = 'platform' AND n.status = 'sent'`, *slug, from)
	if err != nil {
		fmt.Fprintln(os.Stderr, "devreceipts: query:", err)
		return 1
	}
	type key struct{ tid, nid uuid.UUID }
	var keys []key
	for rows.Next() {
		var k key
		if err := rows.Scan(&k.tid, &k.nid); err != nil {
			fmt.Fprintln(os.Stderr, "devreceipts: scan:", err)
			return 1
		}
		keys = append(keys, k)
	}
	_ = rows.Close()

	client, err := sqsqueue.NewClient(ctx, cfg.AWSRegion, cfg.SQSEndpoint)
	if err != nil {
		fmt.Fprintln(os.Stderr, "devreceipts: sqs:", err)
		return 1
	}
	u, err := client.GetQueueUrl(ctx, &sqs.GetQueueUrlInput{QueueName: aws.String(*queue)})
	if err != nil {
		fmt.Fprintln(os.Stderr, "devreceipts: queue:", err)
		return 1
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	sent := 0
	for start := 0; start < len(keys); start += 10 {
		var entries []types.SendMessageBatchRequestEntry
		for i, k := range keys[start:min(start+10, len(keys))] {
			ses, _ := json.Marshal(map[string]any{
				"eventType": "Delivery",
				"mail": map[string]any{"messageId": "local-" + k.nid.String(), "timestamp": now,
					"tags": map[string][]string{"notification_id": {k.nid.String()}, "tenant_id": {k.tid.String()}}},
				"delivery": map[string]any{"timestamp": now},
			})
			body, _ := json.Marshal(map[string]string{"Type": "Notification", "MessageId": uuid.NewString(), "Message": string(ses)})
			entries = append(entries, types.SendMessageBatchRequestEntry{Id: aws.String(fmt.Sprint(i)), MessageBody: aws.String(string(body))})
		}
		out, err := client.SendMessageBatch(ctx, &sqs.SendMessageBatchInput{QueueUrl: u.QueueUrl, Entries: entries})
		if err != nil || len(out.Failed) > 0 {
			fmt.Fprintln(os.Stderr, "devreceipts: send failed:", err)
			return 1
		}
		sent += len(out.Successful)
	}
	fmt.Printf("published %d SES delivery events\n", sent)
	return 0
}
