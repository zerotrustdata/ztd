// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package authcmd

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/auth"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/httpclient"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/pkg/certutil"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
	"github.com/zerotrustdata/ztd/internal/services/vault"
)

func approveRecoveryCmd() *cobra.Command {
	return approveRecoveryCmdWithConfig(shared.LoadConfig, DefaultAPIClientFactory, shared.NewFileSvc)
}

func approveRecoveryCmdWithConfig(
	configLoader func(string) (*config.Config, error),
	clientFactory APIClientFactory,
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
) *cobra.Command {
	var (
		deny        bool
		gatewayHost bool
	)
	cmd := &cobra.Command{
		Use:   "approve-recovery <token>",
		Short: "Approve or deny a pending CLI recovery request via mTLS or Gateway host Root CA",
		Long: `Approve or deny a pending CLI recovery request from a CLI's login/recovery run.

By default, this command uses the local enrolled CLI identity (mTLS).

When recovering a headless Gateway host with no other enrolled CLI or browser
passkey, pass --gateway-host on the Gateway host itself to authenticate the
decision with a proof-of-possession signature from the Gateway's own Root CA
private key (sealed under the Gateway host's runtime keystore).

Use --deny to reject the request instead of approving it.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			token := args[0]
			cfg, err := configLoader("")
			if err != nil {
				return err
			}

			fileSvc, err := fileSvcFactory("", slog.Default())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
			}

			var resp models.CLIRecoveryApproveResponse
			if gatewayHost {
				resp, err = approveRecoveryAsGatewayHost(shared.CommandContext(cmd), fileSvc, cfg, token, !deny)
				if err != nil {
					return err
				}
			} else {
				client, err := clientFactory(fileSvc, cfg)
				if err != nil {
					return fmt.Errorf("approve-recovery: create API client: %w", err)
				}

				respBody, err := client.Post(
					constants.APIPaths.AuthCLIRecoveryApproveCLI,
					models.CLIRecoveryApproveRequest{Token: token, Approve: !deny},
				)
				if err != nil {
					return fmt.Errorf("approve-recovery: post approve: %w", err)
				}

				if err := json.Unmarshal(respBody, &resp); err != nil {
					return fmt.Errorf("approve-recovery: parse response: %w", err)
				}
			}

			switch resp.State {
			case models.CLIRecoveryStateApproved:
				if gatewayHost {
					cmd.Printf("Recovery request approved (verified via Gateway host Root CA).\n")
				} else {
					cmd.Printf("Recovery request approved.\n")
				}
				return nil
			case models.CLIRecoveryStateDenied:
				cmd.Printf("Recovery request denied.\n")
				return nil
			default:
				return fmt.Errorf("approve-recovery: %w: state %q", constants.ErrCLIRecoveryRequestFailed, resp.State)
			}
		},
	}

	cmd.Flags().BoolVar(&deny, "deny", false,
		"Deny the recovery request instead of approving it.")
	cmd.Flags().BoolVar(&gatewayHost, constants.Flag.GatewayHost, false,
		"Approve locally on the Gateway host using proof of possession of the Gateway's keystore-sealed Root CA key (no enrolled CLI required).")
	return cmd
}

func approveRecoveryAsGatewayHost(
	ctx context.Context,
	fileSvc fs.RuntimeFileService,
	cfg *config.Config,
	token string,
	approve bool,
) (models.CLIRecoveryApproveResponse, error) {
	isGateway, err := fileSvc.FileExists(ctx, constants.GatewayRuntimeMarker)
	if err != nil {
		return models.CLIRecoveryApproveResponse{}, fmt.Errorf("approve-recovery: inspect gateway runtime: %w", err)
	}
	if !isGateway {
		return models.CLIRecoveryApproveResponse{}, fmt.Errorf("approve-recovery: --%s must be run from the Gateway runtime directory (%s missing): %w",
			constants.Flag.GatewayHost, constants.GatewayRuntimeMarker, constants.ErrNotFound)
	}

	ks, err := keystore.NewWithFS(fileSvc, slog.New(slog.DiscardHandler), keystore.Options{Keyring: cfg.Keyring})
	if err != nil {
		return models.CLIRecoveryApproveResponse{}, fmt.Errorf("approve-recovery: open gateway keystore: %w", err)
	}
	defer ks.Close()

	rootKeyHex, err := ks.DecryptSecret(constants.SecretsFileCARootKey)
	if err != nil {
		return models.CLIRecoveryApproveResponse{}, fmt.Errorf("approve-recovery: decrypt gateway root CA key: %w", err)
	}
	rootKeyDER, err := hex.DecodeString(rootKeyHex)
	if err != nil {
		return models.CLIRecoveryApproveResponse{}, fmt.Errorf("approve-recovery: decode gateway root CA key: %w", err)
	}
	defer vault.SecureZero(rootKeyDER)

	rootKey, err := pqcrypto.ParsePrivateKeyPKCS8(rootKeyDER)
	if err != nil {
		return models.CLIRecoveryApproveResponse{}, fmt.Errorf("approve-recovery: parse gateway root CA key: %w", err)
	}
	sig, err := pqcrypto.Sign(rootKey, certutil.CLIHostRecoveryProofDigest(token, approve))
	if err != nil {
		return models.CLIRecoveryApproveResponse{}, fmt.Errorf("approve-recovery: sign host approval proof: %w", err)
	}

	client, err := auth.BuildTrustedClient(fileSvc, cfg, 30*time.Second)
	if err != nil {
		return models.CLIRecoveryApproveResponse{}, fmt.Errorf("approve-recovery: build trusted TLS client: %w", err)
	}

	payload, err := json.Marshal(models.CLIRecoveryHostApproveRequest{
		Token:     token,
		Approve:   approve,
		Signature: base64.StdEncoding.EncodeToString(sig),
	})
	if err != nil {
		return models.CLIRecoveryApproveResponse{}, fmt.Errorf("approve-recovery: marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.OperatorPublicURL()+constants.APIPaths.AuthCLIRecoveryApproveHost, bytes.NewReader(payload))
	if err != nil {
		return models.CLIRecoveryApproveResponse{}, fmt.Errorf("approve-recovery: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	httpResp, err := client.Do(req)
	if err != nil {
		return models.CLIRecoveryApproveResponse{}, fmt.Errorf("approve-recovery: post host approve: %w", err)
	}
	defer func() { _ = httpResp.Body.Close() }()

	respBody, err := io.ReadAll(io.LimitReader(httpResp.Body, 1<<20))
	if err != nil {
		return models.CLIRecoveryApproveResponse{}, fmt.Errorf("approve-recovery: read response: %w", err)
	}
	if httpResp.StatusCode != http.StatusOK {
		return models.CLIRecoveryApproveResponse{}, httpclient.DecodeGatewayError(httpResp.StatusCode, respBody)
	}

	var resp models.CLIRecoveryApproveResponse
	if err := json.Unmarshal(respBody, &resp); err != nil {
		return models.CLIRecoveryApproveResponse{}, fmt.Errorf("approve-recovery: parse response: %w", err)
	}
	return resp, nil
}
