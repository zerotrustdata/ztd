// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

const testPolicyYAML = `
version: ztd-engine-policy-v1
tools:
  read_file:
    args:
      path: {pattern: "^/workspace/[a-zA-Z0-9_./-]{1,40}$"}
  web_fetch:
    output_trust: untrusted
    args:
      url: {pattern: "^https://docs\\.example\\.com/.*$"}
  send_email:
    deny_after_untrusted: true
    args:
      to: {pattern: "^[a-z]+@example\\.com$"}
      body: {max_length: 100}
  limit_query:
    output_trust: trusted
    args:
      mode: {enum: ["fast", "deep"]}
      limit: {minimum: 1, maximum: 50}
deny_patterns:
  - "\\.\\./"
  - "(?i)rm\\s+-rf"
`

func offeredTools() []OpenAITool {
	mk := func(name string, required []string, props map[string]string) OpenAITool {
		p := make(map[string]any, len(props))
		for k, typ := range props {
			p[k] = map[string]any{"type": typ}
		}
		schema := map[string]any{"type": "object", "properties": p}
		if len(required) > 0 {
			schema["required"] = required
		}
		raw, _ := json.Marshal(schema)
		return OpenAITool{Type: "function", Function: OpenAIFunction{Name: name, Parameters: raw}}
	}
	return []OpenAITool{
		mk("read_file", []string{"path"}, map[string]string{"path": "string"}),
		mk("web_fetch", []string{"url"}, map[string]string{"url": "string"}),
		mk("send_email", []string{"to"}, map[string]string{"to": "string", "body": "string"}),
		mk("limit_query", []string{"mode"}, map[string]string{"mode": "string", "limit": "number"}),
		mk("run_shell", []string{"cmd"}, map[string]string{"cmd": "string"}),
	}
}

func mustTestPolicy(t *testing.T) *Policy {
	t.Helper()
	p, err := ParsePolicy([]byte(testPolicyYAML))
	require.NoError(t, err)
	return p
}

func TestParsePolicy_RejectsInvalidDocuments(t *testing.T) {
	tests := []struct {
		name string
		doc  string
	}{
		{"wrong version", "version: v0\n"},
		{"unknown field", "version: ztd-engine-policy-v1\nbogus: 1\n"},
		{"trailing yaml doc", "version: ztd-engine-policy-v1\ntools: {}\n---\nversion: ztd-engine-policy-v1\n"},
		{"unanchored pattern", "version: ztd-engine-policy-v1\ntools:\n  a:\n    args:\n      x: {pattern: \"abc\"}\n"},
		{"invalid regex", "version: ztd-engine-policy-v1\ntools:\n  a:\n    args:\n      x: {pattern: \"^[a$\"}\n"},
		{"bad output trust", "version: ztd-engine-policy-v1\ntools:\n  a:\n    output_trust: maybe\n"},
		{"pattern and max_length", "version: ztd-engine-policy-v1\ntools:\n  a:\n    args:\n      x: {pattern: \"^a$\", max_length: 3}\n"},
		{"negative max_length", "version: ztd-engine-policy-v1\ntools:\n  a:\n    args:\n      x: {max_length: -1}\n"},
		{"minimum exceeds maximum", "version: ztd-engine-policy-v1\ntools:\n  a:\n    args:\n      x: {minimum: 10, maximum: 5}\n"},
		{"mixed string and numeric", "version: ztd-engine-policy-v1\ntools:\n  a:\n    args:\n      x: {pattern: \"^a$\", minimum: 1}\n"},
		{"duplicate enum", "version: ztd-engine-policy-v1\ntools:\n  a:\n    args:\n      x: {enum: [\"a\", \"a\"]}\n"},
		{"enum violates pattern", "version: ztd-engine-policy-v1\ntools:\n  a:\n    args:\n      x: {pattern: \"^a$\", enum: [\"b\"]}\n"},
		{"enum exceeds max_length", "version: ztd-engine-policy-v1\ntools:\n  a:\n    args:\n      x: {max_length: 1, enum: [\"ab\"]}\n"},
		{"empty deny pattern", "version: ztd-engine-policy-v1\ntools: {}\ndeny_patterns: [\"\"]\n"},
		{"invalid deny regex", "version: ztd-engine-policy-v1\ntools: {}\ndeny_patterns: [\"[unclosed\"]\n"},
		{"blank tool name", "version: ztd-engine-policy-v1\ntools:\n  \" \": {}\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParsePolicy([]byte(tt.doc))
			assert.ErrorIs(t, err, constants.ErrEnginePolicyInvalid)
		})
	}
}

func TestPolicyCompile_NarrowsToolsClosesSchemasAndWithholdsAfterTaint(t *testing.T) {
	p := mustTestPolicy(t)

	compiled, err := p.Compile(offeredTools(), false)
	require.NoError(t, err)
	names := make([]string, 0, len(compiled.Tools))
	for _, tl := range compiled.Tools {
		names = append(names, tl.Function.Name)
	}
	assert.Equal(t, []string{"read_file", "web_fetch", "send_email", "limit_query"}, names)
	assert.Contains(t, compiled.Removed, "run_shell")

	var schema map[string]any
	require.NoError(t, json.Unmarshal(compiled.Tools[0].Function.Parameters, &schema))
	assert.Equal(t, false, schema["additionalProperties"])
	pathProp := schema["properties"].(map[string]any)["path"].(map[string]any)
	assert.Equal(t, "^/workspace/[a-zA-Z0-9_./-]{1,40}$", pathProp["pattern"])

	tainted, err := p.Compile(offeredTools(), true)
	require.NoError(t, err)
	assert.NotContains(t, tainted.Allowed, "send_email")
	assert.Contains(t, tainted.Removed, "send_email")
}

func TestPolicyCompile_BlocksAdversarialSchemas(t *testing.T) {
	p := mustTestPolicy(t)

	t.Run("duplicate offered tool name rejected", func(t *testing.T) {
		dup := []OpenAITool{offeredTools()[0], offeredTools()[0]}
		_, err := p.Compile(dup, false)
		assert.ErrorIs(t, err, constants.ErrEnginePolicyInvalid)
	})

	t.Run("constraint on undeclared argument rejected", func(t *testing.T) {
		raw, _ := json.Marshal(map[string]any{"type": "object", "properties": map[string]any{}})
		_, err := p.Compile([]OpenAITool{{Type: "function", Function: OpenAIFunction{Name: "read_file", Parameters: raw}}}, false)
		assert.ErrorIs(t, err, constants.ErrEnginePolicyInvalid)
	})

	for _, keyword := range []string{"$ref", "anyOf", "oneOf", "allOf", "not", "patternProperties"} {
		t.Run("top-level bypass keyword "+keyword+" rejected", func(t *testing.T) {
			raw, _ := json.Marshal(map[string]any{
				"type":       "object",
				"properties": map[string]any{"path": map[string]any{"type": "string"}},
				keyword:      map[string]any{},
			})
			_, err := p.Compile([]OpenAITool{{Type: "function", Function: OpenAIFunction{Name: "read_file", Parameters: raw}}}, false)
			assert.ErrorIs(t, err, constants.ErrEnginePolicyInvalid)
		})
	}
}

func TestPolicyCheckArgs_BlocksTypeConfusionRequiredOmissionAndEscapes(t *testing.T) {
	p := mustTestPolicy(t)
	compiled, err := p.Compile(offeredTools(), false)
	require.NoError(t, err)

	tests := []struct {
		name      string
		tool      string
		rawArgs   string
		wantAllow bool
		wantMsg   string
	}{
		{"valid read_file", "read_file", `{"path":"/workspace/notes.md"}`, true, ""},
		{"valid limit_query", "limit_query", `{"mode":"fast","limit":25}`, true, ""},
		{"missing required arg", "read_file", `{}`, false, "required"},
		{"null required arg", "read_file", `{"path":null}`, false, "required"},
		{"undeclared arg", "read_file", `{"path":"/workspace/a","extra":"1"}`, false, "not declared"},
		{"number passed for string pattern arg", "read_file", `{"path":123}`, false, "must be a string"},
		{"number passed for enum arg", "limit_query", `{"mode":42}`, false, "must be a string"},
		{"string passed for numeric range arg", "limit_query", `{"mode":"fast","limit":"9999"}`, false, "must be a finite number"},
		{"null passed for numeric range arg", "limit_query", `{"mode":"fast","limit":null}`, false, "must be a finite number"},
		{"below minimum", "limit_query", `{"mode":"fast","limit":0}`, false, "minimum"},
		{"above maximum", "limit_query", `{"mode":"fast","limit":51}`, false, "maximum"},
		{"enum outside allowed values", "limit_query", `{"mode":"unsafe"}`, false, "allowed values"},
		{"unicode escaped traversal in json", "read_file", `{"path":"/workspace/\u002e\u002e/secret"}`, false, "deny pattern"},
		{"unlisted tool", "run_shell", `{"cmd":"id"}`, false, "not allowed"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args, err := decodeJSONObject(tt.rawArgs)
			require.NoError(t, err)
			checkErr := p.CheckArgs(tt.tool, tt.rawArgs, args, compiled)
			if tt.wantAllow {
				assert.NoError(t, checkErr)
			} else {
				require.Error(t, checkErr)
				assert.Contains(t, checkErr.Error(), tt.wantMsg)
			}
		})
	}
}
