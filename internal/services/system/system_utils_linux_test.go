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

	"github.com/zerotrustdata/ztd/internal/constants"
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
		require.NoError(t, os.WriteFile(filepath.Join(root, "cpu.max"), []byte("400000 100000\n"), constants.PermFilePrivate))
		cpus, ok := readCgroupCPUQuota(root)
		require.True(t, ok)
		assert.Equal(t, 4, cpus)
	})

	t.Run("cgroup v2 max unlimited", func(t *testing.T) {
		t.Parallel()
		root := testutil.TempDir(t)
		require.NoError(t, os.WriteFile(filepath.Join(root, "cpu.max"), []byte("max 100000\n"), constants.PermFilePrivate))
		_, ok := readCgroupCPUQuota(root)
		assert.False(t, ok)
	})

	t.Run("cgroup v2 nested hierarchy picks tightest quota", func(t *testing.T) {
		t.Parallel()
		root := testutil.TempDir(t)
		parent := filepath.Join(root, "kubepods.slice")
		leaf := filepath.Join(parent, "pod123.scope")
		require.NoError(t, os.MkdirAll(leaf, constants.PermDirPrivate))
		require.NoError(t, os.WriteFile(filepath.Join(root, "cpu.max"), []byte("max 100000\n"), constants.PermFilePrivate))
		require.NoError(t, os.WriteFile(filepath.Join(parent, "cpu.max"), []byte("200000 100000\n"), constants.PermFilePrivate))
		require.NoError(t, os.WriteFile(filepath.Join(leaf, "cpu.max"), []byte("400000 100000\n"), constants.PermFilePrivate))

		procFile := filepath.Join(testutil.TempDir(t), "cgroup")
		require.NoError(t, os.WriteFile(procFile, []byte("0::/kubepods.slice/pod123.scope\n"), constants.PermFilePrivate))

		cpus, ok := readCgroupCPUQuotaWithProc(root, procFile)
		require.True(t, ok)
		assert.Equal(t, 2, cpus)
	})

	t.Run("cgroup v1 finite quota", func(t *testing.T) {
		t.Parallel()
		root := testutil.TempDir(t)
		require.NoError(t, os.MkdirAll(filepath.Join(root, "cpu"), constants.PermDirPrivate))
		require.NoError(t, os.WriteFile(filepath.Join(root, "cpu", "cpu.cfs_quota_us"), []byte("250000\n"), constants.PermFilePrivate))
		require.NoError(t, os.WriteFile(filepath.Join(root, "cpu", "cpu.cfs_period_us"), []byte("100000\n"), constants.PermFilePrivate))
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
		require.NoError(t, os.WriteFile(filepath.Join(root, "memory.max"), []byte("8589934592\n"), constants.PermFilePrivate))
		require.NoError(t, os.WriteFile(filepath.Join(root, "memory.current"), []byte("474607616\n"), constants.PermFilePrivate))
		limit, used, ok := readCgroupMemory(root)
		require.True(t, ok)
		assert.Equal(t, int64(8589934592), limit)
		assert.Equal(t, int64(474607616), used)
	})

	t.Run("cgroup v2 subtracts inactive_file and clamps at zero", func(t *testing.T) {
		t.Parallel()
		root := testutil.TempDir(t)
		require.NoError(t, os.WriteFile(filepath.Join(root, "memory.max"), []byte("8589934592\n"), constants.PermFilePrivate))
		require.NoError(t, os.WriteFile(filepath.Join(root, "memory.current"), []byte("1000000000\n"), constants.PermFilePrivate))
		require.NoError(t, os.WriteFile(filepath.Join(root, "memory.stat"), []byte("anon 200000000\ninactive_file 350000000\nactive_file 100000000\n"), constants.PermFilePrivate))
		limit, used, ok := readCgroupMemory(root)
		require.True(t, ok)
		assert.Equal(t, int64(8589934592), limit)
		assert.Equal(t, int64(650000000), used)

		// Clamp at zero when inactive_file exceeds memory.current.
		require.NoError(t, os.WriteFile(filepath.Join(root, "memory.stat"), []byte("inactive_file 2000000000\n"), constants.PermFilePrivate))
		limit, used, ok = readCgroupMemory(root)
		require.True(t, ok)
		assert.Equal(t, int64(8589934592), limit)
		assert.Equal(t, int64(0), used)
	})

	t.Run("cgroup v2 nested hierarchy picks tightest limit", func(t *testing.T) {
		t.Parallel()
		root := testutil.TempDir(t)
		parent := filepath.Join(root, "system.slice")
		leaf := filepath.Join(parent, "ztd.service")
		require.NoError(t, os.MkdirAll(leaf, constants.PermDirPrivate))
		require.NoError(t, os.WriteFile(filepath.Join(root, "memory.max"), []byte("max\n"), constants.PermFilePrivate))
		require.NoError(t, os.WriteFile(filepath.Join(parent, "memory.max"), []byte("4294967296\n"), constants.PermFilePrivate))
		require.NoError(t, os.WriteFile(filepath.Join(parent, "memory.current"), []byte("536870912\n"), constants.PermFilePrivate))
		require.NoError(t, os.WriteFile(filepath.Join(parent, "memory.stat"), []byte("inactive_file 134217728\n"), constants.PermFilePrivate))
		require.NoError(t, os.WriteFile(filepath.Join(leaf, "memory.max"), []byte("8589934592\n"), constants.PermFilePrivate))

		procFile := filepath.Join(testutil.TempDir(t), "cgroup")
		require.NoError(t, os.WriteFile(procFile, []byte("0::/system.slice/ztd.service\n"), constants.PermFilePrivate))

		limit, used, ok := readCgroupMemoryWithProc(root, procFile)
		require.True(t, ok)
		assert.Equal(t, int64(4294967296), limit)
		assert.Equal(t, int64(402653184), used)
	})

	t.Run("cgroup v2 max unlimited", func(t *testing.T) {
		t.Parallel()
		root := testutil.TempDir(t)
		require.NoError(t, os.WriteFile(filepath.Join(root, "memory.max"), []byte("max\n"), constants.PermFilePrivate))
		_, _, ok := readCgroupMemory(root)
		assert.False(t, ok)
	})

	t.Run("cgroup v1 finite limit and usage", func(t *testing.T) {
		t.Parallel()
		root := testutil.TempDir(t)
		require.NoError(t, os.MkdirAll(filepath.Join(root, "memory"), constants.PermDirPrivate))
		require.NoError(t, os.WriteFile(filepath.Join(root, "memory", "memory.limit_in_bytes"), []byte("4294967296\n"), constants.PermFilePrivate))
		require.NoError(t, os.WriteFile(filepath.Join(root, "memory", "memory.usage_in_bytes"), []byte("268435456\n"), constants.PermFilePrivate))
		limit, used, ok := readCgroupMemory(root)
		require.True(t, ok)
		assert.Equal(t, int64(4294967296), limit)
		assert.Equal(t, int64(268435456), used)
	})

	t.Run("cgroup v1 unlimited sentinel filtered", func(t *testing.T) {
		t.Parallel()
		root := testutil.TempDir(t)
		require.NoError(t, os.MkdirAll(filepath.Join(root, "memory"), constants.PermDirPrivate))
		require.NoError(t, os.WriteFile(filepath.Join(root, "memory", "memory.limit_in_bytes"), []byte("9223372036854771712\n"), constants.PermFilePrivate))
		require.NoError(t, os.WriteFile(filepath.Join(root, "memory", "memory.usage_in_bytes"), []byte("268435456\n"), constants.PermFilePrivate))
		_, _, ok := readCgroupMemory(root)
		assert.False(t, ok)

		// Boundary value 1<<60 is also treated as unlimited.
		require.NoError(t, os.WriteFile(filepath.Join(root, "memory", "memory.limit_in_bytes"), []byte("1152921504606846976\n"), constants.PermFilePrivate))
		_, _, ok = readCgroupMemory(root)
		assert.False(t, ok)
	})
}
