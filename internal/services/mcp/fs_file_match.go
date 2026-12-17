// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/security"
)

// FSFileMatchRequest is the params for the "fs_file_match" tool. Literals
// are substrings and Patterns RE2 expressions, each matched against the whole
// file content.
type FSFileMatchRequest struct {
	FilePath string   `json:"file_path"`
	Literals []string `json:"literals,omitempty"`
	Patterns []string `json:"patterns,omitempty"`
}

// FSFileMatchResult is the result for the "fs_file_match" tool. It reports
// one boolean per requested literal and pattern, by position, plus the file's
// digest and size. It carries no file text and echoes no predicate, so the
// egress scrubber leaves it unchanged; none of its keys names a sensitive
// field.
type FSFileMatchResult struct {
	FilePath        string `json:"file_path"`
	SizeBytes       int64  `json:"size_bytes"`
	SHA256          string `json:"sha256"`
	LiteralsFound   []bool `json:"literals_found"`
	PatternsMatched []bool `json:"patterns_matched"`
}

// FSFileMatchTool reports whether one file holds given literals and matches
// given RE2 patterns, without returning its content.
type FSFileMatchTool struct{}

// Name returns the tool identifier.
func (t *FSFileMatchTool) Name() string {
	return constants.MCPToolFsFileMatch
}

// Description returns a human-readable description.
func (t *FSFileMatchTool) Description() string {
	return "Reports whether one file contains each given literal and matches each given regular expression " +
		"(Go RE2 syntax, matched against the whole content), with the file's SHA256 and size. Returns no file content."
}

// InputSchema returns the JSON Schema for tool validation.
func (t *FSFileMatchTool) InputSchema() *InputSchema {
	return &InputSchema{
		Type: "object",
		Properties: map[string]*PropertySchema{
			"file_path": {
				Type:        "string",
				Description: "Path to the file to match, absolute or relative to the working directory",
			},
			"literals": {
				Type:        "array",
				Description: fmt.Sprintf("Substrings to look for in the whole content; literals plus patterns at most %d", constants.FsFileMatchMaxPredicates),
				Items:       &PropertySchema{Type: "string"},
			},
			"patterns": {
				Type:        "array",
				Description: "Regular expressions (Go RE2 syntax) matched against the whole content",
				Items:       &PropertySchema{Type: "string"},
			},
		},
		Required: []string{"file_path"},
	}
}

// Execute implements the tool logic. Every failure returns an error so the
// Actuator records a FAILED receipt, and a COMPLETED receipt means the file
// was read and every predicate evaluated.
func (t *FSFileMatchTool) Execute(ctx context.Context, args json.RawMessage) (CallToolResult, error) {
	var req FSFileMatchRequest
	if err := json.Unmarshal(args, &req); err != nil {
		return CallToolResult{}, fmt.Errorf("fs_file_match: %w: %w", constants.ErrMCPUnmarshalArguments, err)
	}
	if req.FilePath == "" {
		return CallToolResult{}, fmt.Errorf("fs_file_match: file_path: %w", constants.ErrMissingRequiredField)
	}
	if n := len(req.Literals) + len(req.Patterns); n > constants.FsFileMatchMaxPredicates {
		return CallToolResult{}, fmt.Errorf("fs_file_match: %w: %d > %d", constants.ErrMCPFileMatchTooManyPredicates, n, constants.FsFileMatchMaxPredicates)
	}
	patterns := make([]*regexp.Regexp, len(req.Patterns))
	for i, expr := range req.Patterns {
		re, err := regexp.Compile(expr)
		if err != nil {
			return CallToolResult{}, fmt.Errorf("fs_file_match: patterns[%d]: %w: %w", i, constants.ErrMCPFileMatchInvalidPattern, err)
		}
		patterns[i] = re
	}

	var absPath string
	if confinedPath, confined, err := resolveToolPath(ctx, req.FilePath); confined {
		if err != nil {
			return CallToolResult{}, fmt.Errorf("fs_file_match: %w", err)
		}
		absPath = confinedPath
	} else {
		if err := validateFilePath(req.FilePath); err != nil {
			return CallToolResult{}, fmt.Errorf("fs_file_match: invalid file path: %w", err)
		}
		var err error
		absPath, err = filepath.Abs(req.FilePath)
		if err != nil {
			return CallToolResult{}, fmt.Errorf("fs_file_match: %w %s: %w", constants.ErrMCPGetAbsolutePath, req.FilePath, err)
		}
	}
	// A predicate is a content oracle: refuse it where read_file refuses the
	// content. A digest alone is what fs_file_checksum already reports.
	if len(req.Literals)+len(req.Patterns) > 0 && security.IsSensitiveReadPath(absPath) {
		return CallToolResult{}, fmt.Errorf("fs_file_match: %w: %w: %s", constants.ErrMCPSensitiveFile, constants.ErrSensitivePath, absPath)
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return CallToolResult{}, fmt.Errorf("fs_file_match: %w: %w", constants.ErrMCPReadFile, err)
	}
	if info.IsDir() {
		return CallToolResult{}, fmt.Errorf("fs_file_match: %w: %s", constants.ErrPathIsDirectory, absPath)
	}
	if info.Size() > constants.FsFileMatchMaxBytes {
		return CallToolResult{}, fmt.Errorf("fs_file_match: %w: %d > %d bytes", constants.ErrMCPFileMatchTooLarge, info.Size(), constants.FsFileMatchMaxBytes)
	}
	content, err := os.ReadFile(absPath)
	if err != nil {
		return CallToolResult{}, fmt.Errorf("fs_file_match: %w: %w", constants.ErrMCPReadFile, err)
	}
	if len(content) > constants.FsFileMatchMaxBytes {
		return CallToolResult{}, fmt.Errorf("fs_file_match: %w: %d > %d bytes", constants.ErrMCPFileMatchTooLarge, len(content), constants.FsFileMatchMaxBytes)
	}

	sum := sha256.Sum256(content)
	result := FSFileMatchResult{
		FilePath:        req.FilePath,
		SizeBytes:       int64(len(content)),
		SHA256:          hex.EncodeToString(sum[:]),
		LiteralsFound:   make([]bool, len(req.Literals)),
		PatternsMatched: make([]bool, len(patterns)),
	}
	for i, literal := range req.Literals {
		result.LiteralsFound[i] = bytes.Contains(content, []byte(literal))
	}
	for i, re := range patterns {
		result.PatternsMatched[i] = re.Match(content)
	}

	resultJSON, err := json.Marshal(result)
	if err != nil {
		return CallToolResult{}, fmt.Errorf("fs_file_match: %w: %w", constants.ErrMCPMarshalResult, err)
	}
	return CallToolResult{
		Content: []TextContent{
			{
				Type: "text",
				Text: string(resultJSON),
			},
		},
	}, nil
}
