package sqsqueue

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
)

// RawConsumer reads a queue that isn't a dispatch queue (platform SES
// events, ADR-015 §2). Each body goes to the handler: a nil error deletes
// the message; an error leaves it for redelivery after the visibility
// timeout and, after the redrive count, the queue's DLQ.
type RawConsumer struct {
	c           *sqs.Client
	name        string
	wait        time.Duration
	visibility  time.Duration
	concurrency int
	log         *slog.Logger

	mu  sync.Mutex
	url string
}

// RawOptions configures a RawConsumer.
type RawOptions struct {
	Wait        time.Duration // long-poll wait (default 20 s)
	Visibility  time.Duration // default 60 s
	Concurrency int           // in-flight handlers (default 4)
	Log         *slog.Logger
}

// NewRawConsumer reads the queue with the given full name.
func NewRawConsumer(c *sqs.Client, name string, o RawOptions) *RawConsumer {
	if o.Wait <= 0 {
		o.Wait = 20 * time.Second
	}
	if o.Visibility <= 0 {
		o.Visibility = 60 * time.Second
	}
	if o.Concurrency <= 0 {
		o.Concurrency = 4
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	return &RawConsumer{c: c, name: name, wait: o.Wait, visibility: o.Visibility, concurrency: o.Concurrency, log: o.Log}
}

func (r *RawConsumer) queueURL(ctx context.Context) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.url != "" {
		return r.url, nil
	}
	out, err := r.c.GetQueueUrl(ctx, &sqs.GetQueueUrlInput{QueueName: aws.String(r.name)})
	if err != nil {
		return "", fmt.Errorf("sqsqueue: queue %s: %w", r.name, err)
	}
	r.url = aws.ToString(out.QueueUrl)
	return r.url, nil
}

// Consume runs until ctx is done.
func (r *RawConsumer) Consume(ctx context.Context, h func(ctx context.Context, body []byte) error) error {
	u, err := r.queueURL(ctx)
	if err != nil {
		return err
	}
	sem := make(chan struct{}, r.concurrency)
	var wg sync.WaitGroup
	defer wg.Wait()
	for ctx.Err() == nil {
		free := cap(sem) - len(sem)
		if free == 0 {
			select {
			case sem <- struct{}{}:
				<-sem
			case <-ctx.Done():
			}
			continue
		}
		out, err := r.c.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
			QueueUrl: aws.String(u), MaxNumberOfMessages: int32(min(free, 10)), //nolint:gosec // G115: ≤ 10
			WaitTimeSeconds:   int32(r.wait / time.Second),       //nolint:gosec // G115: ≤ 20
			VisibilityTimeout: int32(r.visibility / time.Second), //nolint:gosec // G115: small
		})
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			r.log.WarnContext(ctx, "sqs receive failed", slog.String("queue", r.name), slog.Any("error", err))
			select {
			case <-time.After(time.Second):
			case <-ctx.Done():
			}
			continue
		}
		for _, m := range out.Messages {
			body, handle, id := []byte(aws.ToString(m.Body)), aws.ToString(m.ReceiptHandle), aws.ToString(m.MessageId)
			sem <- struct{}{}
			wg.Add(1)
			go func() {
				defer func() { <-sem; wg.Done() }()
				if err := h(ctx, body); err != nil {
					r.log.WarnContext(ctx, "message left for redelivery", slog.String("queue", r.name),
						slog.String("message_id", id), slog.Any("error", err))
					return
				}
				if _, err := r.c.DeleteMessage(ctx, &sqs.DeleteMessageInput{QueueUrl: aws.String(u), ReceiptHandle: aws.String(handle)}); err != nil {
					r.log.WarnContext(ctx, "sqs delete failed", slog.String("queue", r.name), slog.Any("error", err))
				}
			}()
		}
	}
	return nil
}

// EnsureRawQueue creates a queue and its DLQ if missing (local dev and
// tests; Terraform owns them in AWS).
func EnsureRawQueue(ctx context.Context, c *sqs.Client, name string, visibility time.Duration, maxReceive int) error {
	dlq, err := c.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String(name + "-dlq")})
	if err != nil {
		return fmt.Errorf("sqsqueue: create dlq for %s: %w", name, err)
	}
	attrs, err := c.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl: dlq.QueueUrl, AttributeNames: []types.QueueAttributeName{types.QueueAttributeNameQueueArn},
	})
	if err != nil {
		return fmt.Errorf("sqsqueue: dlq arn for %s: %w", name, err)
	}
	redrive := fmt.Sprintf(`{"deadLetterTargetArn":%q,"maxReceiveCount":"%d"}`, attrs.Attributes[string(types.QueueAttributeNameQueueArn)], maxReceive)
	if _, err := c.CreateQueue(ctx, &sqs.CreateQueueInput{
		QueueName: aws.String(name),
		Attributes: map[string]string{
			string(types.QueueAttributeNameVisibilityTimeout): strconv.Itoa(int(visibility / time.Second)),
			string(types.QueueAttributeNameRedrivePolicy):     redrive,
		},
	}); err != nil {
		return fmt.Errorf("sqsqueue: create queue %s: %w", name, err)
	}
	return nil
}
