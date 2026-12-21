// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gwremote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	authcmd "github.com/zerotrustdata/ztd/internal/cli/cmd/auth"
	"github.com/zerotrustdata/ztd/internal/cli/sse"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/httpclient"
	"github.com/zerotrustdata/ztd/internal/models"
)

const (
	// witnessEvidenceReadTimeout bounds Gateway reads of witness observation and
	// provenance payloads, which can include large multi-turn attempt bodies over WAN.
	witnessEvidenceReadTimeout        = 30 * time.Second
	witnessEvidenceReadMaxAttempts    = 3
	witnessEvidenceReadRetryBaseDelay = 250 * time.Millisecond
)

// getEvidenceWindowWithRetry fetches a witness evidence JSON payload from the
// Gateway, retrying bounded transient transport/timeout/5xx errors without
// retrying 404/4xx or honoring past caller cancellation.
func getEvidenceWindowWithRetry(ctx context.Context, client authcmd.APIClient, path string, baseDelay time.Duration) ([]byte, error) {
	if baseDelay <= 0 {
		baseDelay = witnessEvidenceReadRetryBaseDelay
	}
	var lastErr error
	for attempt := 1; attempt <= witnessEvidenceReadMaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		body, err := client.Get(path)
		if err == nil {
			return body, nil
		}
		lastErr = err
		if attempt == witnessEvidenceReadMaxAttempts || !isRetryableEvidenceReadError(err) || ctx.Err() != nil {
			return nil, err
		}
		delay := baseDelay * time.Duration(attempt)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	return nil, lastErr
}

func isRetryableEvidenceReadError(err error) bool {
	if err == nil {
		return false
	}
	var statusErr *httpclient.StatusError
	if errors.As(err, &statusErr) {
		switch statusErr.StatusCode {
		case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		default:
			return false
		}
	}
	if errors.Is(err, constants.ErrHTTPResponseReadFailed) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// watchEvidenceWindows follows the CLI session's Gateway SSE stream,
// reconnecting with backoff, and reports the provider attempt ID of every
// eventType evidence-recorded event. connected runs on each (re)connect. It
// stops when ctx ends or the Gateway rejects the CLI session.
func watchEvidenceWindows(ctx context.Context, newStream func() *sse.Client, eventType constants.EventType, connected func(), recorded func(string)) error {
	if newStream == nil || connected == nil || recorded == nil {
		return fmt.Errorf("watch %s: %w", eventType, constants.ErrMissingRequiredField)
	}
	stream := newStream()
	stream.SetReconnectOnClose(true)
	stream.SetOnConnect(connected)
	var terminal error
	stream.SetOnDisconnect(func(err error) {
		if errors.Is(err, constants.ErrCLISessionRefreshRequired) {
			terminal = err
		}
	})
	stream.Run(ctx, func(rawType, data string) {
		event, ok := sse.DecodeEvent(rawType, data)
		if !ok || event.Type != string(eventType) {
			return
		}
		var update models.EvidenceWindowRecorded
		if json.Unmarshal(event.Data, &update) != nil || update.ProviderAttemptID == "" {
			return
		}
		recorded(update.ProviderAttemptID)
	})
	if terminal != nil {
		return fmt.Errorf("watch %s: %w", eventType, terminal)
	}
	return nil
}
