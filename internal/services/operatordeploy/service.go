// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package operatordeploy

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/uuid"
)

// LocalTarget stages a named deploy host on this machine without SSH: into
// DestDir when set, and started by StartFunc when set, in place of the binary
// the host would otherwise run. Only test fixtures supply local targets.
type LocalTarget struct {
	DestDir   string
	StartFunc func(ctx context.Context, dir, binary string, args []string) (int, error)
}

// LocalTargets maps a deploy hostname to its local target.
type LocalTargets map[string]LocalTarget

// HostLaunch is the one Operator a governed deploy stages on one host.
type HostLaunch struct {
	// BaseDir holds the host's binary cache.
	BaseDir string
	// Dir is the Operator's working directory.
	Dir string
	// LaunchID is the deployment ID the Operator starts under.
	LaunchID string
}

// DeployRequest configures staging and optional background startup across one
// or more hosts. The CLI stages Dirs under RemoteDir on every host with fresh
// launch IDs; a governed deploy sets Launches instead, one per host and aligned
// with HostList.
type DeployRequest struct {
	HostList       []string
	Dirs           []string
	RemoteDir      string
	Launches       []HostLaunch
	SourceBinary   string
	Port           int
	IdentityFile   string
	Parallel       int
	Stage          StageOptions
	EnsureRecovery func(dir string) error
	LocalTargets   LocalTargets
	RemoteFactory  RemoteDeployClientFactory
	Output         io.Writer
}

// LocalOperatorsDir creates the runtime's Operators directory and returns its
// absolute path: the base directory of every Operator deployed on this machine
// without an explicit destination, never the user's home directory.
func LocalOperatorsDir(ctx context.Context, files fs.RuntimeFileService) (string, error) {
	if err := files.MkdirAll(ctx, constants.OperatorsDirname, constants.PermDirPrivate); err != nil {
		return "", fmt.Errorf("operator deploy: create %s: %w", constants.OperatorsDirname, err)
	}
	return files.Resolve(constants.OperatorsDirname), nil
}

// DeployDeadline bounds a governed deploy of hosts hosts. L5 bounds its run
// with it, and the Gateway waits that long plus its dispatch margin.
func DeployDeadline(hosts int) time.Duration {
	return time.Duration(hosts) * constants.OperatorDeployHostTimeout
}

// hostLaunches returns each host's Operator launches: the governed request's
// own launch, or one fresh launch ID per directory for the CLI. A governed
// request whose launches do not align with its hosts fails closed before any
// host is reached.
func (req DeployRequest) hostLaunches(dirs []string) ([][]OperatorLaunch, []string, error) {
	launches := make([][]OperatorLaunch, len(req.HostList))
	bases := make([]string, len(req.HostList))
	if req.Launches != nil {
		if len(req.Launches) != len(req.HostList) {
			return nil, nil, fmt.Errorf("%w: %d launches for %d hosts", constants.ErrOperatorDeployFailed, len(req.Launches), len(req.HostList))
		}
		for i, launch := range req.Launches {
			if launch.LaunchID == "" || launch.Dir == "" || launch.BaseDir == "" {
				return nil, nil, fmt.Errorf("%w: host %q has no launch ID, directory, or base directory", constants.ErrOperatorDeployFailed, req.HostList[i])
			}
			launches[i] = []OperatorLaunch{{Dir: launch.Dir, LaunchID: launch.LaunchID}}
			bases[i] = launch.BaseDir
		}
		return launches, bases, nil
	}
	remoteDir := req.RemoteDir
	if remoteDir == "" {
		remoteDir = "~"
	}
	for i := range req.HostList {
		bases[i] = remoteDir
		for _, dir := range dirs {
			id, err := uuid.NewString()
			if err != nil {
				return nil, nil, fmt.Errorf("deployment launch identity: %w", err)
			}
			launches[i] = append(launches[i], OperatorLaunch{Dir: dir, LaunchID: id})
		}
	}
	return launches, bases, nil
}

// DeployOutcome holds the staged Operators and failed target identifiers from ExecuteDeploy.
type DeployOutcome struct {
	Deployed []DeployedOperator
	Failed   []string
}

// ExecuteDeploy stages the Operator binary across every host in req.HostList,
// runs optional preflight checks, and launches workers when req.Stage.Background
// is true. The caller must invoke the returned cleanup function when finished
// inspecting deployment state.
func ExecuteDeploy(ctx context.Context, req DeployRequest) (DeployOutcome, func(), error) {
	out := req.Output
	if out == nil {
		out = io.Discard
	}
	rFactory := req.RemoteFactory
	if rFactory == nil {
		rFactory = DefaultRemoteDeployClientFactory
	}
	parallel := req.Parallel
	if parallel <= 0 {
		parallel = MaxParallel
	}
	dirs := req.Dirs
	if len(dirs) == 0 {
		remoteDir := req.RemoteDir
		if remoteDir == "" {
			remoteDir = "~"
		}
		dirs = []string{remoteDir}
	}
	hostLaunches, hostBases, launchErr := req.hostLaunches(dirs)
	if launchErr != nil {
		return DeployOutcome{}, func() {}, launchErr
	}

	var outcome DeployOutcome
	var clients []RemoteDeployClient
	cleanup := func() {
		for _, c := range clients {
			_ = c.Close()
		}
	}
	var err error
	defer func() {
		if err != nil {
			cleanup()
		}
	}()

	for hostIndex, rawHost := range req.HostList {
		host := strings.TrimSpace(rawHost)
		override, hasOverride := req.LocalTargets[host]
		isLocal := IsLocalTarget(host) || hasOverride
		s := HostTransport{
			Host:               host,
			Port:               req.Port,
			IdentityFile:       req.IdentityFile,
			Local:              isLocal,
			EnsureRecovery:     req.EnsureRecovery,
			LocalStartFunc:     override.StartFunc,
			LocalPreflightFunc: req.Stage.PreflightFunc,
		}
		targetRemoteDir := hostBases[hostIndex]
		launches := hostLaunches[hostIndex]
		if hasOverride && override.DestDir != "" {
			targetRemoteDir = override.DestDir
			launches = []OperatorLaunch{{Dir: override.DestDir, LaunchID: launches[0].LaunchID}}
		}

		if isLocal {
			if override.StartFunc == nil {
				sourceBinary := req.SourceBinary
				if sourceBinary == "" {
					sourceBinary, err = os.Executable()
					if err != nil {
						return outcome, cleanup, fmt.Errorf("%w: %w", constants.ErrStatFailed, err)
					}
				}
				cache, prepErr := s.PrepareDir(ctx, strings.TrimSuffix(targetRemoteDir, "/")+"/.deploy-bin")
				if prepErr != nil {
					err = prepErr
					return outcome, cleanup, err
				}
				if instErr := s.InstallBinary(ctx, sourceBinary, cache); instErr != nil {
					err = instErr
					return outcome, cleanup, err
				}
				s.BinaryDir = cache
			} else if req.SourceBinary != "" {
				cache, prepErr := s.PrepareDir(ctx, strings.TrimSuffix(targetRemoteDir, "/")+"/.deploy-bin")
				if prepErr != nil {
					err = prepErr
					return outcome, cleanup, err
				}
				if instErr := s.InstallBinary(ctx, req.SourceBinary, cache); instErr != nil {
					err = instErr
					return outcome, cleanup, err
				}
				s.BinaryDir = cache
			}
			if req.Stage.Preflight != nil {
				if pfErr := s.PreflightGateway(ctx, req.Stage.Preflight); pfErr != nil {
					err = GatewayPreflightError(s.Host, req.Stage.Endpoint, pfErr)
					return outcome, cleanup, err
				}
			}
		} else {
			sourceBinary := req.SourceBinary
			if sourceBinary == "" {
				sourceBinary, err = os.Executable()
				if err != nil {
					return outcome, cleanup, fmt.Errorf("%w: %w", constants.ErrStatFailed, err)
				}
			}
			rc, dialErr := rFactory(ctx, host, req.Port, req.IdentityFile)
			if dialErr != nil {
				err = fmt.Errorf("connect to remote host %s: %w", host, dialErr)
				return outcome, cleanup, err
			}
			clients = append(clients, rc)
			s.RemoteClient = rc

			cache, upErr := rc.UploadBinary(ctx, sourceBinary, targetRemoteDir)
			if upErr != nil {
				err = fmt.Errorf("upload binary to %s: %w", host, upErr)
				return outcome, cleanup, err
			}
			s.BinaryDir = cache

			if req.Stage.Preflight != nil {
				if pfErr := s.PreflightGateway(ctx, req.Stage.Preflight); pfErr != nil {
					err = GatewayPreflightError(s.Host, req.Stage.Endpoint, pfErr)
					return outcome, cleanup, err
				}
			}
		}

		// When LocalStartFunc is provided with no SourceBinary (in-process test
		// fixture), link/install is skipped because the test starts the Operator
		// in-process directly against its launch directories.
		results := DeployOperatorBatch(ctx, s, req.SourceBinary, launches, req.Stage, parallel, func(result DeployOperatorResult) {
			_, _ = io.WriteString(out, result.Output)
			if result.Err != nil {
				_, _ = fmt.Fprintf(out, "Failed to deploy %s:%s: %v\n", s.Host, result.Dir, result.Err)
			}
		})
		for _, result := range results {
			if result.Err != nil {
				outcome.Failed = append(outcome.Failed, s.Host+":"+result.Dir)
				continue
			}
			outcome.Deployed = append(outcome.Deployed, result.Op)
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			err = ctxErr
			return outcome, cleanup, err
		}
	}
	return outcome, cleanup, nil
}
