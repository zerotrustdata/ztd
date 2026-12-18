// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package consensuscmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/zerotrustdata/ztd/internal/cli/auth"
	authcmd "github.com/zerotrustdata/ztd/internal/cli/cmd/auth"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/cmdtest"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
	"github.com/zerotrustdata/ztd/internal/services/keystore/keystoretest"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

const (
	tribunalTestTag    = "vote-model"
	tribunalTestDigest = "abababababababababababababababababababababababababababababababab"
	// tribunalHostedTag is a hosted registry model; its registry digest is the
	// hosted model identity digest.
	tribunalHostedTag    = "gemini-3.6-flash"
	tribunalHostedDigest = "cdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd"
)

// fakeAppEnroller completes enrollment without touching keys or the Gateway.
type fakeAppEnroller struct{}

func (fakeAppEnroller) Enroll(context.Context, io.Writer) (*models.PlatformEnrollmentCompleteResponse, error) {
	return nil, nil
}

// writeTribunalRegistry freezes a registry with one local variant whose digest
// is stored in the provider's "sha256:" form, so normalization is exercised,
// and one hosted Gemini variant pinned by its identity digest.
func writeTribunalRegistry(t *testing.T, fileSvc fs.RuntimeFileService) {
	t.Helper()
	ctx := context.Background()
	variants := []*evalv1.ModelVariant{{
		VariantId:      "variant-vote",
		ProviderClass:  "ollama",
		ServedModelTag: tribunalTestTag,
		ModelDigest:    "sha256:" + tribunalTestDigest,
	}, {
		VariantId:      "variant-hosted-vote",
		ProviderClass:  constants.InferenceProviderGemini,
		ServedModelTag: tribunalHostedTag,
		ModelDigest:    tribunalHostedDigest,
		ModelFormat:    constants.HostedModelFormat,
	}}
	freeze, err := evaluation.MaterializeModelRegistry("campaign-tribunal-test", variants)
	require.NoError(t, err)
	raw := make([]json.RawMessage, 0, len(variants))
	for _, variant := range variants {
		encoded, err := protojson.Marshal(variant)
		require.NoError(t, err)
		raw = append(raw, encoded)
	}
	payload, err := json.Marshal(struct {
		CampaignID          string            `json:"campaign_id"`
		ModelRegistryDigest string            `json:"model_registry_digest"`
		Variants            []json.RawMessage `json:"variants"`
	}{
		CampaignID:          "campaign-tribunal-test",
		ModelRegistryDigest: freeze.RegistryDigest,
		Variants:            raw,
	})
	require.NoError(t, err)
	require.NoError(t, fileSvc.MkdirAll(ctx, constants.EvaluationDirname, constants.PermDirStandard))
	require.NoError(t, fileSvc.WriteFile(ctx, evaluation.DefaultModelInventoryRelPath, payload, constants.PermFileReadOnly))
}

// runEnrollTribunal executes `enroll tribunal` over a fresh runtime tree with
// a registry frozen for tribunalTestTag. enrolled marks members whose sealed
// key already exists. It returns stdout and the app IDs that were enrolled.
func runEnrollTribunal(t *testing.T, client authcmd.APIClient, enrolled map[string]bool, args ...string) (string, []string, error) {
	t.Helper()
	fileSvc, cfg := cmdtest.NewCmdTestEnv(t)
	writeTribunalRegistry(t, fileSvc)
	var enrolledNow []string
	deps := tribunalEnrollDeps{
		configLoader:   cmdtest.ConfigLoaderFor(cfg),
		fileSvcFactory: cmdtest.FileSvcFactoryFor(fileSvc),
		enrollerFactory: func(appName string, _ fs.RuntimeFileService, _ *config.Config, _ *slog.Logger, _ ...auth.AppEnrollmentOptions) (authcmd.AppEnroller, error) {
			enrolledNow = append(enrolledNow, appName)
			return fakeAppEnroller{}, nil
		},
		inspectMemberKey: func(_ context.Context, _ fs.RuntimeFileService, _ *config.Config, appID string) (tribunalMemberKeyState, error) {
			if enrolled[appID] {
				return tribunalMemberKeyUsable, nil
			}
			return tribunalMemberKeyAbsent, nil
		},
	}
	cmd := &cobra.Command{Use: "enroll"}
	cmd.AddCommand(enrollTribunalCmd(func() (authcmd.APIClient, error) { return client, nil }, deps))
	var output bytes.Buffer
	cmd.SetOut(&output)
	cmd.SetErr(&output)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return output.String(), enrolledNow, err
}

func tribunalBindingBody(t *testing.T, quorum int) []byte {
	t.Helper()
	members := constants.TribunalConsensusMemberAppIDs()
	body, err := json.Marshal(models.ConsensusPolicy{
		ID:              string(constants.DocIDConsensusBinding),
		AppID:           members[0],
		MemberAppIDs:    members,
		Quorum:          quorum,
		RequireDistinct: true,
		Provider:        string(constants.ConsensusProviderTribunal),
		ModelTag:        tribunalTestTag,
		ModelDigest:     tribunalTestDigest,
		Enabled:         true,
	})
	require.NoError(t, err)
	return body
}

func TestConsensusEnrollTribunal_Validation(t *testing.T) {
	for _, tc := range []struct {
		name      string
		args      []string
		wantError error
	}{
		{name: "missing model", args: []string{"tribunal"}, wantError: constants.ErrMissingRequiredField},
		{name: "blank model", args: []string{"tribunal", "--model", "   "}, wantError: constants.ErrMissingRequiredField},
		{name: "quorum below minimum", args: []string{"tribunal", "--model", tribunalTestTag, "--quorum", "2"}, wantError: constants.ErrConsensusQuorumInvalid},
		{name: "quorum above member count", args: []string{"tribunal", "--model", tribunalTestTag, "--quorum", "6"}, wantError: constants.ErrConsensusQuorumInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &cmdtest.MockAPIClient{}
			_, enrolled, err := runEnrollTribunal(t, client, nil, tc.args...)
			require.ErrorIs(t, err, tc.wantError)
			require.Empty(t, client.PostCalls)
			require.Empty(t, enrolled)
		})
	}
}

func TestConsensusEnrollTribunal_UnknownTagIsNotFound(t *testing.T) {
	client := &cmdtest.MockAPIClient{}
	_, enrolled, err := runEnrollTribunal(t, client, nil, "tribunal", "--model", "missing-tag")
	require.ErrorIs(t, err, constants.ErrNotFound)
	require.ErrorContains(t, err, "missing-tag")
	require.Empty(t, client.PostCalls)
	require.Empty(t, enrolled)
}

func TestConsensusEnrollTribunal_ResumeSkipsEnrolledMembers(t *testing.T) {
	members := constants.TribunalConsensusMemberAppIDs()
	for _, tc := range []struct {
		name       string
		enrolled   map[string]bool
		wantEnroll []string
	}{
		{name: "fresh enrolls every member in canonical order", enrolled: nil, wantEnroll: members},
		{name: "re-run skips members with sealed keys", enrolled: map[string]bool{members[0]: true, members[1]: true}, wantEnroll: members[2:]},
		{name: "all keys present enrolls nobody", enrolled: map[string]bool{members[0]: true, members[1]: true, members[2]: true, members[3]: true, members[4]: true}, wantEnroll: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &cmdtest.MockAPIClient{PostResp: tribunalBindingBody(t, constants.TribunalConsensusDefaultQuorum)}
			_, enrolled, err := runEnrollTribunal(t, client, tc.enrolled, "tribunal", "--model", tribunalTestTag)
			require.NoError(t, err)
			require.Equal(t, tc.wantEnroll, enrolled)
			require.Len(t, client.PostCalls, 1)
		})
	}
}

func TestConsensusEnrollTribunal_BindRequestBody(t *testing.T) {
	members := constants.TribunalConsensusMemberAppIDs()
	for _, tc := range []struct {
		name       string
		args       []string
		wantQuorum int
	}{
		{name: "default quorum", args: []string{"tribunal", "--model", tribunalTestTag}, wantQuorum: constants.TribunalConsensusDefaultQuorum},
		{name: "explicit quorum", args: []string{"tribunal", "--model", " " + tribunalTestTag + " ", "--quorum", "4"}, wantQuorum: 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &cmdtest.MockAPIClient{PostResp: tribunalBindingBody(t, tc.wantQuorum)}
			_, _, err := runEnrollTribunal(t, client, map[string]bool{members[0]: true}, tc.args...)
			require.NoError(t, err)
			require.Len(t, client.PostCalls, 1)
			require.Equal(t, constants.APIPaths.AuthPlatformEnrollmentConsensus, client.PostCalls[0].Path)
			require.Equal(t, models.PlatformEnrollmentBindConsensusRequest{
				AppID:        members[0],
				MemberAppIDs: members,
				Quorum:       tc.wantQuorum,
				Provider:     string(constants.ConsensusProviderTribunal),
				ModelTag:     tribunalTestTag,
				ModelDigest:  tribunalTestDigest,
			}, client.PostCalls[0].Body)
		})
	}
}

// TestConsensusEnrollTribunal_HostedRegistryModelBindsItsProviderClass: a
// hosted registry tag binds exactly like a local one, pinned by its identity
// digest, and the binding names the hosted class the vote dispatch selects.
func TestConsensusEnrollTribunal_HostedRegistryModelBindsItsProviderClass(t *testing.T) {
	members := constants.TribunalConsensusMemberAppIDs()
	policy := models.ConsensusPolicy{ID: string(constants.DocIDConsensusBinding), AppID: members[0], MemberAppIDs: members, Quorum: constants.TribunalConsensusDefaultQuorum, RequireDistinct: true, Provider: string(constants.ConsensusProviderTribunal), ModelTag: tribunalHostedTag, ModelDigest: tribunalHostedDigest, ModelProviderClass: constants.InferenceProviderGemini, Enabled: true}
	body, err := json.Marshal(policy)
	require.NoError(t, err)
	client := &cmdtest.MockAPIClient{PostResp: body}
	_, _, err = runEnrollTribunal(t, client, map[string]bool{members[0]: true}, "tribunal", "--model", tribunalHostedTag)
	require.NoError(t, err)
	require.Len(t, client.PostCalls, 1)
	require.Equal(t, models.PlatformEnrollmentBindConsensusRequest{
		AppID:              members[0],
		MemberAppIDs:       members,
		Quorum:             constants.TribunalConsensusDefaultQuorum,
		Provider:           string(constants.ConsensusProviderTribunal),
		ModelTag:           tribunalHostedTag,
		ModelDigest:        tribunalHostedDigest,
		ModelProviderClass: constants.InferenceProviderGemini,
	}, client.PostCalls[0].Body)
}

// TestConsensusEnrollTribunal_RejectsBindingWithoutHostedClass: a Gateway
// answer that drops the hosted class would route votes to the local provider.
func TestConsensusEnrollTribunal_RejectsBindingWithoutHostedClass(t *testing.T) {
	members := constants.TribunalConsensusMemberAppIDs()
	policy := models.ConsensusPolicy{ID: string(constants.DocIDConsensusBinding), AppID: members[0], MemberAppIDs: members, Quorum: constants.TribunalConsensusDefaultQuorum, Provider: string(constants.ConsensusProviderTribunal), ModelTag: tribunalHostedTag, ModelDigest: tribunalHostedDigest, Enabled: true}
	body, err := json.Marshal(policy)
	require.NoError(t, err)
	client := &cmdtest.MockAPIClient{PostResp: body}
	_, _, err = runEnrollTribunal(t, client, map[string]bool{members[0]: true}, "tribunal", "--model", tribunalHostedTag)
	require.ErrorIs(t, err, constants.ErrInvalidJSONResponse)
}

// TestConsensusEnrollTribunal_HostedModelRejectsDecisionVotes: a hosted
// registry model serves generative votes only; nothing is enrolled or posted.
func TestConsensusEnrollTribunal_HostedModelRejectsDecisionVotes(t *testing.T) {
	client := &cmdtest.MockAPIClient{}
	_, enrolled, err := runEnrollTribunal(t, client, nil, "tribunal", "--model", tribunalHostedTag, "--vote-kind", "decision", "--inference-operator", "op-decision")
	require.ErrorIs(t, err, constants.ErrConsensusDecisionBindingInvalid)
	require.Empty(t, client.PostCalls)
	require.Empty(t, enrolled)
}

func TestConsensusEnrollTribunal_PrintsPostureSuspension(t *testing.T) {
	for _, posture := range []constants.Posture{constants.PostureRatify, constants.PostureNotary} {
		t.Run(string(posture), func(t *testing.T) {
			suspension := models.PlatformEnrollmentL3SuspensionResponse{Status: models.PlatformEnrollmentStatusL3Required, Posture: posture, TxHash: "tribunal-binding-hash", ApprovalURL: "https://gateway.example/approve/tribunal-binding-hash", ExpiresAt: time.Now().Add(time.Minute)}
			body, err := json.Marshal(suspension)
			require.NoError(t, err)
			client := &cmdtest.MockAPIClient{PostResp: body}
			output, enrolled, err := runEnrollTribunal(t, client, nil, "tribunal", "--model", tribunalTestTag)
			require.NoError(t, err)
			require.Len(t, enrolled, len(constants.TribunalConsensusMemberAppIDs()))
			require.Contains(t, output, posture.HumanApprovalReason())
			require.Contains(t, output, suspension.ApprovalURL)
			require.Contains(t, output, suspension.TxHash)
			require.Len(t, client.PostCalls, 1)
			require.Empty(t, client.GetCalls)
		})
	}
}

func TestConsensusEnrollTribunal_RejectsMismatchedBinding(t *testing.T) {
	policy := models.ConsensusPolicy{ID: string(constants.DocIDConsensusBinding), AppID: constants.TribunalConsensusMemberAppIDs()[0], MemberAppIDs: constants.TribunalConsensusMemberAppIDs(), Quorum: constants.TribunalConsensusDefaultQuorum, Provider: string(constants.ConsensusProviderTribunal), ModelTag: tribunalTestTag, ModelDigest: strings.Repeat("cd", 32), Enabled: true}
	body, err := json.Marshal(policy)
	require.NoError(t, err)
	client := &cmdtest.MockAPIClient{PostResp: body}
	_, _, err = runEnrollTribunal(t, client, map[string]bool{constants.TribunalConsensusMemberAppIDs()[0]: true}, "tribunal", "--model", tribunalTestTag)
	require.ErrorIs(t, err, constants.ErrInvalidJSONResponse)
}

type tribunalRoutingMockClient struct {
	getResp     map[string][]byte
	postHandler func(path string, body any) ([]byte, error)
	postCalls   []cmdtest.MockPostCall
	getCalls    []string
}

func (c *tribunalRoutingMockClient) Get(path string) ([]byte, error) {
	c.getCalls = append(c.getCalls, path)
	if resp, ok := c.getResp[path]; ok {
		return resp, nil
	}
	return nil, constants.ErrNotFound
}

func (c *tribunalRoutingMockClient) Post(path string, body any) ([]byte, error) {
	c.postCalls = append(c.postCalls, cmdtest.MockPostCall{Path: path, Body: body})
	if c.postHandler != nil {
		return c.postHandler(path, body)
	}
	return nil, nil
}

func (c *tribunalRoutingMockClient) Put(string, any) ([]byte, error) { return nil, nil }
func (c *tribunalRoutingMockClient) Delete(string) ([]byte, error)   { return nil, nil }

type failingTribunalKeyring struct{ err error }

func (k failingTribunalKeyring) Name() string                       { return "locked-keyring" }
func (k failingTribunalKeyring) StoreMasterKey([]byte) error        { return k.err }
func (k failingTribunalKeyring) RetrieveMasterKey() ([]byte, error) { return nil, k.err }
func (k failingTribunalKeyring) DeleteMasterKey() error             { return k.err }

var _ keystore.Keyring = failingTribunalKeyring{}

type tribunalEnrollerFunc func(context.Context, io.Writer) (*models.PlatformEnrollmentCompleteResponse, error)

func (f tribunalEnrollerFunc) Enroll(ctx context.Context, out io.Writer) (*models.PlatformEnrollmentCompleteResponse, error) {
	return f(ctx, out)
}

func TestConsensusEnrollTribunal_RevokesStaleMemberAndPreservesInFlightPendingRequest(t *testing.T) {
	members := constants.TribunalConsensusMemberAppIDs()
	fileSvc, cfg := cmdtest.NewCmdTestEnv(t)
	writeTribunalRegistry(t, fileSvc)

	// Seal tribunal-axiom's signing key under a prior master key, then isolate onto an empty identity keyring.
	require.NoError(t, auth.SealIdentityKey(context.Background(), fileSvc, cfg, cfg.AppSigningKeyFile(members[0]), bytes.Repeat([]byte{0x11}, 32)))
	cfg.IdentityKeyring = keystoretest.NewMemoryKeyring()

	// Seed an in-flight pending attempt sealed under the new isolated identity keyring so we verify it is preserved.
	require.NoError(t, auth.SealIdentityKey(
		context.Background(), fileSvc, cfg,
		fileSvc.Resolve("pki/pending-enrollment/app_"+members[0]+".json"),
		[]byte(`{"request_id":"req-inflight","token":"tok","app_name":"tribunal-axiom"}`),
	))

	enrolledResp, err := json.Marshal(models.PlatformEnrollmentEnrolledResponse{
		Enrollments: []models.PlatformEnrollmentEnrolledRequest{
			{RequestID: "req-stale-old", ComponentKind: models.PlatformComponentApplication, ComponentName: members[0], State: models.PlatformEnrollmentStateCompleted},
			{RequestID: "req-inflight", ComponentKind: models.PlatformComponentApplication, ComponentName: members[0], State: models.PlatformEnrollmentStateCompleted},
			{RequestID: "req-other-revoked", ComponentKind: models.PlatformComponentApplication, ComponentName: members[0], State: models.PlatformEnrollmentStateRevoked},
		},
	})
	require.NoError(t, err)
	revokeResp, err := json.Marshal(models.PlatformEnrollmentRevokeResponse{
		RequestID:     "req-stale-old",
		ComponentKind: models.PlatformComponentApplication,
		State:         models.PlatformEnrollmentStateRevoked,
	})
	require.NoError(t, err)

	var revokedIDs []string
	client := &tribunalRoutingMockClient{
		getResp: map[string][]byte{constants.APIPaths.AuthPlatformEnrollmentEnrolled: enrolledResp},
		postHandler: func(path string, body any) ([]byte, error) {
			switch path {
			case constants.APIPaths.AuthPlatformEnrollmentRevoke:
				req := body.(models.PlatformEnrollmentRevokeRequest)
				revokedIDs = append(revokedIDs, req.RequestID)
				return revokeResp, nil
			case constants.APIPaths.AuthPlatformEnrollmentConsensus:
				return tribunalBindingBody(t, constants.TribunalConsensusDefaultQuorum), nil
			default:
				t.Fatalf("unexpected POST %s", path)
				return nil, nil
			}
		},
	}

	var enrolledNow []string
	deps := tribunalEnrollDeps{
		configLoader:   cmdtest.ConfigLoaderFor(cfg),
		fileSvcFactory: cmdtest.FileSvcFactoryFor(fileSvc),
		enrollerFactory: func(appName string, _ fs.RuntimeFileService, _ *config.Config, _ *slog.Logger, _ ...auth.AppEnrollmentOptions) (authcmd.AppEnroller, error) {
			enrolledNow = append(enrolledNow, appName)
			return fakeAppEnroller{}, nil
		},
		inspectMemberKey: func(ctx context.Context, fsSvc fs.RuntimeFileService, c *config.Config, appID string) (tribunalMemberKeyState, error) {
			if appID == members[0] {
				return inspectTribunalMemberKey(ctx, fsSvc, c, appID)
			}
			return tribunalMemberKeyUsable, nil
		},
	}

	cmd := &cobra.Command{Use: "enroll"}
	cmd.AddCommand(enrollTribunalCmd(func() (authcmd.APIClient, error) { return client, nil }, deps))
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"tribunal", "--model", tribunalTestTag})

	require.NoError(t, cmd.Execute())
	assert.Equal(t, []string{"req-stale-old"}, revokedIDs, "only the stale completed enrollment must be revoked; the in-flight pending request must be preserved")
	assert.Equal(t, []string{members[0]}, enrolledNow)
	assert.Contains(t, errBuf.String(), "Revoked prior enrollment req-stale-old")
}

func TestConsensusEnrollTribunal_RevokesAndRetriesOnSigningKeyConflict(t *testing.T) {
	members := constants.TribunalConsensusMemberAppIDs()
	fileSvc, cfg := cmdtest.NewCmdTestEnv(t)
	writeTribunalRegistry(t, fileSvc)

	enrolledResp, err := json.Marshal(models.PlatformEnrollmentEnrolledResponse{
		Enrollments: []models.PlatformEnrollmentEnrolledRequest{
			{RequestID: "req-prior-active", ComponentKind: models.PlatformComponentApplication, ComponentName: members[0], State: models.PlatformEnrollmentStateCompleted},
		},
	})
	require.NoError(t, err)
	revokeResp, err := json.Marshal(models.PlatformEnrollmentRevokeResponse{
		RequestID:     "req-prior-active",
		ComponentKind: models.PlatformComponentApplication,
		State:         models.PlatformEnrollmentStateRevoked,
	})
	require.NoError(t, err)

	var revokedIDs []string
	client := &tribunalRoutingMockClient{
		getResp: map[string][]byte{constants.APIPaths.AuthPlatformEnrollmentEnrolled: enrolledResp},
		postHandler: func(path string, body any) ([]byte, error) {
			switch path {
			case constants.APIPaths.AuthPlatformEnrollmentRevoke:
				req := body.(models.PlatformEnrollmentRevokeRequest)
				revokedIDs = append(revokedIDs, req.RequestID)
				return revokeResp, nil
			case constants.APIPaths.AuthPlatformEnrollmentConsensus:
				return tribunalBindingBody(t, constants.TribunalConsensusDefaultQuorum), nil
			default:
				t.Fatalf("unexpected POST %s", path)
				return nil, nil
			}
		},
	}

	attempts := 0
	deps := tribunalEnrollDeps{
		configLoader:   cmdtest.ConfigLoaderFor(cfg),
		fileSvcFactory: cmdtest.FileSvcFactoryFor(fileSvc),
		enrollerFactory: func(appName string, _ fs.RuntimeFileService, _ *config.Config, _ *slog.Logger, _ ...auth.AppEnrollmentOptions) (authcmd.AppEnroller, error) {
			return tribunalEnrollerFunc(func(context.Context, io.Writer) (*models.PlatformEnrollmentCompleteResponse, error) {
				attempts++
				if attempts == 1 {
					return nil, constants.ErrPlatformEnrollmentSigningKeyConflict
				}
				return &models.PlatformEnrollmentCompleteResponse{}, nil
			}), nil
		},
		inspectMemberKey: func(_ context.Context, _ fs.RuntimeFileService, _ *config.Config, appID string) (tribunalMemberKeyState, error) {
			if appID == members[0] {
				return tribunalMemberKeyAbsent, nil
			}
			return tribunalMemberKeyUsable, nil
		},
	}

	cmd := &cobra.Command{Use: "enroll"}
	cmd.AddCommand(enrollTribunalCmd(func() (authcmd.APIClient, error) { return client, nil }, deps))
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"tribunal", "--model", tribunalTestTag})

	require.NoError(t, cmd.Execute())
	assert.Equal(t, 2, attempts)
	assert.Equal(t, []string{"req-prior-active"}, revokedIDs)
}

func TestConsensusEnrollTribunal_FailsClosedWhenIdentityKeyStoreLocked(t *testing.T) {
	members := constants.TribunalConsensusMemberAppIDs()
	fileSvc, cfg := cmdtest.NewCmdTestEnv(t)
	writeTribunalRegistry(t, fileSvc)

	require.NoError(t, auth.SealIdentityKey(context.Background(), fileSvc, cfg, cfg.AppSigningKeyFile(members[0]), bytes.Repeat([]byte{0x22}, 32)))
	cfg.IdentityKeyring = failingTribunalKeyring{err: constants.ErrKeyStoreSSHAgentKeyMissing}

	client := &cmdtest.MockAPIClient{}
	enrollCalls := 0
	deps := tribunalEnrollDeps{
		configLoader:   cmdtest.ConfigLoaderFor(cfg),
		fileSvcFactory: cmdtest.FileSvcFactoryFor(fileSvc),
		enrollerFactory: func(string, fs.RuntimeFileService, *config.Config, *slog.Logger, ...auth.AppEnrollmentOptions) (authcmd.AppEnroller, error) {
			enrollCalls++
			return fakeAppEnroller{}, nil
		},
		inspectMemberKey: inspectTribunalMemberKey,
	}

	cmd := &cobra.Command{Use: "enroll"}
	cmd.AddCommand(enrollTribunalCmd(func() (authcmd.APIClient, error) { return client, nil }, deps))
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"tribunal", "--model", tribunalTestTag})

	err := cmd.Execute()
	require.Error(t, err)
	require.ErrorIs(t, err, constants.ErrKeyStoreSSHAgentKeyMissing)
	assert.Zero(t, enrollCalls, "locked identity keystore must fail closed without re-enrolling")
	assert.Empty(t, client.GetCalls)
	assert.Empty(t, client.PostCalls)
}

func TestConsensusEnrollTribunal_FailsClosedWhenSSHAgentSocketMissing(t *testing.T) {
	members := constants.TribunalConsensusMemberAppIDs()
	fileSvc, cfg := cmdtest.NewCmdTestEnv(t)
	writeTribunalRegistry(t, fileSvc)

	require.NoError(t, auth.SealIdentityKey(context.Background(), fileSvc, cfg, cfg.AppSigningKeyFile(members[0]), bytes.Repeat([]byte{0x33}, 32)))
	cfg.IdentityKeyring = failingTribunalKeyring{err: fmt.Errorf("ssh-agent unavailable: dial unix /tmp/dead-agent.sock: %w", os.ErrNotExist)}

	client := &cmdtest.MockAPIClient{}
	enrollCalls := 0
	deps := tribunalEnrollDeps{
		configLoader:   cmdtest.ConfigLoaderFor(cfg),
		fileSvcFactory: cmdtest.FileSvcFactoryFor(fileSvc),
		enrollerFactory: func(string, fs.RuntimeFileService, *config.Config, *slog.Logger, ...auth.AppEnrollmentOptions) (authcmd.AppEnroller, error) {
			enrollCalls++
			return fakeAppEnroller{}, nil
		},
		inspectMemberKey: inspectTribunalMemberKey,
	}

	cmd := &cobra.Command{Use: "enroll"}
	cmd.AddCommand(enrollTribunalCmd(func() (authcmd.APIClient, error) { return client, nil }, deps))
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"tribunal", "--model", tribunalTestTag})

	err := cmd.Execute()
	require.Error(t, err)
	require.ErrorIs(t, err, constants.ErrIdentityFileUnseal)
	assert.Zero(t, enrollCalls, "missing ssh-agent socket ENOENT must fail closed without re-enrolling or revoking valid tribunal keys")
	assert.Empty(t, client.GetCalls)
	assert.Empty(t, client.PostCalls)
}
