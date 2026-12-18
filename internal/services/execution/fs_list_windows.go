// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build windows
// +build windows

package execution

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/security"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// FsListService handles file system listing operations on Windows
type FsListService struct {
	workDir           string
	logger            *slog.Logger
	workspaceConfined bool
}

// NewFsListService creates a new FsListService for Windows
func NewFsListService(workDir string, logger *slog.Logger) *FsListService {
	return &FsListService{
		workDir: workDir,
		logger:  logger,
	}
}

// SetWorkspaceConfined restricts listing strictly to workDir when true.
func (s *FsListService) SetWorkspaceConfined(confined bool) {
	s.workspaceConfined = confined
}

// ExecuteFsList performs a directory listing on Windows
func (s *FsListService) ExecuteFsList(ctx context.Context, req *models.FsListRequest) (*models.FsListResult, error) {
	startTime := time.Now().UTC()
	s.logger.Info("Executing fs_list operation (Windows)",
		"execution_id", req.ExecutionID,
		"max_depth", req.MaxDepth,
		"max_entries", req.MaxEntries)

	result := &models.FsListResult{
		ExecutionID:     req.ExecutionID,
		CaseID:          req.CaseID,
		TaskID:          req.TaskID,
		InvestigationID: req.InvestigationID,
		Status:          operatorv1.ExecutionStatus_EXECUTION_STATUS_EXECUTING,
		Entries:         []models.FsListEntry{},
	}
	result.StartTime = startTime

	// Resolve path - default to operator's working directory when none is specified
	path := req.Path
	if path == "" || path == constants.PathCurrentDir {
		path = s.workDir
	}

	var absPath string
	var err error
	if s.workspaceConfined {
		absPath, err = security.ConfinePathToWorkspace(path, s.workDir)
		if err != nil {
			return s.failResult(result, constants.ErrOperatorWorkspacePathEscaped, fmt.Sprintf("invalid path: %v", err))
		}
		info, statErr := os.Stat(absPath)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				return s.failResult(result, constants.ErrPathNotFound, fmt.Sprintf("path does not exist: %s", path))
			}
			return s.failResult(result, constants.ErrStatFailed, fmt.Sprintf("failed to stat path: %v", statErr))
		}
		if !info.IsDir() {
			return s.failResult(result, constants.ErrNotADirectory, fmt.Sprintf("path is not a directory: %s", path))
		}
	} else {
		// Validate path exists and is a directory before security validation
		info, statErr := os.Stat(path)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				return s.failResult(result, constants.ErrPathNotFound, fmt.Sprintf("path does not exist: %s", path))
			}
			return s.failResult(result, constants.ErrStatFailed, fmt.Sprintf("failed to stat path: %v", statErr))
		}
		if !info.IsDir() {
			return s.failResult(result, constants.ErrNotADirectory, fmt.Sprintf("path is not a directory: %s", path))
		}

		// Validate and resolve path (security check) - only after confirming it exists
		absPath, err = security.ValidatePath(path, s.workDir)
		if err != nil {
			return s.failResult(result, constants.ErrPathValidation, fmt.Sprintf("invalid path: %v", err))
		}
	}

	result.Path = absPath

	// Apply limits
	maxEntries := req.MaxEntries
	if maxEntries <= 0 {
		maxEntries = constants.FsListDefaultEntries
	}
	if maxEntries > constants.FsListMaxEntries {
		maxEntries = constants.FsListMaxEntries
	}

	// List directory contents
	entries, err := os.ReadDir(absPath)
	if err != nil {
		return s.failResult(result, constants.ErrDirectoryRead, fmt.Sprintf("failed to read directory: %v", err))
	}

	// Build entry list
	entryCount := 0
	truncated := false
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return s.failResult(result, constants.ErrDirectoryList, fmt.Sprintf("directory listing cancelled: %v", err))
		}
		if entryCount >= maxEntries {
			truncated = true
			break
		}

		entryPath := filepath.Join(absPath, entry.Name())
		if s.workspaceConfined {
			if rel, relErr := filepath.Rel(s.workDir, entryPath); relErr != nil || security.IsProtectedRuntimePath(rel) {
				continue
			}
		}

		entryInfo, err := entry.Info()
		if err != nil {
			continue
		}

		fsEntry := models.FsListEntry{
			Name:  entry.Name(),
			Path:  entryPath,
			IsDir: entry.IsDir(),
			Size:  entryInfo.Size(),
			Mode:  entryInfo.Mode().String(),
		}

		result.Entries = append(result.Entries, fsEntry)
		entryCount++
	}

	// Mark as successful
	result.TotalCount = len(result.Entries)
	result.Truncated = truncated
	endTime := time.Now().UTC()
	result.EndTime = endTime
	result.DurationSeconds = endTime.Sub(startTime).Seconds()
	result.Status = operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED

	return result, nil
}

// failResult creates a failed result with error information
func (s *FsListService) failResult(result *models.FsListResult, err error, errorMessage string) (*models.FsListResult, error) {
	endTime := time.Now().UTC()
	result.EndTime = endTime
	if !result.StartTime.IsZero() {
		result.DurationSeconds = endTime.Sub(result.StartTime).Seconds()
	}
	result.Status = operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED
	result.ErrorType = err.Error()
	result.ErrorMessage = errorMessage
	return result, nil
}
