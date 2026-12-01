// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package audit

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/api"
	authcmd "github.com/zerotrustdata/ztd/internal/cli/cmd/auth"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/cli/operator"
	"github.com/zerotrustdata/ztd/internal/cli/output"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

func Cmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "audit",
		Aliases: []string{"audits"},
		Short:   "Run audit reports for compliance",
		Long:    `Audit commands for compliance evidence, signed receipts, and event logs.`,
	}

	cmd.AddCommand(
		auditEventReceiptsCmd(),
		auditExportCmd(),
		auditReportCmd(),
		auditEventsCmd(),
		auditVotesCmd(),
		auditSummaryCmd(),
		auditVerifyCmd(),
	)

	return cmd
}

func auditEventReceiptsCmd() *cobra.Command {
	return auditEventReceiptsCmdWithConfig(shared.LoadConfig, authcmd.DefaultAPIClientFactory, shared.NewFileSvc)
}

func auditEventReceiptsCmdWithConfig(configLoader func(string) (*config.Config, error), clientFactory authcmd.APIClientFactory, fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error)) *cobra.Command {
	var operatorSessionID string
	var actingAppID string
	var txID string

	cmd := &cobra.Command{
		Use:   "event-receipts",
		Short: "List signed event receipts from the running Gateway",
		Long: `List signed event receipts from the running Gateway over mTLS. Use
--session to filter by operator session ID or --app to select an acting app, --tx-id to look up a specific
transaction (returns the canonical EventReceipt as JSON), and --json to output
list results as raw JSON instead of a table. Without either identity selector, includes
Gateway-local app records that have no Operator session.`,
		RunE: func(cmd *cobra.Command, args []string) error {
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
				return fmt.Errorf("audit: create API client: %w", err)
			}

			query := url.Values{}
			if txID != "" {
				query.Set("tx_id", txID)
			}
			path := auditQueryPath(constants.APIPaths.AuditEventReceipts, models.EventsScope{OperatorSessionID: operatorSessionID, ActingAppID: actingAppID}, query)

			resp, err := client.Get(path)
			if err != nil {
				return fmt.Errorf("audit: fetch receipts: %w", err)
			}

			if output.JSONEnabled(cmd) || txID != "" {
				return output.WriteRawJSON(cmd.OutOrStdout(), resp)
			}

			var receiptsResp models.AuditEventReceiptsResponse
			if err := json.Unmarshal(resp, &receiptsResp); err != nil {
				return fmt.Errorf("%w: %w", constants.ErrInvalidJSONResponse, err)
			}

			if len(receiptsResp.EventReceipts) == 0 {
				cmd.Println("No event receipts found")
				return nil
			}

			// Display table output
			sessionDisplay := operatorSessionID
			if sessionDisplay == "" {
				sessionDisplay = "(all)"
				if actingAppID != "" {
					sessionDisplay = "app=" + actingAppID
				}
			}
			cmd.Printf("Signed event receipts — scope: %s\n", sessionDisplay)
			cmd.Println(strings.Repeat("=", 110))
			cmd.Printf("%-16s %-16s %-40s %-8s %s\n", "TX HASH", "ACTION TYPE", "RESOURCE", "STATUS", "AT")
			cmd.Println(strings.Repeat("-", 110))

			l2Valid := 0
			l3Valid := 0
			for _, r := range receiptsResp.EventReceipts {
				txHash := r.TransactionHash
				if len(txHash) > 12 {
					txHash = txHash[:12] + "…"
				}
				resource := r.TargetResource
				if len(resource) > 38 {
					resource = resource[:38] + "…"
				}
				cmd.Printf("%-16s %-16s %-40s %-8s %s\n",
					txHash,
					string(r.ActionType),
					resource,
					r.Status.String(),
					r.ExecutedAt.Format(time.RFC3339))
				if r.L2Valid {
					l2Valid++
				}
				if r.L3Valid {
					l3Valid++
				}
			}

			cmd.Println(strings.Repeat("-", 110))
			cmd.Printf("%d event receipts  |  L2 valid: %d  |  L3 valid: %d\n",
				len(receiptsResp.EventReceipts), l2Valid, l3Valid)

			return nil
		},
	}

	cmd.Flags().StringVar(&actingAppID, "app", "", "Filter by acting app identity (exact envelope acting_app_id)")
	cmd.Flags().StringVar(&operatorSessionID, "session", "", "Filter by operator session ID (shows all if omitted)")
	cmd.Flags().StringVar(&txID, "tx-id", "", "Get a single receipt by transaction ID")

	cmd.MarkFlagsMutuallyExclusive("tx-id", "session", "app")
	return cmd
}

func auditExportCmd() *cobra.Command {
	return auditExportCmdWithConfig(shared.LoadConfig, authcmd.DefaultAPIClientFactory, shared.NewFileSvc)
}

func auditExportCmdWithConfig(configLoader func(string) (*config.Config, error), clientFactory authcmd.APIClientFactory, fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error)) *cobra.Command {
	var operatorSessionID string
	var actingAppID string
	var outPath string

	cmd := &cobra.Command{
		Use:   "export",
		Short: "Export the full event receipts bundle for archival",
		Long: `Export the full signed event receipts bundle from the running Gateway over mTLS.
Use --session to filter by operator session ID or --app to filter by acting app identity and --out to specify the output
file path (defaults to stdout).`,
		RunE: func(cmd *cobra.Command, args []string) error {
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
				return fmt.Errorf("audit: create API client: %w", err)
			}

			query := url.Values{}
			path := auditQueryPath(constants.APIPaths.AuditEventReceiptsExport, models.EventsScope{OperatorSessionID: operatorSessionID, ActingAppID: actingAppID}, query)

			resp, err := client.Get(path)
			if err != nil {
				return fmt.Errorf("audit: fetch export: %w", err)
			}

			// Write to file
			if err := os.MkdirAll(filepath.Dir(outPath), constants.PermDirPrivate); err != nil {
				return fmt.Errorf("%w: %w", constants.ErrDirCreateFailed, err)
			}
			if err := os.WriteFile(outPath, resp, constants.PermFilePrivate); err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileWriteFailed, err)
			}

			cmd.Printf("Receipts export written to: %s (%d bytes)\n", outPath, len(resp))
			return nil
		},
	}

	cmd.Flags().StringVar(&actingAppID, "app", "", "Filter by acting app identity (exact envelope acting_app_id)")
	cmd.Flags().StringVar(&operatorSessionID, "session", "", "Operator session ID")
	cmd.Flags().StringVar(&outPath, "out", constants.ReceiptsExportFilename, "Output file path")

	cmd.MarkFlagsMutuallyExclusive("session", "app")
	return cmd
}

func auditReportCmd() *cobra.Command {
	return auditReportCmdWithConfig(shared.LoadConfig, authcmd.DefaultAPIClientFactory, shared.NewFileSvc)
}

func auditReportCmdWithConfig(configLoader func(string) (*config.Config, error), clientFactory authcmd.APIClientFactory, fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error)) *cobra.Command {
	var operatorSessionID string
	var actingAppID string
	var outDir string

	cmd := &cobra.Command{
		Use:   "report",
		Short: "Generate a compliance report (JSON + Markdown)",
		Long: `Generate a compliance report from the running Gateway's audit data over mTLS.
Use --session to filter by operator session ID or --app to filter by acting app identity and --out to specify the output
directory for the report file.`,
		RunE: func(cmd *cobra.Command, args []string) error {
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
				return fmt.Errorf("audit: create API client: %w", err)
			}

			query := url.Values{}
			path := auditQueryPath(constants.APIPaths.AuditReport, models.EventsScope{OperatorSessionID: operatorSessionID, ActingAppID: actingAppID}, query)

			resp, err := client.Get(path)
			if err != nil {
				return fmt.Errorf("audit: fetch report: %w", err)
			}

			var reportResp models.AuditReportResponse
			if err := json.Unmarshal(resp, &reportResp); err != nil {
				return fmt.Errorf("%w: %w", constants.ErrInvalidJSONResponse, err)
			}

			// Write report to file
			if err := os.MkdirAll(outDir, constants.PermDirPrivate); err != nil {
				return fmt.Errorf("%w: %w", constants.ErrDirCreateFailed, err)
			}

			jsonPath := filepath.Join(outDir, constants.ComplianceReportFilename)
			if err := os.WriteFile(jsonPath, resp, constants.PermFilePrivate); err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileWriteFailed, err)
			}

			cmd.Println("Compliance report written:")
			cmd.Printf("  JSON:     %s\n", jsonPath)
			cmd.Printf("  Events:   %d\n", reportResp.Report.EventsCount)
			cmd.Printf("  Event receipts: %d\n", reportResp.Report.EventReceiptsCount)
			cmd.Printf("  Total:    %d records\n", reportResp.Report.TotalRecords)

			return nil
		},
	}

	cmd.Flags().StringVar(&actingAppID, "app", "", "Filter by acting app identity (exact envelope acting_app_id)")
	cmd.Flags().StringVar(&operatorSessionID, "session", "", "Operator session ID")
	cmd.Flags().StringVar(&outDir, "out", constants.ReportsDirname, "Output directory")

	cmd.MarkFlagsMutuallyExclusive("session", "app")
	return cmd
}

func auditEventsCmd() *cobra.Command {
	return auditEventsCmdWithConfig(shared.LoadConfig, authcmd.DefaultAPIClientFactory, shared.NewFileSvc)
}

func auditEventsCmdWithConfig(configLoader func(string) (*config.Config, error), clientFactory authcmd.APIClientFactory, fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error)) *cobra.Command {
	var operatorSessionID string
	var actingAppID string
	var limit int

	cmd := &cobra.Command{
		Use:   "events",
		Short: "Query raw audit events from the Gateway local-first events store",
		Long: `Query raw audit events from the running Gateway over mTLS. Use --session to
filter by operator session ID or --app to select an acting app, --limit to control
the number of results, and
--json to output raw JSON instead of a table. Without either identity selector, includes
Gateway-local app records that have no Operator session.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := configLoader("")
			if err != nil {
				return err
			}

			// Validate limit before network calls
			if limit < 1 || limit > 10000 {
				return fmt.Errorf("%w: limit must be between 1 and 10000", constants.ErrValidationFailed)
			}

			fileSvc, err := fileSvcFactory("", slog.Default())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
			}

			client, err := clientFactory(fileSvc, cfg)
			if err != nil {
				return fmt.Errorf("audit: create API client: %w", err)
			}

			query := url.Values{}
			query.Set("limit", fmt.Sprint(limit))
			path := auditQueryPath(constants.APIPaths.AuditEvents, models.EventsScope{OperatorSessionID: operatorSessionID, ActingAppID: actingAppID}, query)

			resp, err := client.Get(path)
			if err != nil {
				return fmt.Errorf("audit: fetch events: %w", err)
			}

			if output.JSONEnabled(cmd) {
				return output.WriteRawJSON(cmd.OutOrStdout(), resp)
			}

			var eventsResp models.AuditEventsResponse
			if err := json.Unmarshal(resp, &eventsResp); err != nil {
				return fmt.Errorf("%w: %w", constants.ErrInvalidJSONResponse, err)
			}

			if len(eventsResp.Events) == 0 {
				cmd.Println("No audit events found")
				return nil
			}

			sessionDisplay := operatorSessionID
			if sessionDisplay == "" {
				sessionDisplay = "(all)"
				if actingAppID != "" {
					sessionDisplay = "app=" + actingAppID
				}
			}
			cmd.Printf("Audit events for scope %s:\n", sessionDisplay)
			cmd.Println(strings.Repeat("=", 110))
			cmd.Printf("%-8s %-20s %-30s %-10s %s\n", "ID", "TIMESTAMP", "TYPE", "EXIT CODE", "COMMAND")
			cmd.Println(strings.Repeat("-", 110))

			for _, e := range eventsResp.Events {
				timestamp := e.Timestamp
				if len(timestamp) > 19 {
					timestamp = timestamp[:19]
				}
				eventType := e.Type
				if len(eventType) > 28 {
					eventType = eventType[:28] + "…"
				}
				command := e.CommandRaw
				if len(command) > 35 {
					command = command[:35] + "…"
				}
				exitCode := "-"
				if e.CommandExitCode != constants.ExitCodeNone {
					exitCode = fmt.Sprintf("%d", e.CommandExitCode)
				}
				cmd.Printf("%-8d %-20s %-30s %-10s %s\n", e.ID, timestamp, eventType, exitCode, command)
			}

			cmd.Println(strings.Repeat("-", 110))
			cmd.Printf("Total: %d events\n", eventsResp.Count)

			return nil
		},
	}

	cmd.Flags().StringVar(&actingAppID, "app", "", "Filter by acting app identity (exact envelope acting_app_id)")
	cmd.Flags().StringVar(&operatorSessionID, "session", "", "Filter by operator session ID (shows all if omitted)")
	cmd.Flags().IntVar(&limit, "limit", 100, "Max rows")

	cmd.MarkFlagsMutuallyExclusive("session", "app")
	return cmd
}

func auditVotesCmd() *cobra.Command {
	return auditVotesCmdWithConfig(shared.LoadConfig, authcmd.DefaultAPIClientFactory, shared.NewFileSvc)
}

func auditVotesCmdWithConfig(configLoader func(string) (*config.Config, error), clientFactory authcmd.APIClientFactory, fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error)) *cobra.Command {
	var txID string

	cmd := &cobra.Command{
		Use:   "votes",
		Short: "Show each L2 consensus member's vote on a transaction",
		Long: `Show every recorded L2 consensus member vote on one governed transaction from the
running Gateway over mTLS: the member, its outcome (approve, deny, or no_vote), its
own stated reason, and why an answer was read as deny or no vote was cast. --tx is
the transaction ID that 'ztd operator run' and receipts report. --json outputs the
raw response.`,
		RunE: func(cmd *cobra.Command, args []string) error {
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
				return fmt.Errorf("audit: create API client: %w", err)
			}

			if output.JSONEnabled(cmd) {
				resp, err := client.Get(operator.ConsensusVotesPath(txID))
				if err != nil {
					return fmt.Errorf("audit: fetch consensus votes: %w", err)
				}
				return output.WriteRawJSON(cmd.OutOrStdout(), resp)
			}
			resp, err := operator.FetchConsensusVotes(client, txID)
			if err != nil {
				return fmt.Errorf("audit: %w", err)
			}
			operator.WriteConsensusVotes(cmd.OutOrStdout(), "", resp.TransactionID, resp.Votes)
			return nil
		},
	}

	cmd.Flags().StringVar(&txID, "tx", "", "Governed transaction ID")
	_ = cmd.MarkFlagRequired("tx")
	return cmd
}

func auditSummaryCmd() *cobra.Command {
	return auditSummaryCmdWithConfig(shared.LoadConfig, authcmd.DefaultAPIClientFactory, shared.NewFileSvc)
}

func auditSummaryCmdWithConfig(configLoader func(string) (*config.Config, error), clientFactory authcmd.APIClientFactory, fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error)) *cobra.Command {
	var operatorSessionID string
	var actingAppID string

	cmd := &cobra.Command{
		Use:   "summary",
		Short: "Aggregate audit events and receipts by type",
		Long: `Show an aggregated summary of audit events grouped by type from the running
Gateway over mTLS. Use --session to filter by operator session ID or --app to filter by acting app identity.`,
		RunE: func(cmd *cobra.Command, args []string) error {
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
				return fmt.Errorf("audit: create API client: %w", err)
			}

			query := url.Values{}
			path := auditQueryPath(constants.APIPaths.AuditSummary, models.EventsScope{OperatorSessionID: operatorSessionID, ActingAppID: actingAppID}, query)

			resp, err := client.Get(path)
			if err != nil {
				return fmt.Errorf("audit: fetch summary: %w", err)
			}

			var summaryResp models.AuditSummaryResponse
			if err := json.Unmarshal(resp, &summaryResp); err != nil {
				return fmt.Errorf("%w: %w", constants.ErrInvalidJSONResponse, err)
			}

			if summaryResp.TotalRecords == 0 {
				cmd.Println("No audit records found")
				return nil
			}

			cmd.Println("Audit Summary")
			cmd.Println(strings.Repeat("=", 110))

			if summaryResp.EventsTotal > 0 {
				cmd.Printf("\nEvents (%d total):\n", summaryResp.EventsTotal)
				for eventType, count := range summaryResp.EventsSummary {
					cmd.Printf("  %-50s %d\n", eventType, count)
				}
			}

			if summaryResp.EventReceiptsTotal > 0 {
				cmd.Printf("\nEvent receipts (%d total):\n", summaryResp.EventReceiptsTotal)
				for keyStr, count := range summaryResp.EventReceiptsSummary {
					cmd.Printf("  %-40s %d\n", keyStr, count)
				}
			}

			cmd.Printf("\nTotal records: %d\n", summaryResp.TotalRecords)

			return nil
		},
	}

	cmd.Flags().StringVar(&actingAppID, "app", "", "Filter by acting app identity (exact envelope acting_app_id)")
	cmd.Flags().StringVar(&operatorSessionID, "session", "", "Filter by Operator session ID")

	cmd.MarkFlagsMutuallyExclusive("session", "app")
	return cmd
}

func auditVerifyCmd() *cobra.Command {
	return auditVerifyCmdWithConfig(shared.LoadConfig, auditVerifyAPIClientFactory, shared.NewFileSvc)
}

// auditVerifyAPIClientFactory admits a verification of the whole chain since
// the latest checkpoint, which outlasts the default CLI request timeout.
func auditVerifyAPIClientFactory(fileSvc fs.RuntimeFileService, cfg *config.Config) (authcmd.APIClient, error) {
	return api.NewClientWithTimeout(fileSvc, cfg, constants.AuditChainVerifyTimeout)
}

func auditVerifyCmdWithConfig(configLoader func(string) (*config.Config, error), clientFactory authcmd.APIClientFactory, fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error)) *cobra.Command {
	var fromSeq int64

	cmd := &cobra.Command{
		Use:   "verify",
		Short: "Verify the Gateway audit event hash chain",
		Long: `Walk the Gateway audit event hash chain and report the head sequence/hash.
Use --from-seq to verify from a specific sequence number (defaults to the latest checkpoint).`,
		RunE: func(cmd *cobra.Command, args []string) error {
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
				return fmt.Errorf("audit: create API client: %w", err)
			}

			path := constants.APIPaths.AuditVerify
			if fromSeq > 0 {
				path += fmt.Sprintf("?from_seq=%d", fromSeq)
			}

			resp, err := client.Get(path)
			if err != nil {
				return fmt.Errorf("audit: verify chain: %w", err)
			}

			if output.JSONEnabled(cmd) {
				return output.WriteRawJSON(cmd.OutOrStdout(), resp)
			}

			var verifyResp models.AuditVerifyResponse
			if err := json.Unmarshal(resp, &verifyResp); err != nil {
				return fmt.Errorf("%w: %w", constants.ErrInvalidJSONResponse, err)
			}

			if verifyResp.OK {
				cmd.Printf("Audit chain OK (verified from seq %d)\n", verifyResp.VerifiedFromSeq)
				cmd.Printf("Head: seq=%d hash=%s\n", verifyResp.HeadSeq, verifyResp.HeadHash)
				return nil
			}

			return fmt.Errorf("audit chain verification failed from seq %d: %s", verifyResp.VerifiedFromSeq, verifyResp.Error)
		},
	}

	cmd.Flags().Int64Var(&fromSeq, "from-seq", 0, "Verify from this sequence number (0 = latest checkpoint)")

	return cmd
}

// auditQueryPath encodes explicit selectors without deriving query scope from credentials.
func auditQueryPath(path string, scope models.EventsScope, query url.Values) string {
	if scope.OperatorSessionID != "" {
		query.Set("operator_session_id", scope.OperatorSessionID)
	}
	if scope.ActingAppID != "" {
		query.Set("acting_app_id", scope.ActingAppID)
	}
	if len(query) == 0 {
		return path
	}
	return path + "?" + query.Encode()
}
