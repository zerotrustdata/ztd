// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build linux
// +build linux

package system

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
)

// cgroupV1UnlimitedMemoryBytes filters the kernel's ~8 EiB (PAGE_ALIGN(LLONG_MAX))
// sentinel reported in memory.limit_in_bytes when no cgroup v1 limit is set.
const cgroupV1UnlimitedMemoryBytes int64 = 1 << 60

// GetNumCPU returns the container cgroup CPU quota when running inside a
// CPU-constrained Linux container (cgroup v2 cpu.max or cgroup v1 cfs_quota_us),
// falling back to runtime.NumCPU() on unconstrained hosts.
func GetNumCPU() int {
	hostCPUs := runtime.NumCPU()
	if quotaCPUs, ok := readCgroupCPUQuota(constants.PathSysFSCgroup); ok && quotaCPUs > 0 && quotaCPUs < hostCPUs {
		return quotaCPUs
	}
	return hostCPUs
}

func readCgroupCPUQuota(cgroupRoot string) (int, bool) {
	return readCgroupCPUQuotaWithProc(cgroupRoot, constants.PathProcSelfCgroup)
}

func readCgroupCPUQuotaWithProc(cgroupRoot, procSelfCgroupPath string) (int, bool) {
	// cgroup v2: walk from this process's cgroup leaf upward to cgroupRoot,
	// taking the tightest finite "<quota> <period>" limit along the hierarchy.
	var (
		hasBest   bool
		bestRatio float64
	)
	for _, dir := range cgroupV2WalkDirs(cgroupRoot, procSelfCgroupPath) {
		raw, err := os.ReadFile(filepath.Join(dir, "cpu.max")) //nolint:gosec // cgroup path is rooted beneath cgroupRoot
		if err != nil {
			continue
		}
		fields := strings.Fields(string(raw))
		if len(fields) >= 2 && fields[0] != "max" {
			quota, errQ := strconv.ParseInt(fields[0], 10, 64)
			period, errP := strconv.ParseInt(fields[1], 10, 64)
			if errQ == nil && errP == nil && quota > 0 && period > 0 {
				ratio := float64(quota) / float64(period)
				if !hasBest || ratio < bestRatio {
					bestRatio = ratio
					hasBest = true
				}
			}
		}
	}
	if hasBest {
		cpus := int(math.Ceil(bestRatio))
		if cpus < 1 {
			cpus = 1
		}
		return cpus, true
	}

	// cgroup v1: cpu/cpu.cfs_quota_us + cpu/cpu.cfs_period_us
	rawQ, errQ := os.ReadFile(filepath.Join(cgroupRoot, "cpu", "cpu.cfs_quota_us"))
	rawP, errP := os.ReadFile(filepath.Join(cgroupRoot, "cpu", "cpu.cfs_period_us"))
	if errQ == nil && errP == nil {
		quota, err1 := strconv.ParseInt(strings.TrimSpace(string(rawQ)), 10, 64)
		period, err2 := strconv.ParseInt(strings.TrimSpace(string(rawP)), 10, 64)
		if err1 == nil && err2 == nil && quota > 0 && period > 0 {
			cpus := int(math.Ceil(float64(quota) / float64(period)))
			if cpus < 1 {
				cpus = 1
			}
			return cpus, true
		}
	}
	return 0, false
}

func readCgroupMemory(cgroupRoot string) (limitBytes, usedBytes int64, ok bool) {
	return readCgroupMemoryWithProc(cgroupRoot, constants.PathProcSelfCgroup)
}

func readCgroupMemoryWithProc(cgroupRoot, procSelfCgroupPath string) (limitBytes, usedBytes int64, ok bool) {
	// cgroup v2: walk from this process's cgroup leaf upward to cgroupRoot,
	// taking the tightest finite memory.max limit along the hierarchy.
	walkDirs := cgroupV2WalkDirs(cgroupRoot, procSelfCgroupPath)
	var (
		hasBest   bool
		bestLimit int64
		bestDir   string
	)
	for _, dir := range walkDirs {
		rawMax, err := os.ReadFile(filepath.Join(dir, "memory.max")) //nolint:gosec // cgroup path is rooted beneath cgroupRoot
		if err != nil {
			continue
		}
		trimmed := strings.TrimSpace(string(rawMax))
		if trimmed == "" || trimmed == "max" {
			continue
		}
		if limit, parseErr := strconv.ParseInt(trimmed, 10, 64); parseErr == nil && limit > 0 {
			if !hasBest || limit < bestLimit {
				bestLimit = limit
				bestDir = dir
				hasBest = true
			}
		}
	}
	if hasBest {
		usageDir := bestDir
		rawCur, curErr := os.ReadFile(filepath.Join(usageDir, "memory.current")) //nolint:gosec // cgroup path is rooted beneath cgroupRoot
		if curErr != nil && len(walkDirs) > 0 && walkDirs[0] != bestDir {
			usageDir = walkDirs[0]
			rawCur, curErr = os.ReadFile(filepath.Join(usageDir, "memory.current")) //nolint:gosec // cgroup path is rooted beneath cgroupRoot
		}
		var used int64
		if curErr == nil {
			if v, vErr := strconv.ParseInt(strings.TrimSpace(string(rawCur)), 10, 64); vErr == nil && v >= 0 {
				used = v
			}
		}
		if inactiveFile := readCgroupV2InactiveFile(usageDir); inactiveFile > 0 {
			used -= inactiveFile
			if used < 0 {
				used = 0
			}
		}
		return bestLimit, used, true
	}

	// cgroup v1: memory/memory.limit_in_bytes + memory/memory.usage_in_bytes
	if rawMax, err := os.ReadFile(filepath.Join(cgroupRoot, "memory", "memory.limit_in_bytes")); err == nil {
		if limit, parseErr := strconv.ParseInt(strings.TrimSpace(string(rawMax)), 10, 64); parseErr == nil && limit > 0 && limit < cgroupV1UnlimitedMemoryBytes {
			var used int64
			if rawCur, curErr := os.ReadFile(filepath.Join(cgroupRoot, "memory", "memory.usage_in_bytes")); curErr == nil {
				if v, vErr := strconv.ParseInt(strings.TrimSpace(string(rawCur)), 10, 64); vErr == nil && v >= 0 {
					used = v
				}
			}
			return limit, used, true
		}
	}
	return 0, 0, false
}

// cgroupV2WalkDirs resolves the current process's cgroup v2 directory from
// procSelfCgroupPath ("0::<rel>") beneath cgroupRoot and returns the list of
// directories walking upward from the leaf to cgroupRoot (inclusive).
func cgroupV2WalkDirs(cgroupRoot, procSelfCgroupPath string) []string {
	cleanRoot := filepath.Clean(cgroupRoot)
	leaf := resolveCgroupV2Path(cleanRoot, procSelfCgroupPath)
	dirs := make([]string, 0, 4)
	cur := leaf
	for {
		dirs = append(dirs, cur)
		if cur == cleanRoot {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur || !isWithinDir(cleanRoot, parent) {
			break
		}
		cur = parent
	}
	return dirs
}

func resolveCgroupV2Path(cleanRoot, procSelfCgroupPath string) string {
	raw, err := os.ReadFile(procSelfCgroupPath) //nolint:gosec // reads /proc/self/cgroup or test fixture path
	if err != nil {
		return cleanRoot
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "0::") {
			continue
		}
		rel := strings.TrimPrefix(line, "0::")
		rel = strings.TrimPrefix(filepath.Clean("/"+rel), "/")
		if rel == "" || rel == "." {
			return cleanRoot
		}
		candidate := filepath.Join(cleanRoot, filepath.FromSlash(rel))
		if !isWithinDir(cleanRoot, candidate) {
			return cleanRoot
		}
		if info, statErr := os.Stat(candidate); statErr == nil && info.IsDir() {
			return candidate
		}
		return cleanRoot
	}
	return cleanRoot
}

func isWithinDir(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func readCgroupV2InactiveFile(dir string) int64 {
	raw, err := os.ReadFile(filepath.Join(dir, "memory.stat")) //nolint:gosec // cgroup path is rooted beneath cgroupRoot
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "inactive_file" {
			if v, err := strconv.ParseInt(fields[1], 10, 64); err == nil && v > 0 {
				return v
			}
		}
	}
	return 0
}

func GetUptime() string {
	data, err := os.ReadFile(constants.PathProcUptime)
	if err != nil {
		return string(constants.SystemHealthUnknown)
	}

	fields := strings.Fields(string(data))
	if len(fields) < 1 {
		return string(constants.SystemHealthUnknown)
	}

	uptime, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return string(constants.SystemHealthUnknown)
	}

	duration := time.Duration(uptime) * time.Second
	days := int(duration.Hours()) / 24
	hours := int(duration.Hours()) % 24
	minutes := int(duration.Minutes()) % 60
	seconds := int(duration.Seconds()) % 60

	if days > 0 {
		return fmt.Sprintf("%d days, %02d:%02d:%02d", days, hours, minutes, seconds)
	}
	return fmt.Sprintf("%02d:%02d:%02d", hours, minutes, seconds)
}

func GetUptimeSeconds() int64 {
	data, err := os.ReadFile(constants.PathProcUptime)
	if err != nil {
		return 0
	}

	fields := strings.Fields(string(data))
	if len(fields) < 1 {
		return 0
	}

	uptime, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0
	}

	return int64(uptime)
}

func GetCPUPercent() float64 {
	stat1, err := readCPUStat()
	if err != nil {
		return 0.0
	}

	time.Sleep(100 * time.Millisecond)

	stat2, err := readCPUStat()
	if err != nil {
		return 0.0
	}

	total1 := stat1.user + stat1.nice + stat1.system + stat1.idle + stat1.iowait + stat1.irq + stat1.softirq
	total2 := stat2.user + stat2.nice + stat2.system + stat2.idle + stat2.iowait + stat2.irq + stat2.softirq

	totalDiff := total2 - total1
	idleDiff := stat2.idle - stat1.idle

	if totalDiff == 0 {
		return 0.0
	}

	cpuUsage := float64(totalDiff-idleDiff) / float64(totalDiff) * 100.0
	return math.Round(cpuUsage*100) / 100
}

type cpuStat struct {
	user, nice, system, idle, iowait, irq, softirq int64
}

func readCPUStat() (*cpuStat, error) {
	data, err := os.ReadFile(constants.PathProcStat)
	if err != nil {
		return nil, err
	}

	lines := strings.Split(string(data), "\n")
	if len(lines) < 1 {
		return nil, constants.ErrSystemUtilsInvalidProcStatFormat
	}

	fields := strings.Fields(lines[0])
	if len(fields) < 8 || fields[0] != "cpu" {
		return nil, constants.ErrSystemUtilsInvalidCPULineFormat
	}

	stat := &cpuStat{}
	stat.user, _ = strconv.ParseInt(fields[1], 10, 64)
	stat.nice, _ = strconv.ParseInt(fields[2], 10, 64)
	stat.system, _ = strconv.ParseInt(fields[3], 10, 64)
	stat.idle, _ = strconv.ParseInt(fields[4], 10, 64)
	stat.iowait, _ = strconv.ParseInt(fields[5], 10, 64)
	stat.irq, _ = strconv.ParseInt(fields[6], 10, 64)
	stat.softirq, _ = strconv.ParseInt(fields[7], 10, 64)

	return stat, nil
}

func GetMemoryPercent() float64 {
	details := GetMemoryDetails()
	if details.TotalMB == 0 {
		return 0.0
	}
	return details.Percent
}

func GetDiskPercent() float64 {
	data, err := os.ReadFile(constants.PathProcMounts)
	if err != nil {
		return 0.0
	}

	lines := strings.Split(string(data), "\n")
	var rootDevice string
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] == "/" {
			rootDevice = fields[0]
			break
		}
	}

	if rootDevice == "" {
		return 0.0
	}

	var stat syscall.Statfs_t
	if err := syscall.Statfs(constants.PathRoot, &stat); err != nil {
		return 0.0
	}

	total := stat.Blocks * uint64(stat.Bsize) //nolint:gosec // stat.Blocks bounded by filesystem
	free := stat.Bfree * uint64(stat.Bsize)   //nolint:gosec // stat.Bfree bounded by filesystem
	if total == 0 {
		return 0.0
	}

	used := total - free
	diskPercent := float64(used) / float64(total) * 100.0
	return float64(int(diskPercent*100+0.5)) / 100
}

func GetOSDetails() models.HeartbeatOSDetails {
	return models.HeartbeatOSDetails{
		Kernel:  getKernelVersion(),
		Distro:  getDistroName(),
		Version: getDistroVersion(),
	}
}

func getKernelVersion() string {
	data, err := os.ReadFile(constants.PathProcVersion)
	if err != nil {
		return string(constants.SystemHealthUnknown)
	}
	fields := strings.Fields(string(data))
	if len(fields) >= 3 {
		return fields[2]
	}
	return strings.TrimSpace(string(data))
}

func getDistroName() string {
	return readOSReleaseField("NAME")
}

func getDistroVersion() string {
	return readOSReleaseField("VERSION_ID")
}

func readOSReleaseField(field string) string {
	data, err := os.ReadFile(constants.PathEtcOSRelease)
	if err != nil {
		return string(constants.SystemHealthUnknown)
	}
	lines := strings.Split(string(data), "\n")
	for _, line := range lines {
		if strings.HasPrefix(line, field+"=") {
			value := strings.TrimPrefix(line, field+"=")
			return strings.Trim(value, "\"")
		}
	}
	return string(constants.SystemHealthUnknown)
}

func GetMemoryDetails() models.HeartbeatMemoryDetails {
	data, err := os.ReadFile(constants.PathProcMemInfo)
	if err != nil {
		return models.HeartbeatMemoryDetails{}
	}

	lines := strings.Split(string(data), "\n")
	var memTotal, memAvailable, memFree, buffers, cached int64

	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			switch fields[0] {
			case "MemTotal:":
				memTotal, _ = strconv.ParseInt(fields[1], 10, 64)
			case "MemAvailable:":
				memAvailable, _ = strconv.ParseInt(fields[1], 10, 64)
			case "MemFree:":
				memFree, _ = strconv.ParseInt(fields[1], 10, 64)
			case "Buffers:":
				buffers, _ = strconv.ParseInt(fields[1], 10, 64)
			case "Cached:":
				cached, _ = strconv.ParseInt(fields[1], 10, 64)
			}
		}
	}

	if memAvailable == 0 {
		memAvailable = memFree + buffers + cached
	}

	// Prefer Linux cgroup memory limit and usage when running inside a
	// memory-constrained container (Docker, Kubernetes, Daytona).
	hostTotalBytes := memTotal * 1024
	if limitBytes, usedBytes, ok := readCgroupMemory(constants.PathSysFSCgroup); ok && (hostTotalBytes <= 0 || limitBytes < hostTotalBytes) {
		if usedBytes > limitBytes {
			usedBytes = limitBytes
		}
		totalMB := limitBytes / (1024 * 1024)
		usedMB := usedBytes / (1024 * 1024)
		availableMB := totalMB - usedMB
		if availableMB < 0 {
			availableMB = 0
		}
		percent := 0.0
		if limitBytes > 0 {
			percent = float64(usedBytes) / float64(limitBytes) * 100.0
		}
		return models.HeartbeatMemoryDetails{
			TotalMB:     totalMB,
			AvailableMB: availableMB,
			UsedMB:      usedMB,
			Percent:     math.Round(percent*10) / 10,
		}
	}

	totalMB := memTotal / 1024
	availableMB := memAvailable / 1024
	usedMB := totalMB - availableMB
	percent := 0.0
	if memTotal > 0 {
		percent = float64(memTotal-memAvailable) / float64(memTotal) * 100.0
	}

	return models.HeartbeatMemoryDetails{
		TotalMB:     totalMB,
		AvailableMB: availableMB,
		UsedMB:      usedMB,
		Percent:     math.Round(percent*10) / 10,
	}
}

func getInitProcessName() string {
	data, err := os.ReadFile(constants.PathProcOneCmdline)
	if err != nil {
		return ""
	}
	parts := bytes.SplitN(data, []byte{0}, 2)
	if len(parts) == 0 || len(parts[0]) == 0 {
		return ""
	}
	return filepath.Base(string(parts[0]))
}

func detectInitSystem() string {
	initName := getInitProcessName()
	if initName == "" {
		return string(constants.SystemHealthUnknown)
	}
	return initName
}

func GetMemoryMB() int {
	return int(GetMemoryDetails().TotalMB)
}

func getTimezone(tz string) string {
	if tz != "" {
		return tz
	}
	data, err := os.ReadFile(constants.PathEtcTimezone)
	if err == nil {
		return strings.TrimSpace(string(data))
	}
	link, err := os.Readlink(constants.PathEtcLocaltime)
	if err == nil {
		parts := strings.Split(link, "/zoneinfo/")
		if len(parts) == 2 {
			return parts[1]
		}
	}
	return "UTC"
}
