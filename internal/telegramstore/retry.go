package telegramstore

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

var transientTelegramErrors = []string{
	"RPC_CALL_FAIL",
	"RPC_MCGET_FAIL",
	"WORKER_BUSY_TOO_LONG_RETRY",
	"STORAGE_CHOOSE_VOLUME_FAILED",
}

// isRetryableRPC reports whether input is safe to send again after a transient
// failure. channels.createChannel carries no random_id or other idempotency
// token, so a retry can create a second channel with the same title.
func isRetryableRPC(input bin.Encoder) bool {
	switch input.(type) {
	case *tg.ChannelsCreateChannelRequest:
		return false
	default:
		return true
	}
}

var transientTelegramMessages = []string{
	"timeout",
	"timedout",
	"no workers running",
	"memory limit exit",
	"connection dead",
	"engine was closed",
	"broken pipe",
	"connection reset by peer",
}

type skipRetryMiddlewareKey struct{}

// withSkipRetryMiddleware tells retryMiddleware to invoke next once without
// retrying. Callers that implement their own retry + target-rotation loop
// (such as multi-bot upload.getFile) use this to avoid burning a full attempt
// timeout on one failing target before rotating.
func withSkipRetryMiddleware(ctx context.Context) context.Context {
	return context.WithValue(ctx, skipRetryMiddlewareKey{}, true)
}

func shouldSkipRetryMiddleware(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	skip, _ := ctx.Value(skipRetryMiddlewareKey{}).(bool)
	return skip
}

type retryMiddleware struct{ max int }

func (m retryMiddleware) Handle(next tg.Invoker) telegram.InvokeFunc {
	return func(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
		if shouldSkipRetryMiddleware(ctx) {
			return next.Invoke(ctx, input, output)
		}
		var last error // the transient Telegram error being retried
		for attempt := 0; ; attempt++ {
			if err := ctx.Err(); err != nil {
				return deadlineWithCause(err, last)
			}
			err := next.Invoke(ctx, input, output)
			if err == nil {
				return nil
			}
			if ctx.Err() != nil {
				return deadlineWithCause(ctx.Err(), last)
			}
			if !isTransientTelegramError(err) {
				return err
			}
			// A transient failure can arrive after Telegram already applied
			// the request. Retrying an RPC without an idempotency token would
			// apply it twice.
			if !isRetryableRPC(input) {
				return err
			}
			last = err
			clientID, _ := ClientID(ctx)
			if attempt >= m.max {
				slog.WarnContext(ctx, "telegram.rpc_retry_exhausted",
					"client_id", clientID,
					"attempts", attempt,
					"error", err,
				)
				return err
			}
			delay := telegramRetryDelay(attempt)
			slog.DebugContext(ctx, "telegram.rpc_retry",
				"client_id", clientID,
				"attempt", attempt+1,
				"delay", delay,
				"error", err,
			)
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return deadlineWithCause(ctx.Err(), err)
			case <-timer.C:
			}
		}
	}
}

// deadlineWithCause keeps the Telegram error that was being retried when the caller's deadline
// ran out, so "Timeout" (-503) and friends aren't reported as a bare context deadline. A cancel
// stays a plain cancel: nobody is waiting for the reason.
func deadlineWithCause(ctxErr, last error) error {
	if errors.Is(ctxErr, context.DeadlineExceeded) && last != nil {
		return &retryDeadlineError{last: last, deadline: ctxErr}
	}
	return ctxErr
}

// retryDeadlineError is a deadline that ran out while a Telegram error was being retried: it
// reads as that error and matches both (errors.Is context.DeadlineExceeded, tgerr.As).
type retryDeadlineError struct{ last, deadline error }

func (e *retryDeadlineError) Error() string {
	return e.last.Error() + " (retried until the deadline)"
}

func (e *retryDeadlineError) Unwrap() []error { return []error{e.deadline, e.last} }

func telegramRetryDelay(attempt int) time.Duration {
	delay := 500 * time.Millisecond
	const maxDelay = 10 * time.Second
	for i := 0; i < attempt && delay < maxDelay; i++ {
		delay *= 2
	}
	if delay > maxDelay {
		return maxDelay
	}
	return delay
}

func isTransientTelegramError(err error) bool {
	if tgerr.Is(err, transientTelegramErrors...) {
		return true
	}
	message := strings.ToLower(err.Error())
	for _, fragment := range transientTelegramMessages {
		if strings.Contains(message, fragment) {
			return true
		}
	}
	return false
}

func newRetryMiddleware(max int) (telegram.Middleware, error) {
	if max < 0 {
		return nil, fmt.Errorf("Telegram retry count cannot be negative")
	}
	return retryMiddleware{max: max}, nil
}
