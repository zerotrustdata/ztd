// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package authcmd

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// LinkKeyCmd returns the command that mints short-lived one-time Device Link Keys.
func LinkKeyCmd() *cobra.Command {
	return LinkKeyCmdWithConfig(shared.LoadConfig, DefaultAPIClientFactory, shared.NewFileSvc)
}

func linkKeyCmd() *cobra.Command {
	return LinkKeyCmd()
}

// LinkKeyCmdWithConfig builds the link-key command with injectable factories.
func LinkKeyCmdWithConfig(
	configLoader func(string) (*config.Config, error),
	clientFactory APIClientFactory,
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
) *cobra.Command {
	var (
		ttl               time.Duration
		count             int
		inferenceOnly     bool
		autoApprove       bool
		externalBindingID string
		jsonOutput        bool
		quiet             bool
	)

	cmd := &cobra.Command{
		Use:   "link-key",
		Short: "Mint a short-lived one-time Device Link Key for TLS-pinned enrollment",
		Long: `Mint one or more short-lived, one-time-use Device Link Keys on the Gateway.

Each Device Link Key embeds the Gateway Root CA SHA-256 fingerprint together with a
256-bit one-time secret. An unenrolled Operator, remote CLI, or application workload
presents --link-key over TLS 1.3 (:8443) to verify the Gateway's certificate chain
during the handshake and authorize enrollment request creation without fetching a
CA trust bundle beforehand.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if ttl < constants.DeviceLinkKeyMinTTL || ttl > constants.DeviceLinkKeyMaxTTL || ttl%time.Second != 0 {
				return fmt.Errorf("%w: must be whole seconds between %s and %s", constants.ErrDeviceLinkKeyTTLInvalid, constants.DeviceLinkKeyMinTTL, constants.DeviceLinkKeyMaxTTL)
			}
			if count < 1 || count > constants.PlatformEnrollmentMaxLiveOperatorRequests {
				return fmt.Errorf("%w: must be between 1 and %d", constants.ErrDeviceLinkKeyCountInvalid, constants.PlatformEnrollmentMaxLiveOperatorRequests)
			}

			cfg, err := configLoader("")
			if err != nil {
				return err
			}
			fileSvc, err := fileSvcFactory("", slog.Default())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
			}
			client, err := clientFactory(fileSvc, cfg)
			if err != nil {
				return err
			}

			createReq := models.DeviceLinkKeyCreateRequest{
				TTLSeconds: int(ttl / time.Second),
				Count:      count,
			}
			if inferenceOnly || autoApprove {
				createReq.AllowedComponentKind = models.PlatformComponentOperator
				createReq.AllowedCapabilities = constants.OperatorCapabilities{constants.OperatorCapabilityInference}
				createReq.AutoApprove = autoApprove
			}
			createReq.ExternalBindingID = externalBindingID

			respBytes, err := client.Post(constants.APIPaths.AuthDeviceLinkKeys, createReq)
			if err != nil {
				return err
			}

			var resp models.DeviceLinkKeyCreateResponse
			if err := json.Unmarshal(respBytes, &resp); err != nil {
				return fmt.Errorf("%w: %w", constants.ErrInvalidJSONResponse, err)
			}

			if jsonOutput {
				encoded, err := json.MarshalIndent(resp, "", "  ")
				if err != nil {
					return fmt.Errorf("%w: %w", constants.ErrInvalidJSONResponse, err)
				}
				cmd.Println(string(encoded))
				return nil
			}

			if quiet {
				for _, issued := range resp.Keys {
					cmd.Println(issued.LinkKey)
				}
				return nil
			}

			for i, issued := range resp.Keys {
				if len(resp.Keys) == 1 {
					cmd.Printf("Device Link Key: %s\n", issued.LinkKey)
				} else {
					cmd.Printf("Device Link Key [%d]: %s\n", i+1, issued.LinkKey)
				}
				cmd.Printf("Key ID:          %s\n", issued.KeyID)
				cmd.Printf("Expires At:      %s (TTL %ds, single use)\n", issued.ExpiresAt.Format(time.RFC3339), resp.TTLSeconds)
			}
			if len(resp.Keys) == 1 {
				cmd.Printf("\nEnroll an Operator over TLS 1.3 without a prior CA bundle pull:\n")
				cmd.Printf("  %s operator start -e <gateway-host> --%s %s\n", constants.LocalBinaryName, constants.Flag.LinkKey, resp.Keys[0].LinkKey)
			}
			return nil
		},
	}

	cmd.Flags().DurationVar(&ttl, "ttl", constants.DeviceLinkKeyDefaultTTL, "Key validity duration (1s to 5m)")
	cmd.Flags().IntVar(&count, "count", 1, "Number of one-time Device Link Keys to mint")
	cmd.Flags().BoolVar(&inferenceOnly, "inference-only", false, "Pin key scope strictly to inference-only Operator enrollment")
	cmd.Flags().BoolVar(&autoApprove, "auto-approve", false, "Auto-admit inference-only Operator enrollment through L1-L5 under non-notary postures (implies --inference-only)")
	cmd.Flags().StringVar(&externalBindingID, "external-binding-id", "", "Optional opaque correlation ID stamped onto the enrolled Operator")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Output minted key metadata as JSON")
	cmd.Flags().BoolVarP(&quiet, "quiet", "q", false, "Print only raw Device Link Key string(s), one per line")
	return cmd
}
