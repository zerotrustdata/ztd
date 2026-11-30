// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package llamacpp

import (
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

var (
	modelIDPattern       = regexp.MustCompile(constants.LlamaCppModelIDPattern)
	hfRepoPattern        = regexp.MustCompile(constants.HuggingFaceRepoPattern)
	hfRevisionPattern    = regexp.MustCompile(constants.HuggingFaceRevisionPattern)
	stageFilePathPattern = regexp.MustCompile(constants.ModelStageFilePathPattern)
)

// ValidateModelID fails closed with ErrModelStageRequestInvalid unless id is
// a router model ID a stage may create (constants.LlamaCppModelIDPattern).
func ValidateModelID(id string) error {
	if !modelIDPattern.MatchString(id) {
		return fmt.Errorf("%w: model id %q", constants.ErrModelStageRequestInvalid, id)
	}
	return nil
}

// ValidateStageRequest checks a governed stage request before anything is
// fetched: a router model ID, a Hugging Face repository pinned to a commit
// SHA, and at most constants.ModelStageMaxFiles repository-relative GGUF files,
// each with a lowercase SHA-256 and a positive size. Base names must be
// unique, because every file is stored flat in <model-root>/<model_id>/, and
// at least one file must be a model GGUF rather than a projector or draft.
// Every failure wraps constants.ErrModelStageRequestInvalid.
func ValidateStageRequest(request *operatorv1.LlamaCppModelStageRequested) error {
	invalid := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", constants.ErrModelStageRequestInvalid, fmt.Sprintf(format, args...))
	}
	if request == nil {
		return invalid("no request")
	}
	if strings.TrimSpace(request.GetExecutionId()) == "" {
		return invalid("execution id is required")
	}
	if err := ValidateModelID(request.GetModelId()); err != nil {
		return err
	}
	if !hfRepoPattern.MatchString(request.GetHfRepo()) {
		return invalid("repository %q is not <owner>/<name>", request.GetHfRepo())
	}
	if !hfRevisionPattern.MatchString(request.GetRevision()) {
		return invalid("revision %q is not a 40-hex commit SHA", request.GetRevision())
	}
	if request.GetTimeoutSeconds() < 0 {
		return invalid("negative timeout")
	}
	files := request.GetFiles()
	if len(files) == 0 || len(files) > constants.ModelStageMaxFiles {
		return invalid("%d files; want 1 to %d", len(files), constants.ModelStageMaxFiles)
	}
	names := make(map[string]struct{}, len(files))
	hasModel := false
	for _, file := range files {
		filePath := file.GetPath()
		name := path.Base(filePath)
		switch {
		case !stageFilePathPattern.MatchString(filePath) || !strings.HasSuffix(name, ggufExtension):
			return invalid("file path %q is not a repository-relative GGUF path", filePath)
		case !models.IsSHA256Hex(file.GetSha256()):
			return invalid("file %q has no lowercase hex SHA-256", filePath)
		case file.GetSizeBytes() <= 0:
			return invalid("file %q has no positive size", filePath)
		}
		if _, exists := names[name]; exists {
			return invalid("two files share the base name %q", name)
		}
		names[name] = struct{}{}
		hasModel = hasModel || (!isMMProjFile(name) && !isDraftFile(name))
	}
	if !hasModel {
		return invalid("no model GGUF among the files")
	}
	return nil
}
