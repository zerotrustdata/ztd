// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"fmt"
	"io"
	"time"

	"github.com/zerotrustdata/ztd/internal/services/evaluation"
)

// evalBackupProgressInterval is the least time between two progress lines.
const evalBackupProgressInterval = 2 * time.Second

// evalBackupProgressWriter returns a progress callback that writes one line to
// out when a pass starts, at most every evalBackupProgressInterval while it
// runs, and when it finishes, with the rate and the time left.
func evalBackupProgressWriter(out io.Writer, now func() time.Time) func(evaluation.EvalBackupProgress) {
	var (
		phase   evaluation.EvalBackupPhase
		started time.Time
		printed time.Time
	)
	return func(p evaluation.EvalBackupProgress) {
		at := now()
		if p.Phase != phase {
			phase, started, printed = p.Phase, at, time.Time{}
		}
		finished := p.Files == p.TotalFiles
		if !finished && !printed.IsZero() && at.Sub(printed) < evalBackupProgressInterval {
			return
		}
		printed = at
		_, _ = io.WriteString(out, formatEvalBackupProgress(p, at.Sub(started)))
	}
}

func formatEvalBackupProgress(p evaluation.EvalBackupProgress, elapsed time.Duration) string {
	percent := 100.0
	if p.TotalBytes > 0 {
		percent = 100 * float64(p.Bytes) / float64(p.TotalBytes)
	}
	line := fmt.Sprintf("[ztd] %s: %d/%d file(s), %s of %s (%.0f%%)",
		p.Phase, p.Files, p.TotalFiles, formatEvalBackupBytes(p.Bytes), formatEvalBackupBytes(p.TotalBytes), percent)
	seconds := elapsed.Seconds()
	switch {
	case p.Files == p.TotalFiles:
		line += fmt.Sprintf(" in %s", elapsed.Round(time.Second))
	case seconds >= 1 && p.Bytes > 0:
		rate := float64(p.Bytes) / seconds
		left := time.Duration(float64(p.TotalBytes-p.Bytes) / rate * float64(time.Second))
		line += fmt.Sprintf(", %s/s, about %s left", formatEvalBackupBytes(int64(rate)), left.Round(time.Second))
	}
	return line + "\n"
}

func formatEvalBackupBytes(n int64) string {
	const unit = 1 << 10
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	value, suffix := float64(n)/unit, "KiB"
	for _, next := range []string{"MiB", "GiB", "TiB"} {
		if value < unit {
			break
		}
		value, suffix = value/unit, next
	}
	return fmt.Sprintf("%.1f %s", value, suffix)
}
