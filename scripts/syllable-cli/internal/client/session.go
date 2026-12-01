package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"time"
)

// GetSession waits only for the documented pending-session response. Unknown IDs,
// authorization failures and database errors keep their usual response/error semantics.
// A zero budget returns the first response; an exhausted budget returns the last
// pending response, never a partial Session. The caller can report "still processing".
func (c *Client) GetSession(ctx context.Context, sessionID string, budget time.Duration) ([]byte, int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if budget < 0 {
		return nil, 0, fmt.Errorf("session wait timeout must not be negative")
	}
	requestCtx := ctx
	if budget > 0 {
		var cancel context.CancelFunc
		requestCtx, cancel = context.WithTimeout(ctx, budget)
		defer cancel()
	}
	path := "/api/v1/sessions/" + url.PathEscape(sessionID)
	var pending []byte
	for attempt := 0; ; attempt++ {
		data, status, headers, err := c.do(requestCtx, http.MethodGet, path, nil)
		if err != nil {
			if len(pending) > 0 && ctx.Err() == nil && errors.Is(requestCtx.Err(), context.DeadlineExceeded) {
				return pending, http.StatusAccepted, nil
			}
			return data, status, err
		}
		if status != http.StatusAccepted {
			return data, status, nil
		}
		var response struct {
			Code      string `json:"code"`
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal(data, &response) != nil || response.Code != "SESSION_NOT_YET_AVAILABLE" || response.SessionID != sessionID {
			return nil, status, fmt.Errorf("invalid pending session response")
		}
		pending = data
		if budget == 0 {
			return pending, status, nil
		}
		delay := sessionPendingDelay(attempt, headers, time.Now())
		deadline, _ := requestCtx.Deadline()
		if !time.Now().Add(delay).Before(deadline) {
			return pending, status, nil
		}
		timer := time.NewTimer(delay)
		select {
		case <-requestCtx.Done():
			timer.Stop()
			if ctx.Err() != nil {
				return nil, 0, ctx.Err()
			}
			return pending, status, nil
		case <-timer.C:
		}
	}
}

func sessionPendingDelay(attempt int, headers http.Header, now time.Time) time.Duration {
	backoff := min(30*time.Second, 2*time.Second*time.Duration(1<<min(attempt, 4)))
	delay := backoff + time.Duration(rand.Float64()*0.25*float64(backoff))
	if serverDelay, ok := retryAfter(headers, now); ok && serverDelay > delay {
		delay = serverDelay
	}
	return delay
}
