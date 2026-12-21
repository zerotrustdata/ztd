// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package pubsub

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/llamacpp"
	"github.com/zerotrustdata/ztd/internal/services/inference"
	"github.com/zerotrustdata/ztd/internal/services/logging"
	"github.com/zerotrustdata/ztd/internal/services/scrubbing"
	storage "github.com/zerotrustdata/ztd/internal/services/storage"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// ModelStageSource is where a stage fetches pinned files from. The zero value
// is production: constants.HuggingFaceOrigin over the system roots. Only test
// fixtures set it.
type ModelStageSource struct {
	// Origin is the https origin resolve requests go to.
	Origin string
	// RootCAs, when set, replaces the system roots for every host a stage
	// connects to, including redirect targets.
	RootCAs *x509.CertPool
}

// LlamaCppMaintenanceService stages pinned Hugging Face GGUF models into a
// managed llama.cpp runtime's model root (LLAMACPP_MODEL_STAGE), then makes
// the router serve them.
type LlamaCppMaintenanceService struct {
	config      *config.Config
	logger      *slog.Logger
	client      PubSubClient
	eventsStore *storage.LocalFirstEventsStore
	scrubbing   *scrubbing.ScrubbingService
	// provider and server are the managed runtime; nil on any other
	// Operator, where every stage fails closed.
	provider inference.Provider
	server   *inference.LlamaCppServer
	origin   string
	http     *http.Client
}

// NewLlamaCppMaintenanceService creates the stage service. cfg, logger, and
// client are required (ErrMissingRequiredField); the scrubber must be active
// (ErrEgressScrubberUnavailable) and the events store present
// (ErrLocalFirstEventsStoreRequired), as for every typed result publisher.
// provider and server are the managed llama.cpp runtime and nil without one.
// A source origin that is not https fails with ErrModelStageInsecureRedirect.
func NewLlamaCppMaintenanceService(
	cfg *config.Config,
	logger *slog.Logger,
	client PubSubClient,
	scrubbingSvc *scrubbing.ScrubbingService,
	eventsStore *storage.LocalFirstEventsStore,
	provider inference.Provider,
	server *inference.LlamaCppServer,
	source ModelStageSource,
) (*LlamaCppMaintenanceService, error) {
	if cfg == nil || logger == nil || client == nil {
		return nil, fmt.Errorf("llama.cpp maintenance service: %w", constants.ErrMissingRequiredField)
	}
	if err := requireActiveScrubber("llama.cpp maintenance service", scrubbingSvc); err != nil {
		return nil, err
	}
	if err := requireEventsStore("llama.cpp maintenance service", eventsStore); err != nil {
		return nil, err
	}
	origin := source.Origin
	if origin == "" {
		origin = constants.HuggingFaceOrigin
	}
	if !strings.HasPrefix(origin, "https://") {
		return nil, fmt.Errorf("llama.cpp maintenance service: stage origin: %w", constants.ErrModelStageInsecureRedirect)
	}
	return &LlamaCppMaintenanceService{
		config:      cfg,
		logger:      logger,
		client:      client,
		eventsStore: eventsStore,
		scrubbing:   scrubbingSvc,
		provider:    provider,
		server:      server,
		origin:      strings.TrimSuffix(origin, "/"),
		http:        newModelStageHTTPClient(source.RootCAs),
	}, nil
}

// newModelStageHTTPClient returns the stage client: no credentials, https
// redirects only, at most constants.ModelStageMaxRedirects of them, and no
// client timeout (the request's timeout_seconds bounds the whole stage).
// Redirects may lead to any host, because no credential is sent and every
// file is checked against its pinned digest.
func newModelStageHTTPClient(roots *x509.CertPool) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != "https" {
				return fmt.Errorf("model stage: redirect: %w", constants.ErrModelStageInsecureRedirect)
			}
			if len(via) > constants.ModelStageMaxRedirects {
				return fmt.Errorf("model stage: more than %d redirects: %w", constants.ModelStageMaxRedirects, constants.ErrModelStageFetchFailed)
			}
			return nil
		},
	}
}

// HandleStageRequest stages one pinned model and returns a typed
// LlamaCppModelStageResult. A failed stage returns its error, so L5 signs a
// FAILED receipt; the model root is left as it was. timeout_seconds bounds
// the whole stage, including a router restart.
func (s *LlamaCppMaintenanceService) HandleStageRequest(ctx context.Context, msg *PubSubCommandMessage) (string, error) {
	var request operatorv1.LlamaCppModelStageRequested
	if err := proto.Unmarshal(msg.Payload, &request); err != nil {
		return s.fail(ctx, msg, executionIDFromMessage(msg), fmt.Errorf("decode request payload: %w", err))
	}
	if request.GetExecutionId() == "" {
		request.ExecutionId = executionIDFromMessage(msg)
	}
	executionID := request.GetExecutionId()
	if err := llamacpp.ValidateStageRequest(&request); err != nil {
		return s.fail(ctx, msg, executionID, err)
	}
	if s.provider == nil || (!s.config.Inference.Engine && s.server == nil) {
		return s.fail(ctx, msg, executionID, constants.ErrModelStageManagedRuntimeRequired)
	}

	timeout := constants.ModelPullDefaultTimeout
	if seconds := request.GetTimeoutSeconds(); seconds > 0 {
		timeout = time.Duration(seconds) * time.Second
	}
	stageCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	fetched, err := s.stage(stageCtx, &request)
	if err != nil {
		return s.fail(ctx, msg, executionID, err)
	}
	restarted, err := s.refresh(stageCtx, request.GetModelId())
	if err != nil {
		return s.fail(ctx, msg, executionID, err)
	}
	s.logger.Info("llama.cpp model stage completed",
		"execution_id", executionID,
		"files_fetched", fetched,
		"router_restarted", restarted,
		"elapsed", time.Since(start).Round(time.Second).String())

	return "", publishLFEATypedResponseTo(ctx, s.client, s.config, s.logger, msg, constants.Event.Operator.LlamaCppModelStage.Completed, &operatorv1.LlamaCppModelStageResult{
		ExecutionId:     executionID,
		Status:          operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED,
		RouterRestarted: restarted,
	}, s.eventsStore, s.scrubbing)
}

// stage places the pinned files at <model-root>/<model_id>/ and returns how
// many it fetched. A model id that already holds exactly the pinned files is
// a no-op; one that holds anything else fails with ErrModelStageTargetExists.
// Files stream into a hidden staging directory in the model root, hashed as
// they are written, and the directory is renamed into place only after every
// file matches its pin and the layout resolves to exactly the pinned files.
// The staging directory is removed on every failure.
func (s *LlamaCppMaintenanceService) stage(ctx context.Context, request *operatorv1.LlamaCppModelStageRequested) (int, error) {
	root := s.config.Inference.LlamaCppModelRoot
	target := filepath.Join(root, request.GetModelId())
	if _, err := os.Lstat(target); err == nil {
		if err := verifyStagedModel(root, request.GetModelId(), request.GetFiles()); err != nil {
			return 0, fmt.Errorf("model id %q: %w: %w", request.GetModelId(), constants.ErrModelStageTargetExists, err)
		}
		return 0, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return 0, fmt.Errorf("model stage: inspect target: %w", err)
	}

	staging, err := os.MkdirTemp(root, constants.ModelStageStagingDirPrefix+"*")
	if err != nil {
		return 0, fmt.Errorf("model stage: staging directory: %w", err)
	}
	promoted := false
	defer func() {
		if !promoted {
			_ = os.RemoveAll(staging)
		}
	}()
	for _, file := range request.GetFiles() {
		if err := s.fetch(ctx, request.GetHfRepo(), request.GetRevision(), file, filepath.Join(staging, path.Base(file.GetPath()))); err != nil {
			return 0, err
		}
	}
	if err := matchLayout(root, filepath.Base(staging), request.GetFiles()); err != nil {
		return 0, err
	}
	if err := os.Chmod(staging, constants.PermDirStandard); err != nil {
		return 0, fmt.Errorf("model stage: staging directory mode: %w", err)
	}
	if _, err := os.Lstat(target); err == nil {
		return 0, fmt.Errorf("model id %q: %w", request.GetModelId(), constants.ErrModelStageTargetExists)
	}
	if err := os.Rename(staging, target); err != nil {
		return 0, fmt.Errorf("model stage: promote: %w", err)
	}
	promoted = true
	return len(request.GetFiles()), nil
}

// fetch streams one pinned file from the origin into dest, hashing it as it
// is written. A size or digest that differs from the pin fails with
// ErrModelStageDigestMismatch.
func (s *LlamaCppMaintenanceService) fetch(ctx context.Context, repo, revision string, file *operatorv1.LlamaCppModelStageFile, dest string) error {
	// repo, revision, and path were checked against their patterns, so
	// none needs escaping.
	resolveURL := s.origin + "/" + repo + "/resolve/" + revision + "/" + file.GetPath()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, resolveURL, nil)
	if err != nil {
		return fmt.Errorf("model stage: request: %w", err)
	}
	resp, err := s.http.Do(req) //nolint:gosec // the URL is the fixed stage origin with validated repository, revision, and path segments
	if err != nil {
		return fmt.Errorf("model stage: fetch %s: %w: %w", file.GetPath(), constants.ErrModelStageFetchFailed, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("model stage: fetch %s: HTTP %d: %w", file.GetPath(), resp.StatusCode, constants.ErrModelStageFetchFailed)
	}
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, constants.PermFilePublic) //nolint:gosec // dest is a base name inside the stage's own staging directory
	if err != nil {
		return fmt.Errorf("model stage: create %s: %w", path.Base(dest), err)
	}
	hash := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(out, hash), io.LimitReader(resp.Body, file.GetSizeBytes()+1))
	closeErr := out.Close()
	if copyErr != nil {
		return fmt.Errorf("model stage: fetch %s: %w: %w", file.GetPath(), constants.ErrModelStageFetchFailed, copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("model stage: write %s: %w", path.Base(dest), closeErr)
	}
	if written != file.GetSizeBytes() || hex.EncodeToString(hash.Sum(nil)) != file.GetSha256() {
		return fmt.Errorf("model stage: %s: %w", file.GetPath(), constants.ErrModelStageDigestMismatch)
	}
	return nil
}

// matchLayout requires the model llama.cpp resolves for id under root to load
// exactly the pinned files: every shard, and the projector when one is pinned.
func matchLayout(root, id string, files []*operatorv1.LlamaCppModelStageFile) error {
	model, err := llamacpp.ResolveModel(root, id)
	if err != nil {
		return fmt.Errorf("model stage: layout: %w", err)
	}
	resolved := make([]string, 0, len(model.Files()))
	for _, file := range model.Files() {
		resolved = append(resolved, filepath.Base(file))
	}
	pinned := make([]string, 0, len(files))
	for _, file := range files {
		pinned = append(pinned, path.Base(file.GetPath()))
	}
	slices.Sort(resolved)
	slices.Sort(pinned)
	if !slices.Equal(resolved, pinned) {
		return fmt.Errorf("model stage: layout loads %d files, %d pinned: %w", len(resolved), len(pinned), constants.ErrLlamaCppModelLayoutInvalid)
	}
	return nil
}

// verifyStagedModel requires an existing model id to resolve to exactly the
// pinned files with the pinned sizes and digests.
func verifyStagedModel(root, id string, files []*operatorv1.LlamaCppModelStageFile) error {
	if err := matchLayout(root, id, files); err != nil {
		return err
	}
	for _, file := range files {
		name := path.Base(file.GetPath())
		digest, size, err := hashFile(filepath.Join(root, id, name))
		if err != nil {
			return fmt.Errorf("hash %s: %w", name, err)
		}
		if size != file.GetSizeBytes() || digest != file.GetSha256() {
			return fmt.Errorf("%s: %w", name, constants.ErrModelStageDigestMismatch)
		}
	}
	return nil
}

func hashFile(name string) (string, int64, error) {
	f, err := os.Open(name) //nolint:gosec // a file of a resolved model under the configured model root
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()
	hash := sha256.New()
	size, err := io.Copy(hash, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(hash.Sum(nil)), size, nil
}

// refresh makes the router serve modelID. It returns false when the router
// already lists it. Otherwise it restarts the router, which registers the
// model root's models at startup, and requires the new router to list it.
func (s *LlamaCppMaintenanceService) refresh(ctx context.Context, modelID string) (bool, error) {
	listed, err := s.routerLists(ctx, modelID)
	if err != nil {
		return false, err
	}
	if listed {
		return false, nil
	}
	if s.server == nil {
		return false, fmt.Errorf("model stage: in-process engine does not list the staged model: %w", constants.ErrLlamaCppModelNotFound)
	}
	if err := s.server.Restart(ctx); err != nil {
		return false, fmt.Errorf("model stage: restart router: %w", err)
	}
	listed, err = s.routerLists(ctx, modelID)
	if err != nil {
		return true, err
	}
	if !listed {
		return true, fmt.Errorf("model stage: router does not list the staged model after a restart: %w", constants.ErrLlamaCppModelNotFound)
	}
	return true, nil
}

func (s *LlamaCppMaintenanceService) routerLists(ctx context.Context, modelID string) (bool, error) {
	status, err := s.provider.Status(ctx)
	if err != nil {
		return false, fmt.Errorf("model stage: router models: %w", err)
	}
	return slices.Contains(status.Models, modelID), nil
}

// fail publishes a failed stage as its typed result and returns the error, so
// L5 signs a FAILED receipt. The log names the failure by its classification
// only; error text can carry model ids and paths (INV-STOR-LOG-01) and
// reaches the result through the egress scrubber.
func (s *LlamaCppMaintenanceService) fail(ctx context.Context, msg *PubSubCommandMessage, executionID string, cause error) (string, error) {
	errorType := modelMaintenanceErrorType(cause)
	s.logger.Warn("llama.cpp model stage failed", "execution_id", executionID, "error_type", errorType, logging.ErrorKindKey, logging.ErrorKindValue(cause))
	err := fmt.Errorf("llama.cpp maintenance: stage model: %w", cause)
	failedEvent := constants.Event.Operator.LlamaCppModelStage.Failed
	result := ollamaModelFailedResult(failedEvent, executionID, err.Error(), errorType)
	return "", errors.Join(err, publishLFEATypedResponseTo(ctx, s.client, s.config, s.logger, msg, failedEvent, result, s.eventsStore, s.scrubbing))
}
