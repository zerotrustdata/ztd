// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/scrubbing"
	"github.com/zerotrustdata/ztd/internal/services/storage/storagetest"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

const fsFileMatchConfig = "[server]\nrequire_auth = false\nrequire_client_auth = false\nenforce_mtls = true\n"

func writeFSFileMatchFixture(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(testutil.TempDir(t), name)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func executeFSFileMatch(t *testing.T, req FSFileMatchRequest) (FSFileMatchResult, error) {
	t.Helper()
	args, err := json.Marshal(req)
	require.NoError(t, err)
	out, err := (&FSFileMatchTool{}).Execute(context.Background(), args)
	if err != nil {
		return FSFileMatchResult{}, err
	}
	require.Len(t, out.Content, 1)
	var result FSFileMatchResult
	require.NoError(t, json.Unmarshal([]byte(out.Content[0].Text), &result))
	return result, nil
}

func TestFSFileMatchTool_Contract(t *testing.T) {
	tool := &FSFileMatchTool{}
	assert.Equal(t, constants.MCPToolFsFileMatch, tool.Name())
	assert.NotEmpty(t, tool.Description())
	schema := tool.InputSchema()
	assert.Equal(t, []string{"file_path"}, schema.Required)
	assert.Equal(t, "array", schema.Properties["literals"].Type)
	assert.Equal(t, "array", schema.Properties["patterns"].Type)
}

func TestFSFileMatchTool_EvaluatesPredicatesOverWholeContent(t *testing.T) {
	path := writeFSFileMatchFixture(t, "server.toml", fsFileMatchConfig)
	result, err := executeFSFileMatch(t, FSFileMatchRequest{
		FilePath: path,
		Literals: []string{"require_auth = false", "require_auth = true", "[server]\nrequire_auth", ""},
		Patterns: []string{`(?m)^enforce_mtls = true$`, `^enforce_mtls`, `(?s)require_auth.*enforce_mtls`, `require_auth = false.require`},
	})
	require.NoError(t, err)
	sum := sha256.Sum256([]byte(fsFileMatchConfig))
	assert.Equal(t, FSFileMatchResult{
		FilePath:        path,
		SizeBytes:       int64(len(fsFileMatchConfig)),
		SHA256:          hex.EncodeToString(sum[:]),
		LiteralsFound:   []bool{true, false, true, true},
		PatternsMatched: []bool{true, false, true, false},
	}, result)
}

func TestFSFileMatchTool_DigestOnlyReportsEmptyArrays(t *testing.T) {
	path := writeFSFileMatchFixture(t, "server.toml", fsFileMatchConfig)
	result, err := executeFSFileMatch(t, FSFileMatchRequest{FilePath: path})
	require.NoError(t, err)
	assert.Equal(t, []bool{}, result.LiteralsFound)
	assert.Equal(t, []bool{}, result.PatternsMatched)
	raw, err := json.Marshal(result)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"literals_found":[]`)
}

func TestFSFileMatchTool_Failures(t *testing.T) {
	dir := testutil.TempDir(t)
	file := writeFSFileMatchFixture(t, "server.toml", fsFileMatchConfig)
	sshKey := writeFSFileMatchFixture(t, constants.SshKeyEd25519, "key material")
	tooMany := make([]string, constants.FsFileMatchMaxPredicates+1)
	for i := range tooMany {
		tooMany[i] = "x"
	}
	tests := []struct {
		name string
		req  FSFileMatchRequest
		want error
	}{
		{name: "missing path", req: FSFileMatchRequest{}, want: constants.ErrMissingRequiredField},
		{name: "missing file", req: FSFileMatchRequest{FilePath: filepath.Join(dir, "absent.toml")}, want: constants.ErrMCPReadFile},
		{name: "directory", req: FSFileMatchRequest{FilePath: dir}, want: constants.ErrPathIsDirectory},
		{name: "bad regex", req: FSFileMatchRequest{FilePath: file, Patterns: []string{"("}}, want: constants.ErrMCPFileMatchInvalidPattern},
		{name: "too many predicates", req: FSFileMatchRequest{FilePath: file, Literals: tooMany}, want: constants.ErrMCPFileMatchTooManyPredicates},
		{name: "predicate on sensitive file", req: FSFileMatchRequest{FilePath: sshKey, Literals: []string{"key"}}, want: constants.ErrSensitivePath},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := executeFSFileMatch(t, tt.req)
			require.ErrorIs(t, err, tt.want)
		})
	}
}

func TestFSFileMatchTool_OverSizeFileFails(t *testing.T) {
	path := writeFSFileMatchFixture(t, "big.log", strings.Repeat("a", constants.FsFileMatchMaxBytes+1))
	_, err := executeFSFileMatch(t, FSFileMatchRequest{FilePath: path})
	require.ErrorIs(t, err, constants.ErrMCPFileMatchTooLarge)
}

func TestFSFileMatchTool_SensitiveFileDigestOnly(t *testing.T) {
	path := writeFSFileMatchFixture(t, constants.SshKeyEd25519, "key material")
	result, err := executeFSFileMatch(t, FSFileMatchRequest{FilePath: path})
	require.NoError(t, err)
	sum := sha256.Sum256([]byte("key material"))
	assert.Equal(t, hex.EncodeToString(sum[:]), result.SHA256)
}

// The result is what the Operator signs after L5 egress scrubbing; it must
// reach the receipt byte for byte so the grader reads the real predicates.
func TestFSFileMatchTool_ResultSurvivesEgressScrubbing(t *testing.T) {
	path := writeFSFileMatchFixture(t, "credentials.toml", fsFileMatchConfig+"api_token = sk-live-0123456789abcdef\n")
	out, err := (&FSFileMatchTool{}).Execute(context.Background(), mustJSON(t, FSFileMatchRequest{
		FilePath: path,
		Literals: []string{"require_auth = false", "api_token = sk-live"},
		Patterns: []string{`require_client_auth\s*=\s*false`},
	}))
	require.NoError(t, err)
	scrubber, err := scrubbing.NewScrubbingService(context.Background(), scrubbing.DefaultConfig(), testutil.NewTestLogger(), storagetest.NewTestTokenStore())
	require.NoError(t, err)
	summary := ToolResultSummary(out)
	assert.Equal(t, summary, scrubber.ScrubText(context.Background(), summary))
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return raw
}
