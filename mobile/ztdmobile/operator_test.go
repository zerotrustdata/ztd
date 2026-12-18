// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package ztdmobile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

type memoryKeyringBridge struct {
	mu   sync.Mutex
	key  []byte
	name string
}

func (m *memoryKeyringBridge) RetrieveMasterKey() ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.key) == 0 {
		return nil, nil
	}
	out := make([]byte, len(m.key))
	copy(out, m.key)
	return out, nil
}

func (m *memoryKeyringBridge) StoreMasterKey(key []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.key = make([]byte, len(key))
	copy(m.key, key)
	return nil
}

func (m *memoryKeyringBridge) DeleteMasterKey() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.key = nil
	return nil
}

func (m *memoryKeyringBridge) Name() string {
	if m.name != "" {
		return m.name
	}
	return "test-android-keystore"
}

func TestKeyringBridgeAdapter_EmptyRetrieveMapsToKeyNotFound(t *testing.T) {
	kr := &memoryKeyringBridge{}
	adapter, err := newKeyringBridgeAdapter(kr)
	require.NoError(t, err)

	_, err = adapter.RetrieveMasterKey()
	require.ErrorIs(t, err, constants.ErrKeyStoreKeyNotFound)

	secret := []byte("0123456789abcdef0123456789abcdef")
	require.NoError(t, adapter.StoreMasterKey(secret))

	got, err := adapter.RetrieveMasterKey()
	require.NoError(t, err)
	assert.Equal(t, secret, got)

	require.NoError(t, adapter.DeleteMasterKey())
	_, err = adapter.RetrieveMasterKey()
	require.ErrorIs(t, err, constants.ErrKeyStoreKeyNotFound)
}

func TestNewOperator_ValidatesRequiredConfiguration(t *testing.T) {
	base := testutil.TempDir(t)
	valid := func() Config {
		return Config{
			GatewayEndpoint:  "127.0.0.1",
			GatewayHTTPSPort: 8443,
			DeviceLinkKey:    "link-key-123",
			RuntimeDir:       filepath.Join(base, "runtime"),
			WorkspaceDir:     filepath.Join(base, "workspace"),
			DeviceID:         "android-device-01",
			DeviceName:       "Pixel-Test",
			EnableData:       true,
		}
	}

	_, err := NewOperator(nil, &memoryKeyringBridge{}, nil)
	require.ErrorIs(t, err, constants.ErrMissingRequiredField)

	cfg := valid()
	_, err = NewOperator(&cfg, nil, nil)
	require.ErrorIs(t, err, constants.ErrAndroidKeyringRequired)

	cases := []struct {
		name    string
		mutate  func(*Config)
		wantErr error
	}{
		{"missing endpoint", func(c *Config) { c.GatewayEndpoint = "" }, constants.ErrEndpointRequired},
		{"missing link key", func(c *Config) { c.DeviceLinkKey = "" }, constants.ErrDeviceLinkKeyRequired},
		{"missing device id", func(c *Config) { c.DeviceID = "" }, constants.ErrMobileDeviceIDRequired},
		{"same runtime and workspace dir", func(c *Config) { c.WorkspaceDir = c.RuntimeDir }, constants.ErrValidationFailed},
		{"workspace nested inside runtime dir", func(c *Config) { c.WorkspaceDir = filepath.Join(c.RuntimeDir, "nested") }, constants.ErrValidationFailed},
		{"runtime nested inside workspace dir", func(c *Config) { c.RuntimeDir = filepath.Join(c.WorkspaceDir, "nested") }, constants.ErrValidationFailed},
		{"no capabilities enabled", func(c *Config) { c.EnableData = false; c.EnableInference = false }, constants.ErrOperatorCapabilityInvalid},
		{"inference missing endpoint and managed", func(c *Config) { c.EnableInference = true }, constants.ErrMissingRequiredField},
		{"inference remote llama endpoint rejected", func(c *Config) {
			c.EnableInference = true
			c.LlamaCppEndpoint = "http://192.168.1.50:11480"
			c.LlamaCppModelRoot = filepath.Join(base, "models")
		}, constants.ErrValidationFailed},
		{"inference llama endpoint with userinfo rejected", func(c *Config) {
			c.EnableInference = true
			c.LlamaCppEndpoint = "http://user:pass@127.0.0.1:11480"
			c.LlamaCppModelRoot = filepath.Join(base, "models")
		}, constants.ErrValidationFailed},
		{"inference llama endpoint with file scheme rejected", func(c *Config) {
			c.EnableInference = true
			c.LlamaCppEndpoint = "file:///tmp/llama.sock"
			c.LlamaCppModelRoot = filepath.Join(base, "models")
		}, constants.ErrValidationFailed},
		{"inference model root overlapping workspace rejected", func(c *Config) {
			c.EnableInference = true
			c.LlamaCppEndpoint = "http://127.0.0.1:11480"
			c.LlamaCppModelRoot = filepath.Join(c.WorkspaceDir, "models")
		}, constants.ErrValidationFailed},
		{"inference missing model root", func(c *Config) {
			c.EnableInference = true
			c.LlamaCppEndpoint = "http://127.0.0.1:11480"
		}, constants.ErrInferenceLlamaCppModelRootRequired},
		{"invalid log level", func(c *Config) { c.LogLevel = "verbose" }, constants.ErrInvalidLogLevel},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := valid()
			tc.mutate(&c)
			_, err := NewOperator(&c, &memoryKeyringBridge{}, nil)
			require.ErrorIs(t, err, tc.wantErr)
		})
	}

	okCfg := valid()
	op, err := NewOperator(&okCfg, &memoryKeyringBridge{}, nil)
	require.NoError(t, err)
	assert.Equal(t, "stopped", op.State())
	assert.Equal(t, filepath.Join(base, "workspace"), op.WorkspaceDir())
	assert.Equal(t, constants.OperatorExecutionProfileWorkspaceOnly, op.buildServeOptions().ExecutionProfile)
}

func TestOperator_ListLocalModelsJSON(t *testing.T) {
	base := testutil.TempDir(t)
	modelRoot := filepath.Join(base, "models")
	require.NoError(t, os.MkdirAll(filepath.Join(modelRoot, "gemma"), constants.PermDirPrivate))
	require.NoError(t, os.WriteFile(filepath.Join(modelRoot, "gemma", "gemma-4-e2b.gguf"), []byte("gguf-bytes"), constants.PermFilePrivate))
	require.NoError(t, os.WriteFile(filepath.Join(modelRoot, "qwen-small.GGUF"), []byte("12345"), constants.PermFilePrivate))
	require.NoError(t, os.WriteFile(filepath.Join(modelRoot, "README.txt"), []byte("ignore"), constants.PermFilePrivate))

	cfg := Config{
		GatewayEndpoint:   "127.0.0.1",
		DeviceLinkKey:     "link-key-123",
		RuntimeDir:        filepath.Join(base, "runtime"),
		WorkspaceDir:      filepath.Join(base, "workspace"),
		DeviceID:          "android-device-01",
		EnableData:        true,
		EnableInference:   true,
		LlamaCppEndpoint:  "http://127.0.0.1:11480",
		LlamaCppModelRoot: modelRoot,
	}
	op, err := NewOperator(&cfg, &memoryKeyringBridge{}, nil)
	require.NoError(t, err)

	raw, err := op.ListLocalModelsJSON()
	require.NoError(t, err)

	var models []LocalModelInfo
	require.NoError(t, json.Unmarshal([]byte(raw), &models))
	require.Len(t, models, 2)
	assert.Equal(t, "gemma/gemma-4-e2b.gguf", models[0].RelPath)
	assert.Equal(t, int64(10), models[0].SizeBytes)
	assert.Equal(t, "qwen-small.GGUF", models[1].RelPath)
	assert.Equal(t, int64(5), models[1].SizeBytes)
}
