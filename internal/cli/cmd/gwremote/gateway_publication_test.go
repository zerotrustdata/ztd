// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gwremote

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/cmdtest"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
)

func TestShouldPublishViaGatewayWithoutHostExportConfig(t *testing.T) {
	fileSvc, _ := cmdtest.NewCmdTestEnv(t)
	original := GatewayHealthCheck
	GatewayHealthCheck = func() bool { return true }
	t.Cleanup(func() { GatewayHealthCheck = original })

	assert.False(t, isHostPublicFeedConfigured(context.Background(), fileSvc))
	assert.True(t, ShouldPublishViaGateway(context.Background(), fileSvc))
}

func TestShouldPublishViaGatewayReturnsFalseWhenGatewayUnhealthy(t *testing.T) {
	fileSvc, _ := cmdtest.NewCmdTestEnv(t)
	original := GatewayHealthCheck
	GatewayHealthCheck = func() bool { return false }
	t.Cleanup(func() { GatewayHealthCheck = original })

	assert.False(t, isHostPublicFeedConfigured(context.Background(), fileSvc))
	assert.False(t, ShouldPublishViaGateway(context.Background(), fileSvc))
}

func TestIsPublicFeedSequenceOutOfOrder(t *testing.T) {
	assert.True(t, isPublicFeedSequenceOutOfOrder(fmt.Errorf("gateway export batch: %w", constants.ErrPublicFeedSequenceOutOfOrder)))
	assert.False(t, isPublicFeedSequenceOutOfOrder(nil))
	assert.False(t, isPublicFeedSequenceOutOfOrder(fmt.Errorf("other error")))
}

func TestIsPublicFeedSnapshotNotFound(t *testing.T) {
	assert.True(t, isPublicFeedSnapshotNotFound(fmt.Errorf("snapshot lookup: %w", constants.ErrPublicFeedSnapshotNotFound)))
	assert.False(t, isPublicFeedSnapshotNotFound(nil))
}

func TestNewCampaignFeedExporter_RequiresHealthyGateway(t *testing.T) {
	cfg, _, fileSvc := cmdtest.SetupApproveSSETestEnv(t)
	cfg.Paths.Host = "http://127.0.0.1:1"

	_, err := NewCampaignFeedExporter(context.Background(), fileSvc, cfg)
	assert.ErrorIs(t, err, constants.ErrGatewayUnhealthy)
}

type stubPublicFeedAPIClient struct {
	postFn func(path string, payload any) ([]byte, error)
	getFn  func(path string) ([]byte, error)
}

func (s *stubPublicFeedAPIClient) Get(path string) ([]byte, error) {
	return s.getFn(path)
}

func (s *stubPublicFeedAPIClient) Post(path string, payload any) ([]byte, error) {
	return s.postFn(path, payload)
}

func (s *stubPublicFeedAPIClient) Put(string, any) ([]byte, error) { return nil, nil }
func (s *stubPublicFeedAPIClient) Delete(string) ([]byte, error)   { return nil, nil }
func (s *stubPublicFeedAPIClient) IsHealthy() bool                 { return true }
func (s *stubPublicFeedAPIClient) BaseURL() string                 { return "https://example.invalid" }
func (s *stubPublicFeedAPIClient) SetSessionToken(string)          {}

func TestRemoteGatewayCampaignFeedExporter_ServerAssignedAndLegacyFallback(t *testing.T) {
	t.Parallel()

	t.Run("server-assigned sequences update local records in one round trip", func(t *testing.T) {
		var sentSeqs []int64
		exporter := &remoteGatewayCampaignFeedExporter{
			client: &stubPublicFeedAPIClient{
				postFn: func(path string, payload any) ([]byte, error) {
					require.Equal(t, constants.APIPaths.PublicFeedBatches, path)
					batch := payload.([]models.PublicFeedRecord)
					for _, rec := range batch {
						sentSeqs = append(sentSeqs, rec.Sequence)
					}
					return json.Marshal(models.PublicFeedExportBatchResponse{HighWaterSequence: 102, FeedChainHash: "abc"})
				},
			},
		}
		records := []evaluation.CampaignPublicFeedRecord{
			{Sequence: 5, RecordType: models.PublicFeedRecordTypeEvent, RecordHash: "h1", RecordBytes: "{}"},
			{Sequence: 6, RecordType: models.PublicFeedRecordTypeEvent, RecordHash: "h2", RecordBytes: "{}"},
		}
		require.NoError(t, exporter.ExportBatch(context.Background(), records))
		assert.Equal(t, []int64{0, 0}, sentSeqs)
		assert.Equal(t, int64(101), records[0].Sequence)
		assert.Equal(t, int64(102), records[1].Sequence)
	})

	t.Run("legacy gateway rejecting sequence 0 falls back with bounded refresh retry", func(t *testing.T) {
		posts := 0
		highWater := int64(50)
		exporter := &remoteGatewayCampaignFeedExporter{
			client: &stubPublicFeedAPIClient{
				getFn: func(path string) ([]byte, error) {
					require.Equal(t, constants.APIPaths.PublicFeedSnapshot, path)
					return json.Marshal(models.PublicFeedSnapshot{HighWaterSequence: highWater})
				},
				postFn: func(path string, payload any) ([]byte, error) {
					posts++
					batch := payload.([]models.PublicFeedRecord)
					if batch[0].Sequence == 0 {
						return nil, constants.ErrPublicFeedSequenceOutOfOrder
					}
					// Simulate one concurrent writer advancing highWater before second try.
					if posts == 2 {
						highWater = 55
						return nil, constants.ErrPublicFeedSequenceOutOfOrder
					}
					require.Equal(t, int64(56), batch[0].Sequence)
					highWater = 56
					return json.Marshal(models.PublicFeedExportBatchResponse{HighWaterSequence: 56, FeedChainHash: "def"})
				},
			},
		}
		records := []evaluation.CampaignPublicFeedRecord{
			{Sequence: 1, RecordType: models.PublicFeedRecordTypeEvent, RecordHash: "h1", RecordBytes: "{}"},
		}
		require.NoError(t, exporter.ExportBatch(context.Background(), records))
		assert.Equal(t, 3, posts)
		assert.Equal(t, int64(56), records[0].Sequence)
	})
}

type stubGatewayRequestClient struct {
	doFn func(ctx context.Context, method, path string, body any) ([]byte, error)
}

func (s *stubGatewayRequestClient) DoRequestContext(ctx context.Context, method, path string, body any) ([]byte, error) {
	return s.doFn(ctx, method, path, body)
}

func TestResolvePublicMirrorOrigin_RemoteEndpointUsesSinglePortHTTPSByDefault(t *testing.T) {
	previous := PublicMirrorOrigin
	PublicMirrorOrigin = ""
	t.Cleanup(func() { PublicMirrorOrigin = previous })

	_, cfg := cmdtest.NewCmdTestEnv(t)
	config.SetEndpointOverride("enroll.opendevops.ai")
	t.Cleanup(func() { config.SetEndpointOverride("") })

	origin, err := ResolvePublicMirrorOrigin(cfg, "")
	require.NoError(t, err)
	assert.Empty(t, origin, "remote endpoint must default to the Gateway's mTLS HTTPS API, not plain HTTP :8082")

	explicit, err := ResolvePublicMirrorOrigin(cfg, "https://opendevops.ai/")
	require.NoError(t, err)
	assert.Equal(t, "https://opendevops.ai", explicit)
}

func TestGatewayCampaignMirrorProbe_DatasetLookupOverMTLS(t *testing.T) {
	t.Parallel()

	t.Run("present dataset returns true", func(t *testing.T) {
		probe := &gatewayCampaignMirrorProbe{
			client: &stubGatewayRequestClient{
				doFn: func(_ context.Context, method, path string, _ any) ([]byte, error) {
					require.Equal(t, "GET", method)
					require.Equal(t, constants.APIPaths.PublicFeedSnapshot+"?dataset=ds-live-run-1", path)
					return json.Marshal(models.PublicFeedSnapshot{SourceID: "gw", DatasetID: "ds-live-run-1", HighWaterSequence: 9})
				},
			},
		}
		present, err := probe.DatasetPresent(context.Background(), "ds-live-run-1")
		require.NoError(t, err)
		assert.True(t, present)
	})

	t.Run("not found returns false without error", func(t *testing.T) {
		probe := &gatewayCampaignMirrorProbe{
			client: &stubGatewayRequestClient{
				doFn: func(_ context.Context, _, _ string, _ any) ([]byte, error) {
					return nil, constants.ErrPublicFeedSnapshotNotFound
				},
			},
		}
		present, err := probe.DatasetPresent(context.Background(), "ds-live-missing")
		require.NoError(t, err)
		assert.False(t, present)
	})

	t.Run("pre-upgrade gateway omitting dataset_id reads as absent", func(t *testing.T) {
		probe := &gatewayCampaignMirrorProbe{
			client: &stubGatewayRequestClient{
				doFn: func(_ context.Context, _, _ string, _ any) ([]byte, error) {
					return json.Marshal(models.PublicFeedSnapshot{SourceID: "gw", HighWaterSequence: 9})
				},
			},
		}
		present, err := probe.DatasetPresent(context.Background(), "ds-live-run-1")
		require.NoError(t, err)
		assert.False(t, present)
	})
}

func TestFetchGatewayPublicMirrorBootstrapWithClient_DecodesBootstrap(t *testing.T) {
	t.Parallel()

	bootstrap, err := fetchGatewayPublicMirrorBootstrapWithClient(context.Background(), &stubGatewayRequestClient{
		doFn: func(_ context.Context, method, path string, _ any) ([]byte, error) {
			require.Equal(t, "GET", method)
			require.Equal(t, constants.APIPaths.PublicFeedBootstrap, path)
			return json.Marshal(models.PublicFeedBootstrap{
				Snapshot: models.PublicFeedSnapshot{SourceID: "gw", HighWaterSequence: 12, BatchCount: 3},
			})
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "gw", bootstrap.Snapshot.SourceID)
	assert.Equal(t, int64(12), bootstrap.Snapshot.HighWaterSequence)
	assert.Equal(t, 3, bootstrap.Snapshot.BatchCount)
}
