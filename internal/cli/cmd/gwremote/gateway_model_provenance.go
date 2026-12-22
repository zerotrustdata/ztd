// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gwremote

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/zerotrustdata/ztd/internal/cli/api"
	authcmd "github.com/zerotrustdata/ztd/internal/cli/cmd/auth"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/cli/sse"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

type remoteModelProvenanceClient struct {
	client     authcmd.APIClient
	stream     func() *sse.Client
	retryDelay time.Duration
	mu         sync.Mutex
	cache      map[string]*evalv1.ModelProvenanceAttestationWindow
}

// WatchRecorded reports every attestation-recorded event on the CLI session's
// Gateway SSE stream.
func (c *remoteModelProvenanceClient) WatchRecorded(ctx context.Context, connected func(), recorded func(string)) error {
	if c == nil {
		return fmt.Errorf("model provenance: watch attestations: %w", constants.ErrMissingRequiredField)
	}
	return watchEvidenceWindows(ctx, c.stream, constants.EventModelProvenanceAttestationRecorded, connected, recorded)
}

func (c *remoteModelProvenanceClient) Load(ctx context.Context, providerAttemptID string) (*evalv1.ModelProvenanceAttestationWindow, error) {
	if c == nil || c.client == nil || providerAttemptID == "" {
		return nil, constants.ErrNotFound
	}

	c.mu.Lock()
	if window := c.cache[providerAttemptID]; window != nil {
		c.mu.Unlock()
		return window, nil
	}
	c.mu.Unlock()

	body, err := getEvidenceWindowWithRetry(ctx, c.client, constants.APIPaths.InferenceModelProvenanceAttestations+providerAttemptID, c.retryDelay)
	if err != nil {
		return nil, fmt.Errorf("model provenance: gateway read: %w", err)
	}
	var resp models.ModelProvenanceResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrInvalidJSONResponse, err)
	}
	window := &evalv1.ModelProvenanceAttestationWindow{}
	if err := evalv1.UnmarshalCanonical(resp.Window, window); err != nil {
		return nil, fmt.Errorf("model provenance: decode window: %w", err)
	}

	c.mu.Lock()
	if c.cache == nil {
		c.cache = make(map[string]*evalv1.ModelProvenanceAttestationWindow)
	}
	c.cache[providerAttemptID] = window
	c.mu.Unlock()
	return window, nil
}

// newModelProvenanceRemote builds the Gateway client that reads model provenance
// attestation windows. Callers decide whether the Gateway is reachable first; see
// NewCampaignWitnessCapture.
func newModelProvenanceRemote(fileSvc fs.RuntimeFileService, cfg *config.Config) (evaluation.ModelProvenanceRemote, error) {
	client, err := api.NewClientWithTimeout(fileSvc, cfg, witnessEvidenceReadTimeout)
	if err != nil {
		return nil, fmt.Errorf("model provenance: create gateway client: %w", err)
	}
	return &remoteModelProvenanceClient{client: client, stream: client.NewSSEClient}, nil
}
