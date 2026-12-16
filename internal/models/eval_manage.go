// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package models

import (
	"encoding/json"
	"time"
)

// EvalTaskStatus represents the lifecycle state of a Gateway-managed eval task.
type EvalTaskStatus string

const (
	EvalTaskStatusRunning   EvalTaskStatus = "running"
	EvalTaskStatusCompleted EvalTaskStatus = "completed"
	EvalTaskStatusFailed    EvalTaskStatus = "failed"
	EvalTaskStatusCanceled  EvalTaskStatus = "canceled"
)

// EvalFlagSpec describes one CLI flag accepted by a `ztd eval` command.
type EvalFlagSpec struct {
	Name        string `json:"name"`
	Shorthand   string `json:"shorthand,omitempty"`
	Type        string `json:"type"`
	Default     string `json:"default,omitempty"`
	Description string `json:"description,omitempty"`
	Repeatable  bool   `json:"repeatable,omitempty"`
}

// EvalInlineFileSlot describes a file-accepting argument or flag that the
// browser can supply inline instead of referencing a server filesystem path.
type EvalInlineFileSlot struct {
	Target      string `json:"target"` // "arg:<index>" or "flag:<flag-name>"
	Label       string `json:"label"`
	DefaultName string `json:"default_name"`
	Format      string `json:"format,omitempty"` // "json", "markdown", "jsonl", "text"
	Required    bool   `json:"required,omitempty"`
}

// EvalCommandSpec describes one executable leaf command under `ztd eval`.
type EvalCommandSpec struct {
	Key           string               `json:"key"`   // e.g. "campaigns create", "query"
	Path          []string             `json:"path"`  // e.g. ["campaigns", "create"]
	Group         string               `json:"group"` // top-level group name, e.g. "campaigns", "query"
	Name          string               `json:"name"`  // leaf command name
	Use           string               `json:"use"`   // Cobra Use line
	Short         string               `json:"short"` // short summary
	Long          string               `json:"long,omitempty"`
	JSONSupported bool                 `json:"json_supported"`
	LongRunning   bool                 `json:"long_running,omitempty"`
	Destructive   bool                 `json:"destructive,omitempty"`
	AcceptsStdin  bool                 `json:"accepts_stdin,omitempty"`
	InlineFiles   []EvalInlineFileSlot `json:"inline_files,omitempty"`
	Flags         []EvalFlagSpec       `json:"flags,omitempty"`
}

// EvalCommandGroup groups related leaf commands under one top-level `ztd eval` command.
type EvalCommandGroup struct {
	Name     string            `json:"name"`
	Short    string            `json:"short"`
	Long     string            `json:"long,omitempty"`
	Commands []EvalCommandSpec `json:"commands"`
}

// EvalCommandCatalog is the complete inventory of `ztd eval` commands served
// by GET /api/v1/eval/manage/catalog.
type EvalCommandCatalog struct {
	Groups []EvalCommandGroup `json:"groups"`
}

// EvalFlagInput supplies one typed flag value in an eval execution request.
type EvalFlagInput struct {
	Name   string   `json:"name"`
	Value  string   `json:"value,omitempty"`
	Values []string `json:"values,omitempty"`
	Bool   *bool    `json:"bool,omitempty"`
}

// EvalInlineFile supplies file content from the browser for a file-taking slot.
type EvalInlineFile struct {
	Target  string `json:"target"` // "arg:<index>" or "flag:<flag-name>"
	Name    string `json:"name,omitempty"`
	Content string `json:"content"`
}

// EvalCommandRequest is the request payload for POST /api/v1/eval/manage/exec
// and POST /api/v1/eval/manage/tasks.
type EvalCommandRequest struct {
	Command        []string         `json:"command"`
	Args           []string         `json:"args,omitempty"`
	Flags          []EvalFlagInput  `json:"flags,omitempty"`
	JSONOutput     *bool            `json:"json_output,omitempty"`
	Stdin          string           `json:"stdin,omitempty"`
	InlineFiles    []EvalInlineFile `json:"inline_files,omitempty"`
	TimeoutSeconds int              `json:"timeout_seconds,omitempty"`
}

// EvalExecResponse is returned by POST /api/v1/eval/manage/exec.
type EvalExecResponse struct {
	CommandKey      string          `json:"command_key"`
	Command         []string        `json:"command"`
	OK              bool            `json:"ok"`
	ExitCode        int             `json:"exit_code"`
	JSONOutput      bool            `json:"json_output"`
	Data            json.RawMessage `json:"data,omitempty"`
	Stdout          string          `json:"stdout,omitempty"`
	Stderr          string          `json:"stderr,omitempty"`
	StdoutTruncated bool            `json:"stdout_truncated,omitempty"`
	StderrTruncated bool            `json:"stderr_truncated,omitempty"`
	Error           string          `json:"error,omitempty"`
	DurationMS      int64           `json:"duration_ms"`
}

// EvalTaskSummary summarizes one background eval task.
type EvalTaskSummary struct {
	ID         string         `json:"id"`
	CommandKey string         `json:"command_key"`
	Command    []string       `json:"command"`
	Args       []string       `json:"args,omitempty"`
	Status     EvalTaskStatus `json:"status"`
	ExitCode   int            `json:"exit_code"`
	StartedAt  string         `json:"started_at"`
	FinishedAt string         `json:"finished_at,omitempty"`
	DurationMS int64          `json:"duration_ms"`
	Error      string         `json:"error,omitempty"`
}

// EvalTaskDetail is returned by GET /api/v1/eval/manage/tasks/{id}.
type EvalTaskDetail struct {
	EvalTaskSummary
	JSONOutput      bool            `json:"json_output"`
	Data            json.RawMessage `json:"data,omitempty"`
	Stdout          string          `json:"stdout,omitempty"`
	Stderr          string          `json:"stderr,omitempty"`
	StdoutTruncated bool            `json:"stdout_truncated,omitempty"`
	StderrTruncated bool            `json:"stderr_truncated,omitempty"`
}

// EvalTaskListResponse is returned by GET /api/v1/eval/manage/tasks.
type EvalTaskListResponse struct {
	Tasks []EvalTaskSummary `json:"tasks"`
}

// EvalTaskCancelRequest is the optional body for POST /api/v1/eval/manage/tasks/{id}/cancel.
type EvalTaskCancelRequest struct {
	Force bool `json:"force,omitempty"`
}

// EvaluationsChangedSubject names what an EvaluationsChangedPayload invalidates.
type EvaluationsChangedSubject string

const (
	EvaluationsChangedTasks EvaluationsChangedSubject = "tasks"
	EvaluationsChangedRuns  EvaluationsChangedSubject = "runs"
)

// EvaluationsChangedPayload is the SSE payload of
// ztd.v1.platform.evaluations.changed. It announces that a managed eval task
// (TaskID) or the progress of a campaign's runs (CampaignID) changed and
// carries no results: consumers re-read what it names.
type EvaluationsChangedPayload struct {
	Subject    EvaluationsChangedSubject `json:"subject"`
	TaskID     string                    `json:"task_id,omitempty"`
	CampaignID string                    `json:"campaign_id,omitempty"`
	Timestamp  time.Time                 `json:"timestamp"`
}

// EvalTaskDeleteResponse is returned by DELETE /api/v1/eval/manage/tasks/{id}.
type EvalTaskDeleteResponse struct {
	Deleted bool `json:"deleted"`
}
