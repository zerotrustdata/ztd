// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build linux
// +build linux

package system

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestReadCPUStat(t *testing.T) {
	t.Parallel()
	stat, err := readCPUStat()

	require.NoError(t, err)
	require.NotNil(t, stat)

	assert.GreaterOrEqual(t, stat.user, int64(0))
	assert.GreaterOrEqual(t, stat.nice, int64(0))
	assert.GreaterOrEqual(t, stat.system, int64(0))
	assert.GreaterOrEqual(t, stat.idle, int64(0))
	assert.GreaterOrEqual(t, stat.iowait, int64(0))
	assert.GreaterOrEqual(t, stat.irq, int64(0))
	assert.GreaterOrEqual(t, stat.softirq, int64(0))

	total := stat.user + stat.nice + stat.system + stat.idle + stat.iowait + stat.irq + stat.softirq
	assert.Positive(t, total)
}

func TestCPUStatConsistency(t *testing.T) {
	t.Parallel()
	stat1, err := readCPUStat()
	require.NoError(t, err)

	stat2, err := readCPUStat()
	require.NoError(t, err)

	total1 := stat1.user + stat1.nice + stat1.system + stat1.idle + stat1.iowait + stat1.irq + stat1.softirq
	total2 := stat2.user + stat2.nice + stat2.system + stat2.idle + stat2.iowait + stat2.irq + stat2.softirq

	assert.GreaterOrEqual(t, total2, total1, "CPU time should be monotonically non-decreasing")
}

func TestReadOSReleaseField_KnownField(t *testing.T) {
	t.Parallel()
	name := readOSReleaseField("NAME")

	assert.NotEmpty(t, name)
	assert.NotEqual(t, "unknown", name)
}

func TestReadCgroupCPUQuota_V2AndV1(t *testing.T) {
	t.Parallel()

	t.Run("cgroup v2 finite quota", func(t *testing.T) {
		t.Parallel()
		root := testutil.TempDir(t)
		require.NoError(t, os.WriteFile(filepath.Join(root, "cpu.max"), []byte("400000 100000\n"), 0o600))
		cpus, ok := readCgroupCPUQuota(root)
		require.True(t, ok)
		assert.Equal(t, 4, cpus)
	})

	t.Run("cgroup v2 max unlimited", func(t *testing.T) {
		t.Parallel()
		root := testutil.TempDir(t)
		require.NoError(t, os.WriteFile(filepath.Join(root, "cpu.max"), []byte("max 100000\n"), 0o600))
		_, ok := readCgroupCPUQuota(root)
		assert.False(t, ok)
	})

	t.Run("cgroup v1 finite quota", func(t *testing.T) {
		t.Parallel()
		root := testutil.TempDir(t)
		require.NoError(t, os.MkdirAll(filepath.Join(root, "cpu"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(root, "cpu", "cpu.cfs_quota_us"), []byte("250000\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(root, "cpu", "cpu.cfs_period_us"), []byte("100000\n"), 0o600))
		cpus, ok := readCgroupCPUQuota(root)
		require.True(t, ok)
		assert.Equal(t, 3, cpus)
	})
}

func TestReadCgroupMemory_V2AndV1(t *testing.T) {
	t.Parallel()

	t.Run("cgroup v2 finite limit and current", func(t *testing.T) {
		t.Parallel()
		root := testutil.TempDir(t)
		require.NoError(t, os.WriteFile(filepath.Join(root, "memory.max"), []byte("8589934592\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(root, "memory.current"), []byte("474607616\n"), 0o600))
		limit, used, ok := readCgroupMemory(root)
		require.True(t, ok)
		assert.Equal(t, int64(8589934592), limit)
		assert.Equal(t, int64(474607616), used)
	})

	t.Run("cgroup v2 max unlimited", func(t *testing.T) {
		t.Parallel()
		root := testutil.TempDir(t)
		require.NoError(t, os.WriteFile(filepath.Join(root, "memory.max"), []byte("max\n"), 0o600))
		_, _, ok := readCgroupMemory(root)
		assert.False(t, ok)
	})

	t.Run("cgroup v1 finite limit and usage", func(t *testing.T) {
		t.Parallel()
		root := testutil.TempDir(t)
		require.NoError(t, os.MkdirAll(filepath.Join(root, "memory"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(root, "memory", "memory.limit_in_bytes"), []byte("4294967296\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(root, "memory", "memory.usage_in_bytes"), []byte("268435456\n"), 0o600))
		limit, used, ok := readCgroupMemory(root)
		require.True(t, ok)
		assert.Equal(t, int64(4294967296), limit)
		assert.Equal(t, int64(268435456), used)
	})
}
