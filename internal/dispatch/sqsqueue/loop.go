package sqsqueue

import (
	"context"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
)

// DefaultDrain is how long running handlers get to finish after shutdown
// begins before their context is cancelled (ADR-019 §2).
const DefaultDrain = 30 * time.Second

// receiveSlack bounds a long poll beyond its wait time.
const receiveSlack = 10 * time.Second

// loop is the receive loop shared by Queue and RawConsumer (ADR-019 §2).
//
// Cancelling the consume context means "stop receiving", not "abort":
//   - The long poll in flight runs on a context that survives the signal (it
//     is bounded by the wait time), because SQS may already have handed it
//     messages; abandoning it would hide them for the whole visibility
//     timeout. Whatever it returns after shutdown began is released at once
//     (visibility 0) without being started.
//   - Handlers run on their own context, cancelled only when the drain
//     deadline (counted from the signal) passes, so a send already talking
//     to a vendor can finish.
type loop struct {
	c           *sqs.Client
	url, name   string
	wait        time.Duration
	visibility  time.Duration
	concurrency int
	drain       time.Duration
	attrs       []types.MessageSystemAttributeName
	log         *slog.Logger
	// released counts messages handed back on shutdown.
	released func(n int)
}

// run receives until ctx is done, starting start(hctx, m) in a goroutine for
// each message, then drains.
func (l *loop) run(ctx context.Context, start func(hctx context.Context, m types.Message)) {
	hctx, cancelHandlers := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelHandlers()
	// The drain deadline counts from the shutdown signal, so the worst case
	// is max(long poll, drain), not their sum.
	stopTimer := context.AfterFunc(ctx, func() {
		time.AfterFunc(l.drain, func() {
			if hctx.Err() == nil {
				l.log.Warn("drain deadline passed; cancelling running handlers",
					slog.String("queue", l.name), slog.Duration("drain", l.drain))
				cancelHandlers()
			}
		})
	})
	defer stopTimer()
	sem := make(chan struct{}, l.concurrency)
	var wg sync.WaitGroup

	for ctx.Err() == nil {
		// Never ask for more messages than there are free handler slots.
		free := cap(sem) - len(sem)
		if free == 0 {
			select {
			case sem <- struct{}{}:
				<-sem
			case <-ctx.Done():
			}
			continue
		}
		rctx, cancelReceive := context.WithTimeout(context.WithoutCancel(ctx), l.wait+receiveSlack)
		out, err := l.c.ReceiveMessage(rctx, &sqs.ReceiveMessageInput{
			QueueUrl: aws.String(l.url), MaxNumberOfMessages: int32(min(free, 10)), //nolint:gosec // G115: ≤ 10
			WaitTimeSeconds:             int32(l.wait / time.Second),       //nolint:gosec // G115: ≤ 20
			VisibilityTimeout:           int32(l.visibility / time.Second), //nolint:gosec // G115: small
			MessageSystemAttributeNames: l.attrs,
		})
		cancelReceive()
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			l.log.WarnContext(ctx, "sqs receive failed", slog.String("queue", l.name), slog.Any("error", err))
			select {
			case <-time.After(time.Second):
			case <-ctx.Done():
			}
			continue
		}
		if ctx.Err() != nil {
			l.release(ctx, out.Messages)
			break
		}
		for _, m := range out.Messages {
			sem <- struct{}{}
			wg.Add(1)
			go func() {
				defer func() { <-sem; wg.Done() }()
				start(hctx, m)
			}()
		}
	}

	wg.Wait()
}

// release makes msgs visible again at once so another consumer takes them.
// Failure is harmless: they reappear after the visibility timeout.
func (l *loop) release(ctx context.Context, msgs []types.Message) {
	if len(msgs) == 0 {
		return
	}
	entries := make([]types.ChangeMessageVisibilityBatchRequestEntry, len(msgs))
	for i, m := range msgs {
		entries[i] = types.ChangeMessageVisibilityBatchRequestEntry{
			Id: aws.String(strconv.Itoa(i)), ReceiptHandle: m.ReceiptHandle, VisibilityTimeout: 0,
		}
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	out, err := l.c.ChangeMessageVisibilityBatch(rctx, &sqs.ChangeMessageVisibilityBatchInput{QueueUrl: aws.String(l.url), Entries: entries})
	failed := len(msgs)
	if err == nil {
		failed = len(out.Failed)
	}
	if n := len(msgs) - failed; n > 0 && l.released != nil {
		l.released(n)
	}
	if failed > 0 {
		l.log.WarnContext(ctx, "could not release messages on shutdown; they reappear after the visibility timeout",
			slog.String("queue", l.name), slog.Int("count", failed), slog.Any("error", err))
	}
}
