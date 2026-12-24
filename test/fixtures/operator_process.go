// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration || e2e

package fixtures

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/certs"
	"github.com/zerotrustdata/ztd/internal/cli/serve"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
	"github.com/zerotrustdata/ztd/internal/services/keystore/keystoretest"
	"github.com/zerotrustdata/ztd/internal/services/operatordeploy"
	"github.com/zerotrustdata/ztd/internal/services/pubsub"
	"github.com/zerotrustdata/ztd/internal/testutil"
	"github.com/zerotrustdata/ztd/protocol"
)

// operatorStopTimeout bounds how long cleanup waits for one Operator to stop.
const operatorStopTimeout = 30 * time.Second

// OperatorHost is one machine an Operator runs on: a runtime root and the key
// store holding its master key. Successive Operator processes on the same host
// share both, as a restarted Operator on a real machine would.
type OperatorHost struct {
	WorkingDir string
	Keyring    keystore.Keyring
}

// NewOperatorHost provisions an isolated host.
func NewOperatorHost(t *testing.T) *OperatorHost {
	t.Helper()
	return &OperatorHost{WorkingDir: testutil.OperatorDir(t), Keyring: keystoretest.NewMemoryKeyring()}
}

// OperatorProcessOptions tunes one Operator process.
type OperatorProcessOptions struct {
	// HeartbeatInterval defaults to one second.
	HeartbeatInterval time.Duration
	// Capabilities are the Operator's declared capabilities, as
	// `ztd operator start --capabilities` passes them. Empty starts a Data
	// Operator.
	Capabilities constants.OperatorCapabilities
	// InferenceOllamaEndpoint is the provider an Operator with the inference
	// capability calls.
	InferenceOllamaEndpoint string
	// InferenceDecisionModels lists model tags authorized for System One
	// decision inference (/v1/systemone) on this Operator.
	InferenceDecisionModels []string
	// ProvenanceModelStorageRoot is the model store an Operator with the
	// provenance capability attests. The capability requires it.
	ProvenanceModelStorageRoot string
	// DeploymentID records the deployment launch ID for staged Operators.
	DeploymentID string
	// DeviceLinkKey overrides the one-time Device Link Key minted automatically
	// from the Gateway fixture when empty.
	DeviceLinkKey string
	// OperatorDeployLocalTargets redirects named deploy target hosts to local
	// directories and in-process starters for test fixtures without SSH.
	OperatorDeployLocalTargets operatordeploy.LocalTargets
}

// OperatorHeartbeat is one heartbeat the Gateway received from an Operator.
type OperatorHeartbeat struct {
	Payload []byte
	At      time.Time
}

// OperatorProcess is one in-process outbound Operator, started exactly as
// `ztd operator start` starts it, dialing the Gateway through a wire witness.
// Identity is the Operator's in-memory mTLS identity: the only place its
// certificate is held.
type OperatorProcess struct {
	Identity *certs.ClientIdentity

	gateway *GatewayFixture
	cancel  context.CancelFunc

	started  chan struct{}
	runtime  *serve.OperatorRuntime
	startErr error

	// exited is closed when the start-and-watch goroutine returns.
	exited chan struct{}

	// alive ends, with a cause, when the service fails or the process stops,
	// so waits on this Operator end with the reason instead of a timeout.
	alive context.Context
	kill  context.CancelCauseFunc

	heartbeats *eventLog[OperatorHeartbeat]

	mu         sync.Mutex
	unregister func()
	stopOnce   sync.Once
	stopErr    error
}

// LaunchOperator starts an Operator on host that dials the Gateway through the
// witness. It returns immediately; AwaitStarted blocks through enrollment.
// The process is stopped when the test ends.
func (w *OperatorWireWitness) LaunchOperator(t *testing.T, host *OperatorHost, opts OperatorProcessOptions) *OperatorProcess {
	t.Helper()
	if opts.HeartbeatInterval == 0 {
		opts.HeartbeatInterval = time.Second
	}

	identity := certs.NewClientIdentity(tls.Certificate{})
	w.Present(identity)

	ctx, cancel := context.WithCancel(context.Background())
	alive, kill := context.WithCancelCause(context.Background())
	p := &OperatorProcess{
		Identity:   identity,
		gateway:    w.gateway,
		cancel:     cancel,
		started:    make(chan struct{}),
		exited:     make(chan struct{}),
		alive:      alive,
		kill:       kill,
		heartbeats: newEventLog[OperatorHeartbeat](),
	}

	deviceLinkKey := opts.DeviceLinkKey
	if deviceLinkKey == "" {
		issued, err := w.gateway.Service.GetDeviceLinkKeyService().Generate(context.Background(), "", 0, 1)
		require.NoError(t, err, "mint device link key for operator fixture")
		deviceLinkKey = issued.Key
	}

	serveOpts := serve.ServeOperatorOptions{
		OperatorCapabilities:               opts.Capabilities,
		Endpoint:                           constants.LocalhostIP,
		HTTPSPort:                          w.TLSPort(),
		DeviceLinkKey:                      deviceLinkKey,
		WorkingDir:                         host.WorkingDir,
		DeploymentID:                       opts.DeploymentID,
		LaunchDir:                          host.WorkingDir,
		HeartbeatInterval:                  opts.HeartbeatInterval,
		Keyring:                            host.Keyring,
		InferenceOllamaEndpoint:            opts.InferenceOllamaEndpoint,
		InferenceDecisionModels:            opts.InferenceDecisionModels,
		ProvenanceOperatorModelStorageRoot: opts.ProvenanceModelStorageRoot,
		OperatorDeployLocalTargets:         opts.OperatorDeployLocalTargets,
	}
	deps := serve.OperatorRuntimeDeps{Logger: testutil.NewTestLogger(), ClientIdentity: identity}

	go func() {
		defer close(p.exited)
		p.runtime, p.startErr = serve.StartOperator(ctx, serveOpts, serve.VersionInfo{Version: "test", BuildID: "test"}, deps)
		close(p.started)
		if p.startErr != nil {
			p.kill(fmt.Errorf("operator process: start: %w", p.startErr))
			return
		}
		p.watch()
	}()

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), operatorStopTimeout)
		defer cancel()
		if err := p.Stop(ctx); err != nil {
			t.Errorf("operator process: stop: %v", err)
		}
	})
	return p
}

// watch ends alive with the cause when the running service fails or requests
// shutdown, and returns once alive has ended.
func (p *OperatorProcess) watch() {
	select {
	case err := <-p.runtime.Failed():
		p.kill(fmt.Errorf("operator process: service failed: %w", err))
	case <-p.runtime.Done():
		p.kill(fmt.Errorf("operator process: %w", constants.ErrOperatorShutdownRequested))
	case <-p.alive.Done():
	}
}

// AwaitStarted blocks until the Operator has enrolled and its service is
// running, then begins recording its heartbeats.
func (p *OperatorProcess) AwaitStarted(ctx context.Context) error {
	select {
	case <-p.started:
	case <-ctx.Done():
		return fmt.Errorf("operator process: await start: %w", ctx.Err())
	}
	if p.startErr != nil {
		return fmt.Errorf("operator process: start: %w", p.startErr)
	}
	workload, err := p.Workload()
	if err != nil {
		return fmt.Errorf("operator process: await start: %w", err)
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.unregister == nil {
		channel := pubsub.HeartbeatChannel(workload.OperatorID, workload.OperatorSessionID)
		p.unregister = p.gateway.Service.GetGatewayWebSocketHandler().RegisterHandler(channel, func(_ string, data []byte) {
			p.heartbeats.append(OperatorHeartbeat{Payload: append([]byte(nil), data...), At: time.Now()})
		})
	}
	return nil
}

// Leaf is the certificate the Operator currently holds in memory.
func (p *OperatorProcess) Leaf() (*x509.Certificate, error) {
	cert, ok := p.Identity.GetCertificate()
	if !ok {
		return nil, fmt.Errorf("operator process: leaf: %w", constants.ErrOperatorCertificateMissing)
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return nil, fmt.Errorf("operator process: parse leaf: %w", err)
	}
	return leaf, nil
}

// Workload is the Operator identity carried by the certificate in memory.
func (p *OperatorProcess) Workload() (protocol.OperatorWorkload, error) {
	leaf, err := p.Leaf()
	if err != nil {
		return protocol.OperatorWorkload{}, fmt.Errorf("operator process: workload: %w", err)
	}
	workload, ok := OperatorWorkloadOf(leaf)
	if !ok {
		return protocol.OperatorWorkload{}, fmt.Errorf("operator process: workload: leaf %s: %w", leaf.Subject, constants.ErrPubSubCertificateMissingOperatorID)
	}
	return workload, nil
}

// HeartbeatMark returns a position in the heartbeat record for
// AwaitHeartbeatAfter.
func (p *OperatorProcess) HeartbeatMark() int {
	return p.heartbeats.len()
}

// AwaitHeartbeat blocks until the Gateway receives a heartbeat from this
// Operator. AwaitStarted must have returned first.
func (p *OperatorProcess) AwaitHeartbeat(ctx context.Context) (OperatorHeartbeat, error) {
	return p.AwaitHeartbeatAfter(ctx, 0)
}

// AwaitHeartbeatAfter blocks until the Gateway receives a heartbeat recorded
// at or after mark. It ends early with the cause if the Operator fails.
func (p *OperatorProcess) AwaitHeartbeatAfter(ctx context.Context, mark int) (OperatorHeartbeat, error) {
	heartbeat, _, err := p.awaitHeartbeat(ctx, mark)
	return heartbeat, err
}

func (p *OperatorProcess) awaitHeartbeat(ctx context.Context, mark int) (OperatorHeartbeat, int, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(p.alive, func() { cancel(context.Cause(p.alive)) })
	defer stop()

	heartbeat, index, err := p.heartbeats.await(ctx, mark, func(OperatorHeartbeat) bool { return true })
	if err != nil {
		return OperatorHeartbeat{}, 0, fmt.Errorf("operator process: await heartbeat: %w", context.Cause(ctx))
	}
	return heartbeat, index, nil
}

// AwaitHeartbeatRecordedAfter blocks until the Gateway has recorded a
// heartbeat published at or after mark, and returns that heartbeat. The broker
// delivers a publish to in-process handlers, this fixture's included, before
// the Gateway records it, and processes one connection's publishes in order;
// the next heartbeat reaching this fixture therefore proves the previous one
// was recorded.
func (p *OperatorProcess) AwaitHeartbeatRecordedAfter(ctx context.Context, mark int) (OperatorHeartbeat, error) {
	recorded, index, err := p.awaitHeartbeat(ctx, mark)
	if err != nil {
		return OperatorHeartbeat{}, err
	}
	if _, _, err := p.awaitHeartbeat(ctx, index+1); err != nil {
		return OperatorHeartbeat{}, err
	}
	return recorded, nil
}

// Stop stops the Operator as a process exit would: its in-memory identity is
// gone with it. Stop is idempotent.
func (p *OperatorProcess) Stop(ctx context.Context) error {
	p.stopOnce.Do(func() {
		p.kill(fmt.Errorf("operator process: %w", constants.ErrOperatorStopped))
		p.cancel()
		select {
		case <-p.exited:
		case <-ctx.Done():
			p.stopErr = fmt.Errorf("operator process: stop: start did not return: %w", ctx.Err())
			return
		}
		p.mu.Lock()
		if p.unregister != nil {
			p.unregister()
		}
		p.mu.Unlock()
		if p.runtime == nil {
			return
		}
		if err := p.runtime.Stop(ctx); err != nil {
			p.stopErr = fmt.Errorf("operator process: stop: %w", err)
		}
	})
	return p.stopErr
}
