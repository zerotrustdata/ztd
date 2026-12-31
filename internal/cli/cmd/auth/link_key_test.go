// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package authcmd

import (
	"bytes"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/cmdtest"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
)

type stubLinkKeyClient struct {
	APIClient
	gotPath string
	gotBody models.DeviceLinkKeyCreateRequest
	resp    models.DeviceLinkKeyCreateResponse
}

func (s *stubLinkKeyClient) Post(path string, body interface{}) ([]byte, error) {
	s.gotPath = path
	if req, ok := body.(models.DeviceLinkKeyCreateRequest); ok {
		s.gotBody = req
	}
	return json.Marshal(s.resp)
}

func TestLinkKeyCmd_MintsAndPrintsKey(t *testing.T) {
	fileSvc, cfg := cmdtest.NewCmdTestEnv(t)
	exp := time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC)
	client := &stubLinkKeyClient{
		resp: models.DeviceLinkKeyCreateResponse{
			Key:               "ztd_dlk_samplekey",
			KeyID:             "0123456789abcdef",
			ExpiresAt:         exp,
			TTLSeconds:        120,
			RootCAFingerprint: "abcdef",
			Keys: []models.DeviceLinkKeyIssued{
				{KeyID: "0123456789abcdef", LinkKey: "ztd_dlk_samplekey", ExpiresAt: exp},
			},
		},
	}

	t.Run("human readable output", func(t *testing.T) {
		cmd := LinkKeyCmdWithConfig(cmdtest.ConfigLoaderFor(cfg), MockClientFactory(client), cmdtest.FileSvcFactoryFor(fileSvc))
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		require.NoError(t, cmd.Execute())
		assert.Equal(t, constants.APIPaths.AuthDeviceLinkKeys, client.gotPath)
		assert.Equal(t, 120, client.gotBody.TTLSeconds)
		assert.Equal(t, 1, client.gotBody.Count)
		assert.Contains(t, out.String(), "Device Link Key: ztd_dlk_samplekey")
		assert.Contains(t, out.String(), "--link-key ztd_dlk_samplekey")
	})

	t.Run("quiet output prints only raw key", func(t *testing.T) {
		cmd := LinkKeyCmdWithConfig(cmdtest.ConfigLoaderFor(cfg), MockClientFactory(client), cmdtest.FileSvcFactoryFor(fileSvc))
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"--quiet", "--ttl", "1m"})
		require.NoError(t, cmd.Execute())
		assert.Equal(t, 60, client.gotBody.TTLSeconds)
		assert.Equal(t, "ztd_dlk_samplekey\n", out.String())
	})

	t.Run("scoped capabilities and external binding id", func(t *testing.T) {
		cmd := LinkKeyCmdWithConfig(cmdtest.ConfigLoaderFor(cfg), MockClientFactory(client), cmdtest.FileSvcFactoryFor(fileSvc))
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"--capabilities", "inference", "--external-binding-id", "listing-42"})
		require.NoError(t, cmd.Execute())
		assert.Equal(t, models.PlatformComponentOperator, client.gotBody.AllowedComponentKind)
		assert.Equal(t, constants.OperatorCapabilities{constants.OperatorCapabilityInference}, client.gotBody.AllowedCapabilities)
		assert.Equal(t, "listing-42", client.gotBody.ExternalBindingID)
		assert.Contains(t, out.String(), "--capabilities inference --link-key ztd_dlk_samplekey")
	})

	t.Run("scoped multi-capability flags", func(t *testing.T) {
		cmd := LinkKeyCmdWithConfig(cmdtest.ConfigLoaderFor(cfg), MockClientFactory(client), cmdtest.FileSvcFactoryFor(fileSvc))
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"--capabilities", "inference,provenance", "--external-binding-id", "node-multi-1"})
		require.NoError(t, cmd.Execute())
		assert.Equal(t, models.PlatformComponentOperator, client.gotBody.AllowedComponentKind)
		assert.Equal(t, constants.OperatorCapabilities{constants.OperatorCapabilityInference, constants.OperatorCapabilityProvenance}, client.gotBody.AllowedCapabilities)
		assert.Equal(t, "node-multi-1", client.gotBody.ExternalBindingID)
		assert.Contains(t, out.String(), "--capabilities inference,provenance --link-key ztd_dlk_samplekey")
	})

	t.Run("rejects invalid capabilities", func(t *testing.T) {
		cmd := LinkKeyCmdWithConfig(cmdtest.ConfigLoaderFor(cfg), PanickingClientFactory(), cmdtest.FileSvcFactoryFor(fileSvc))
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"--capabilities", "inference,bogus"})
		err := cmd.Execute()
		require.ErrorIs(t, err, constants.ErrOperatorCapabilityInvalid)
	})

	t.Run("json output emits structured response", func(t *testing.T) {
		cmd := LinkKeyCmdWithConfig(cmdtest.ConfigLoaderFor(cfg), MockClientFactory(client), cmdtest.FileSvcFactoryFor(fileSvc))
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"--json"})
		require.NoError(t, cmd.Execute())
		var decoded models.DeviceLinkKeyCreateResponse
		require.NoError(t, json.Unmarshal(out.Bytes(), &decoded))
		assert.Equal(t, client.resp.Key, decoded.Key)
		assert.Equal(t, client.resp.KeyID, decoded.KeyID)
		assert.Equal(t, client.resp.TTLSeconds, decoded.TTLSeconds)
		assert.Equal(t, client.resp.RootCAFingerprint, decoded.RootCAFingerprint)
		require.Len(t, decoded.Keys, 1)
		assert.Equal(t, client.resp.Keys[0].LinkKey, decoded.Keys[0].LinkKey)
	})

	t.Run("rejects out-of-bounds TTL", func(t *testing.T) {
		cmd := LinkKeyCmdWithConfig(cmdtest.ConfigLoaderFor(cfg), PanickingClientFactory(), cmdtest.FileSvcFactoryFor(fileSvc))
		cmd.SetArgs([]string{"--ttl", "10m"})
		err := cmd.Execute()
		require.ErrorIs(t, err, constants.ErrDeviceLinkKeyTTLInvalid)
	})

	t.Run("rejects out-of-bounds count", func(t *testing.T) {
		for _, countArg := range []string{"0", "-1", strconv.Itoa(constants.PlatformEnrollmentMaxLiveOperatorRequests + 1)} {
			cmd := LinkKeyCmdWithConfig(cmdtest.ConfigLoaderFor(cfg), PanickingClientFactory(), cmdtest.FileSvcFactoryFor(fileSvc))
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs([]string{"--count", countArg})
			err := cmd.Execute()
			require.ErrorIs(t, err, constants.ErrDeviceLinkKeyCountInvalid, "count=%s should fail", countArg)
		}
	})
}
