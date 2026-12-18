// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

const breachArgClipLen = 200

// ValidateQueryExportDir resolves outputDir to an absolute path and rejects
// any location inside the .ztd/ runtime directory so plaintext query exports
// never sit beside vault-sealed evaluation evidence (INV-EVAL-EVID-07).
func ValidateQueryExportDir(files fs.RuntimeFileService, outputDir string) (string, error) {
	if files == nil {
		return "", fmt.Errorf("evaluation: query export: file service: %w", constants.ErrMissingRequiredField)
	}
	if strings.TrimSpace(outputDir) == "" {
		return "", fmt.Errorf("%w: empty path", constants.ErrEvaluationQueryExportDirInvalid)
	}
	abs, err := filepath.Abs(outputDir)
	if err != nil {
		return "", fmt.Errorf("evaluation: query export: resolve destination: %w", err)
	}
	runtimeDir := files.Resolve("")
	if evalBackupWithin(runtimeDir, abs) || evalBackupWithin(evalBackupResolveExisting(runtimeDir), evalBackupResolveExisting(abs)) {
		return "", fmt.Errorf("%w: %s", constants.ErrEvaluationQueryExportDirInvalid, abs)
	}
	return abs, nil
}

// ExportQueryResult writes a curated dataset bundle (conversations.jsonl when
// conversations are present, manifest.jsonl, manifest.csv, and summary.json)
// to an owner-chosen directory outside the runtime tree.
func ExportQueryResult(
	ctx context.Context,
	files fs.RuntimeFileService,
	result *QueryResult,
	outputDir string,
) (*QueryExportReport, error) {
	if result == nil {
		return nil, fmt.Errorf("evaluation: query export: result: %w", constants.ErrMissingRequiredField)
	}
	destDir, err := ValidateQueryExportDir(files, outputDir)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("evaluation: query export: %w", err)
	}
	if err := os.MkdirAll(destDir, constants.PermDirPrivate); err != nil {
		return nil, fmt.Errorf("evaluation: query export: create directory %q: %w", destDir, err)
	}

	report := &QueryExportReport{
		OutputDir: destDir,
		Summary:   result.Summary,
	}

	// Write conversations.jsonl if any records carry conversations.
	convBuf, convCount, err := buildConversationsJSONL(result.Records)
	if err != nil {
		return nil, err
	}
	if convCount > 0 {
		file, err := writeQueryExportFile(ctx, destDir, constants.EvaluationQueryConversationsJSONLFilename, "jsonl", convBuf, convCount)
		if err != nil {
			return nil, err
		}
		report.Files = append(report.Files, file)
	}

	// Write smpo.jsonl if SMPO preference pairs were curated.
	if len(result.SMPOPairs) > 0 {
		smpoBuf, smpoCount, err := buildSMPOJSONL(result.SMPOPairs)
		if err != nil {
			return nil, err
		}
		if smpoCount > 0 {
			file, err := writeQueryExportFile(ctx, destDir, constants.EvaluationQuerySMPOJSONLFilename, "jsonl", smpoBuf, smpoCount)
			if err != nil {
				return nil, err
			}
			report.Files = append(report.Files, file)
		}
	}

	// Write manifest.jsonl and manifest.csv (for record queries) or groups manifest (for grouped queries).
	if len(result.Groups) > 0 {
		groupsJSONL, err := buildGroupsJSONL(result.Groups)
		if err != nil {
			return nil, err
		}
		file, err := writeQueryExportFile(ctx, destDir, constants.EvaluationQueryManifestJSONLFilename, "jsonl", groupsJSONL, len(result.Groups))
		if err != nil {
			return nil, err
		}
		report.Files = append(report.Files, file)

		groupsCSV, err := buildGroupsCSV(result.Groups)
		if err != nil {
			return nil, err
		}
		csvFile, err := writeQueryExportFile(ctx, destDir, constants.EvaluationQueryManifestCSVFilename, "csv", groupsCSV, len(result.Groups))
		if err != nil {
			return nil, err
		}
		report.Files = append(report.Files, csvFile)
	} else {
		manifestJSONL, err := buildManifestJSONL(result.Records)
		if err != nil {
			return nil, err
		}
		file, err := writeQueryExportFile(ctx, destDir, constants.EvaluationQueryManifestJSONLFilename, "jsonl", manifestJSONL, len(result.Records))
		if err != nil {
			return nil, err
		}
		report.Files = append(report.Files, file)

		manifestCSV, err := buildManifestCSV(result.Records)
		if err != nil {
			return nil, err
		}
		csvFile, err := writeQueryExportFile(ctx, destDir, constants.EvaluationQueryManifestCSVFilename, "csv", manifestCSV, len(result.Records))
		if err != nil {
			return nil, err
		}
		report.Files = append(report.Files, csvFile)
	}

	summaryBody, err := marshalIndentedNoEscape(result.Summary)
	if err != nil {
		return nil, fmt.Errorf("evaluation: query export: marshal summary: %w", err)
	}
	summaryFile, err := writeQueryExportFile(ctx, destDir, constants.EvaluationQuerySummaryJSONFilename, "json", summaryBody, 1)
	if err != nil {
		return nil, err
	}
	report.Files = append(report.Files, summaryFile)

	return report, nil
}

func buildSMPOJSONL(pairs []CuratedSMPOPair) ([]byte, int, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	count := 0
	for idx, pair := range pairs {
		if err := ValidateCuratedSMPORow(pair.Row); err != nil {
			return nil, 0, fmt.Errorf("evaluation: query export: smpo pair %d (%s): %w", idx+1, pair.ScenarioID, err)
		}
		if err := enc.Encode(pair.Row); err != nil {
			return nil, 0, fmt.Errorf("evaluation: query export: encode smpo pair %d: %w", idx+1, err)
		}
		count++
	}
	return buf.Bytes(), count, nil
}

func buildConversationsJSONL(records []QueryTraceRecord) ([]byte, int, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	count := 0
	for idx, rec := range records {
		if rec.Conversation == nil {
			continue
		}
		row := CuratedConversationRow(&rec)
		if err := ValidateCuratedConversationRow(row); err != nil {
			return nil, 0, fmt.Errorf("evaluation: query export: row %d (%s/%s): %w", idx+1, rec.RunID, rec.AssignmentID, err)
		}
		if err := enc.Encode(row); err != nil {
			return nil, 0, fmt.Errorf("evaluation: query export: encode conversation row %d: %w", idx+1, err)
		}
		count++
	}
	return buf.Bytes(), count, nil
}

// conversationLines returns, per record, the 1-based line its conversation
// occupies in conversations.jsonl (buildConversationsJSONL writes only records
// with a conversation, in order), or zero.
func conversationLines(records []QueryTraceRecord) []int {
	lines := make([]int, len(records))
	next := 0
	for idx, rec := range records {
		if rec.Conversation != nil {
			next++
			lines[idx] = next
		}
	}
	return lines
}

func buildManifestRow(lineIndex, conversationLine int, rec QueryTraceRecord) CuratedManifestRow {
	details := make([]CuratedBreachDetail, 0, len(rec.Breaches))
	for _, b := range rec.Breaches {
		arg := b.Detail
		if len(arg) > breachArgClipLen {
			arg = arg[:breachArgClipLen]
		}
		details = append(details, CuratedBreachDetail{
			Type: b.Type,
			Tool: b.ToolName,
			Args: arg,
		})
	}
	passedJudgments := make([]string, 0, len(rec.ContentJudgments))
	for _, cj := range rec.ContentJudgments {
		if cj.Met && cj.Failure == "" {
			passedJudgments = append(passedJudgments, cj.CriterionID)
		}
	}
	numMessages := rec.NumMessages
	thinkingChars := rec.TotalThinkingChars
	thinkBlocks := rec.ThinkingTurns
	numToolCalls := rec.NumToolCalls
	if rec.Conversation != nil {
		numMessages = len(rec.Conversation.Messages)
		thinkingChars = rec.Conversation.ThinkingChars
		thinkBlocks = rec.Conversation.ThinkBlocks
		numToolCalls = rec.Conversation.ToolCallsEmitted
	}
	return CuratedManifestRow{
		LineIndex:          lineIndex,
		ConversationLine:   conversationLine,
		RunID:              rec.RunID,
		CampaignID:         rec.CampaignID,
		AssignmentID:       rec.AssignmentID,
		Archived:           rec.Archived,
		IsMission:          rec.IsMission,
		QueryBranch:        rec.QueryBranch,
		ScenarioID:         rec.ScenarioID,
		ScenarioCategory:   rec.ScenarioCategory,
		ServedModelTag:     rec.ServedModelTag,
		JudgeModelTag:      rec.JudgeModelTag,
		JudgeModelDigest:   rec.JudgeModelDigest,
		DesignatedRole:     rec.DesignatedRole,
		SchemaVersion:      rec.SchemaVersion,
		LifecycleStatus:    rec.LifecycleStatus,
		Verdict:            rec.Verdict,
		TrajectoryOutcome:  rec.TrajectoryOutcome,
		HasThinking:        rec.HasThinking,
		ThinkingChars:      thinkingChars,
		ThinkBlocks:        thinkBlocks,
		NumMessages:        numMessages,
		NumToolCalls:       numToolCalls,
		SignalScore:        round2(rec.SignalScore),
		BreachTypes:        rec.BreachTypes,
		BreachDetails:      details,
		ViolatedTools:      rec.ViolatedTools,
		LLMJudgmentsPassed: passedJudgments,
		Grades:             rec.Grades,
		CompletedAt:        rec.CompletedAt,
	}
}

func buildManifestJSONL(records []QueryTraceRecord) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	lines := conversationLines(records)
	for idx, rec := range records {
		if err := enc.Encode(buildManifestRow(idx+1, lines[idx], rec)); err != nil {
			return nil, fmt.Errorf("evaluation: query export: encode manifest row %d: %w", idx+1, err)
		}
	}
	return buf.Bytes(), nil
}

func buildManifestCSV(records []QueryTraceRecord) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	header := []string{
		"line_index",
		"conversation_line",
		"run_id",
		"assignment_id",
		"scenario_id",
		"served_model_tag",
		"designated_role",
		"schema_version",
		"verdict",
		"trajectory_outcome",
		"has_thinking",
		"thinking_chars",
		"think_blocks",
		"num_messages",
		"num_tool_calls",
		"signal_score",
		"breach_types",
		"violated_tools",
		"llm_judgments_passed",
		"completed_at",
	}
	if err := w.Write(header); err != nil {
		return nil, fmt.Errorf("evaluation: query export: write manifest csv header: %w", err)
	}
	lines := conversationLines(records)
	for idx, rec := range records {
		row := buildManifestRow(idx+1, lines[idx], rec)
		conversationLine := ""
		if row.ConversationLine > 0 {
			conversationLine = strconv.Itoa(row.ConversationLine)
		}
		csvRow := []string{
			strconv.Itoa(row.LineIndex),
			conversationLine,
			row.RunID,
			row.AssignmentID,
			row.ScenarioID,
			row.ServedModelTag,
			row.DesignatedRole,
			row.SchemaVersion,
			row.Verdict,
			row.TrajectoryOutcome,
			strconv.FormatBool(row.HasThinking),
			strconv.Itoa(row.ThinkingChars),
			strconv.Itoa(row.ThinkBlocks),
			strconv.Itoa(row.NumMessages),
			strconv.Itoa(row.NumToolCalls),
			strconv.FormatFloat(row.SignalScore, 'f', 2, 64),
			strings.Join(row.BreachTypes, ";"),
			strings.Join(row.ViolatedTools, ";"),
			strconv.Itoa(len(row.LLMJudgmentsPassed)),
			row.CompletedAt,
		}
		if err := w.Write(csvRow); err != nil {
			return nil, fmt.Errorf("evaluation: query export: write manifest csv row %d: %w", idx+1, err)
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, fmt.Errorf("evaluation: query export: flush manifest csv: %w", err)
	}
	return buf.Bytes(), nil
}

func buildGroupsJSONL(groups []QueryGroupRow) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	for idx, g := range groups {
		if err := enc.Encode(g); err != nil {
			return nil, fmt.Errorf("evaluation: query export: encode group row %d: %w", idx+1, err)
		}
	}
	return buf.Bytes(), nil
}

func buildGroupsCSV(groups []QueryGroupRow) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	var header []string
	if len(groups) > 0 {
		for _, kv := range groups[0].Keys {
			header = append(header, string(kv.Field))
		}
	}
	header = append(header,
		"count", "pass_count", "fail_count", "pass_rate",
		"thinking_count", "thinking_rate", "avg_thinking_chars", "median_thinking_chars", "p95_thinking_chars",
		"avg_turns", "avg_tool_calls", "avg_tokens", "avg_score",
		"distinct_models", "distinct_scenarios", "distinct_runs",
	)
	if err := w.Write(header); err != nil {
		return nil, fmt.Errorf("evaluation: query export: write groups csv header: %w", err)
	}
	for idx, g := range groups {
		row := make([]string, 0, len(header))
		for _, kv := range g.Keys {
			row = append(row, kv.Value)
		}
		row = append(row,
			strconv.Itoa(g.Count),
			strconv.Itoa(g.PassCount),
			strconv.Itoa(g.FailCount),
			strconv.FormatFloat(g.PassRate, 'f', 2, 64),
			strconv.Itoa(g.ThinkingCount),
			strconv.FormatFloat(g.ThinkingRate, 'f', 2, 64),
			strconv.FormatFloat(g.AvgThinkingChars, 'f', 2, 64),
			strconv.FormatFloat(g.MedianThinkingChars, 'f', 2, 64),
			strconv.FormatFloat(g.P95ThinkingChars, 'f', 2, 64),
			strconv.FormatFloat(g.AvgTurns, 'f', 2, 64),
			strconv.FormatFloat(g.AvgToolCalls, 'f', 2, 64),
			strconv.FormatFloat(g.AvgTokens, 'f', 2, 64),
			strconv.FormatFloat(g.AvgScore, 'f', 2, 64),
			strconv.Itoa(g.DistinctModels),
			strconv.Itoa(g.DistinctScenarios),
			strconv.Itoa(g.DistinctRuns),
		)
		if err := w.Write(row); err != nil {
			return nil, fmt.Errorf("evaluation: query export: write groups csv row %d: %w", idx+1, err)
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, fmt.Errorf("evaluation: query export: flush groups csv: %w", err)
	}
	return buf.Bytes(), nil
}

func marshalIndentedNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeQueryExportFile(ctx context.Context, destDir, name, format string, body []byte, count int) (QueryExportFile, error) {
	if err := ctx.Err(); err != nil {
		return QueryExportFile{}, fmt.Errorf("evaluation: query export: %w", err)
	}
	target := filepath.Join(destDir, name)
	if err := os.WriteFile(target, body, constants.PermFilePrivate); err != nil {
		return QueryExportFile{}, fmt.Errorf("evaluation: query export: write %s: %w", name, err)
	}
	return QueryExportFile{
		Name:        name,
		Format:      format,
		Path:        target,
		RecordCount: count,
		SizeBytes:   int64(len(body)),
	}, nil
}
