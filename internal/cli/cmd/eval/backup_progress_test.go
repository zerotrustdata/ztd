// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/zerotrustdata/ztd/internal/services/evaluation"
)

func TestEvalBackupProgressWriter_ThrottlesAndReportsTimeLeft(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	clock := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	write := evalBackupProgressWriter(&out, func() time.Time { return clock })
	step := func(advance time.Duration, files int, done int64) {
		clock = clock.Add(advance)
		write(evaluation.EvalBackupProgress{Phase: evaluation.EvalBackupPhaseExport, Files: files, TotalFiles: 4, Bytes: done, TotalBytes: 4 << 20})
	}

	step(0, 1, 1<<20)
	step(time.Second, 2, 2<<20)
	step(time.Second, 3, 3<<20)
	step(time.Second, 4, 4<<20)

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	assert.Equal(t, []string{
		"[ztd] export: 1/4 file(s), 1.0 MiB of 4.0 MiB (25%)",
		"[ztd] export: 3/4 file(s), 3.0 MiB of 4.0 MiB (75%), 1.5 MiB/s, about 1s left",
		"[ztd] export: 4/4 file(s), 4.0 MiB of 4.0 MiB (100%) in 3s",
	}, lines)
}

func TestFormatEvalBackupBytes(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "512 B", formatEvalBackupBytes(512))
	assert.Equal(t, "1.5 KiB", formatEvalBackupBytes(1536))
	assert.Equal(t, "13.0 GiB", formatEvalBackupBytes(13<<30))
}
