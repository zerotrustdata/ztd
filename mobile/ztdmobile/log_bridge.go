// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package ztdmobile

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/logging"
)

// EventListener receives structured lifecycle and safe operational log updates
// from the embedded Go Operator. Callbacks may fire from background goroutines.
type EventListener interface {
	OnStateChange(state string, operatorID string, sessionID string, detail string)
	OnLog(level string, component string, message string)
}

type listenerLogHandler struct {
	level     slog.Level
	component string
	listener  EventListener
}

func newMobileLogger(levelStr string, listener EventListener) (*slog.Logger, error) {
	level, err := parseMobileLogLevel(levelStr)
	if err != nil {
		return nil, err
	}
	if listener == nil {
		return slog.New(slog.DiscardHandler), nil
	}
	return slog.New(&listenerLogHandler{
		level:    level,
		listener: listener,
	}), nil
}

func parseMobileLogLevel(levelStr string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(levelStr)) {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("ztdmobile: log level %q: %w", levelStr, constants.ErrInvalidLogLevel)
	}
}

func (h *listenerLogHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.level
}

func (h *listenerLogHandler) Handle(_ context.Context, r slog.Record) error {
	if h.listener == nil {
		return nil
	}
	component := h.component
	r.Attrs(func(attr slog.Attr) bool {
		if attr.Key == logging.ComponentKey {
			component = attr.Value.String()
			return false
		}
		return true
	})
	h.listener.OnLog(strings.ToLower(r.Level.String()), component, r.Message)
	return nil
}

func (h *listenerLogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	next := *h
	for _, attr := range attrs {
		if attr.Key == logging.ComponentKey {
			next.component = attr.Value.String()
		}
	}
	return &next
}

func (h *listenerLogHandler) WithGroup(_ string) slog.Handler {
	next := *h
	return &next
}
