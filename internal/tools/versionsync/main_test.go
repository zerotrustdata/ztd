// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/testutil"
)

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func readFile(t *testing.T, root, rel string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	require.NoError(t, err)
	return string(raw)
}

func packageJSON(version string) string {
	return fmt.Sprintf("{\n  \"name\": \"x\",\n  \"version\": \"%s\",\n  \"dependencies\": {\n    \"dep\": \"^9.9.9\"\n  }\n}\n", version)
}

func packageLockJSON(version string) string {
	return fmt.Sprintf("{\n  \"name\": \"x\",\n  \"version\": \"%[1]s\",\n  \"lockfileVersion\": 3,\n  \"packages\": {\n    \"\": {\n      \"name\": \"x\",\n      \"version\": \"%[1]s\"\n    },\n    \"node_modules/dep\": {\n      \"version\": \"9.9.9\"\n    }\n  }\n}\n", version)
}

func readme(version string) string {
	return fmt.Sprintf("# ztd\n\n[![Version](https://img.shields.io/badge/version-v%s-green.svg)](CHANGELOG.md)\n", version)
}

func heroChip(version string) string {
	return fmt.Sprintf("<span class=\"chip\"><span class=\"dot\"></span>ztd <b>v%s</b></span>\n", version)
}

func modelManifest(version string) string {
	return fmt.Sprintf("{\n  \"schema_version\": \"1.0.0\",\n  \"release\": \"v%s\",\n  \"artifacts\": [\n    {\n      \"release\": \"v9.9.9\"\n    }\n  ]\n}\n", version)
}

func cmdMainGo(version string) string {
	return fmt.Sprintf("package main\n\n// @title\t\tztd Gateway API\n// @version\t\t%s\nfunc main() {}\n", version)
}

// newRepo lays out a synthetic repo with every declaration at the given version.
// website has no top-level version, mirroring the real repo.
func newRepo(t *testing.T, platform, declared string) string {
	t.Helper()
	root := testutil.TempDir(t)
	writeFile(t, root, "VERSION", "v"+platform+"\n")
	for _, doc := range protocolDocs {
		writeFile(t, root, "protocol/docs/"+doc, "# Doc\n\nVersion: v"+declared+"\n")
	}
	writeFile(t, root, "README.md", readme(declared))
	writeFile(t, root, "web/website/src/index.html", heroChip(declared))
	writeFile(t, root, "internal/services/inference/model_manifest.json", modelManifest(declared))
	writeFile(t, root, "cmd/ztd/main.go", cmdMainGo(declared))
	for _, pkg := range npmPackages {
		if pkg == "web/website" {
			writeFile(t, root, pkg+"/package.json", "{\n  \"name\": \"site\"\n}\n")
			continue
		}
		writeFile(t, root, pkg+"/package.json", packageJSON(declared))
		writeFile(t, root, pkg+"/package-lock.json", packageLockJSON(declared))
	}
	return root
}

func TestRun_CheckPassesWhenInSync(t *testing.T) {
	root := newRepo(t, "1.2.3", "1.2.3")
	var stdout, stderr bytes.Buffer
	require.Equal(t, 0, run([]string{"-check"}, root, &stdout, &stderr), stderr.String())
	// 4 docs + 4 pages + 4 packages x (package.json, lock root, lock packages[""]).
	assert.Contains(t, stdout.String(), "Version sync OK: 1.2.3 (20 declarations)")
}

func TestRun_CheckReportsDriftWithoutWriting(t *testing.T) {
	root := newRepo(t, "1.2.4", "1.2.3")
	var stdout, stderr bytes.Buffer
	assert.Equal(t, 1, run([]string{"-check"}, root, &stdout, &stderr))
	assert.Contains(t, stderr.String(), `web/console/package-lock.json packages[""]: "1.2.3" != 1.2.4`)
	assert.Contains(t, stderr.String(), "protocol/docs/spec.md Version header")
	assert.Contains(t, stderr.String(), "cmd/ztd/main.go Swagger @version")
	assert.Contains(t, readFile(t, root, "web/console/package.json"), `"version": "1.2.3"`)
	assert.Contains(t, readFile(t, root, "cmd/ztd/main.go"), "// @version\t\t1.2.3")
}

func TestRun_WriteSyncsOnlyVersionSpans(t *testing.T) {
	root := newRepo(t, "2.0.0", "1.2.3")
	var stdout, stderr bytes.Buffer
	require.Equal(t, 0, run([]string{"-write"}, root, &stdout, &stderr), stderr.String())
	assert.Contains(t, stdout.String(), "synced web/console/package.json: 1.2.3 -> 2.0.0")

	assert.Equal(t, packageJSON("2.0.0"), readFile(t, root, "web/console/package.json"))
	lock := readFile(t, root, "protocol/node/package-lock.json")
	assert.Equal(t, packageLockJSON("2.0.0"), lock)
	assert.Contains(t, lock, `"version": "9.9.9"`)
	assert.Equal(t, "# Doc\n\nVersion: v2.0.0\n", readFile(t, root, "protocol/docs/mcp.md"))
	assert.Equal(t, readme("2.0.0"), readFile(t, root, "README.md"))
	assert.Equal(t, heroChip("2.0.0"), readFile(t, root, "web/website/src/index.html"))
	assert.Equal(t, modelManifest("2.0.0"), readFile(t, root, "internal/services/inference/model_manifest.json"))
	assert.Equal(t, cmdMainGo("2.0.0"), readFile(t, root, "cmd/ztd/main.go"))

	stdout.Reset()
	require.Equal(t, 0, run([]string{"-check"}, root, &stdout, &stderr))
}

// Windows checkouts with core.autocrlf=true see CRLF lockfiles.
func TestRun_CheckAcceptsCRLFLockfiles(t *testing.T) {
	root := newRepo(t, "1.2.3", "1.2.3")
	for _, pkg := range []string{"web/console", "protocol/node"} {
		writeFile(t, root, pkg+"/package-lock.json", strings.ReplaceAll(packageLockJSON("1.2.3"), "\n", "\r\n"))
	}
	var stdout, stderr bytes.Buffer
	require.Equal(t, 0, run([]string{"-check"}, root, &stdout, &stderr), stderr.String())
}

func TestRun_AmbiguousDeclarationFails(t *testing.T) {
	root := newRepo(t, "1.0.0", "1.0.0")
	writeFile(t, root, "protocol/docs/a2a.md", "Version: v1.0.0\nVersion: v1.0.0\n")
	var stdout, stderr bytes.Buffer
	assert.Equal(t, 1, run([]string{"-write"}, root, &stdout, &stderr))
	assert.Contains(t, stderr.String(), "expected exactly one version declaration")
}

func TestRun_RejectsBadModesAndVersion(t *testing.T) {
	root := newRepo(t, "1.0.0", "1.0.0")
	var stdout, stderr bytes.Buffer
	assert.Equal(t, 2, run(nil, root, &stdout, &stderr))
	assert.Equal(t, 2, run([]string{"-check", "-write"}, root, &stdout, &stderr))

	writeFile(t, root, "VERSION", "1.0\n")
	assert.Equal(t, 1, run([]string{"-check"}, root, &stdout, &stderr))
	assert.Contains(t, stderr.String(), "VERSION file is not semver")
}
