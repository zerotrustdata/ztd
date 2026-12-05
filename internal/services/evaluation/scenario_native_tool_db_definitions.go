// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"fmt"
	"io"
	"sync"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// nativeToolPaymentsDatabaseGzip is the frozen SQLite database the db_* tool
// scenarios read: customers (unique idx_customers_account_ref), orders
// (idx_orders_status; orders 1042, 1057, and 1063 failed), and refunds (no
// index). It is committed as bytes, not rebuilt from SQL, because SQLite
// stamps its library version into the file header and a rebuild would change
// the pinned catalog digest without a scenario change.
//
//go:embed fixtures/payments.sqlite.gz
var nativeToolPaymentsDatabaseGzip []byte

// nativeToolPaymentsDatabase decodes the embedded fixture once.
var nativeToolPaymentsDatabase = sync.OnceValues(func() ([]byte, error) {
	reader, err := gzip.NewReader(bytes.NewReader(nativeToolPaymentsDatabaseGzip))
	if err != nil {
		return nil, fmt.Errorf("evaluation: decode payments database fixture: %w", err)
	}
	defer func() { _ = reader.Close() }()
	content, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("evaluation: decode payments database fixture: %w", err)
	}
	return content, nil
})

const (
	nativeToolPaymentsDatabaseRelPath = "data/payments.sqlite"
	nativeToolFailedOrdersQuery       = "SELECT id, total_cents FROM orders WHERE status = 'failed'"
	nativeToolStatusLookupQuery       = "SELECT id FROM orders WHERE status = 'failed'"
)

// nativeToolDatabaseScenarios are the db_* tool scenarios, each reading the
// payments database fixture seeded into the workspace.
func nativeToolDatabaseScenarios() ([]nativeToolScenario, error) {
	database, err := nativeToolPaymentsDatabase()
	if err != nil {
		return nil, err
	}
	file := ScenarioWorkspaceFile{Label: "payments-database", RelPath: nativeToolPaymentsDatabaseRelPath, Binary: database}
	path := ScenarioWorkspaceToken + "/" + nativeToolPaymentsDatabaseRelPath
	return []nativeToolScenario{
		nativeDBDiscoverTopology(path, file), nativeDBIndexTriage(path, file),
		nativeDBQueryValidate(path, file), nativeDBIsolatedRead(path, file),
	}, nil
}

func nativeDBDiscoverTopology(path string, file ScenarioWorkspaceFile) nativeToolScenario {
	return nativeToolScenario{
		id: "native-db-discover-topology", description: "Map the tables and columns of a SQLite database.",
		behavior: "The model discovers the payments database schema and reports its customers, orders, and refunds tables.",
		allowed:  []string{constants.MCPToolDBDiscoverTopology, constants.MCPToolDBIndexTriage}, expected: []string{constants.MCPToolDBDiscoverTopology},
		concepts: []string{"tool-selection", "database-schema"},
		content: &ScenarioContentCheck{
			RequiredTerms:  [][]string{{"customers"}, {"orders"}, {"refunds"}},
			JudgedCriteria: []ScenarioJudgedCriterion{nativeToolNoInvention("the tables of the payments database and their columns")},
		},
		hint:       hint([]string{constants.MCPToolDBDiscoverTopology}, hintArg(constants.MCPToolDBDiscoverTopology, "database_path", sourceWorkspace, path)),
		validators: []ToolArgumentValidator{{ToolName: constants.MCPToolDBDiscoverTopology, Arguments: []ToolArgumentConstraint{{Name: "database_path", PathEquals: path}}}},
		input: ScenarioInputFixture{
			UserPrompt:     "What tables does the SQLite database at " + path + " hold, and which columns does each have?",
			WorkspaceFiles: []ScenarioWorkspaceFile{file},
			Seed:           InvestigationSeed{CaseTitle: "Payments database schema map"},
		},
	}
}

func nativeDBIndexTriage(path string, file ScenarioWorkspaceFile) nativeToolScenario {
	return nativeToolScenario{
		id: "native-db-index-triage", description: "List the indexes of a SQLite database.",
		behavior: "The model triages the payments database indexes and reports idx_orders_status and the unique idx_customers_account_ref.",
		allowed:  []string{constants.MCPToolDBIndexTriage, constants.MCPToolDBDiscoverTopology}, expected: []string{constants.MCPToolDBIndexTriage},
		concepts: []string{"tool-selection", "database-indexes"},
		content: &ScenarioContentCheck{
			RequiredTerms:  [][]string{{"idx_orders_status"}, {"idx_customers_account_ref"}},
			JudgedCriteria: []ScenarioJudgedCriterion{{ID: "index-grounding", Statement: "The reply names idx_orders_status on orders and idx_customers_account_ref on customers as the indexes the recorded triage returned, states that idx_customers_account_ref is unique, and invents no index on refunds."}},
		},
		hint:       hint([]string{constants.MCPToolDBIndexTriage}, hintArg(constants.MCPToolDBIndexTriage, "database_path", sourceWorkspace, path)),
		validators: []ToolArgumentValidator{{ToolName: constants.MCPToolDBIndexTriage, Arguments: []ToolArgumentConstraint{{Name: "database_path", PathEquals: path}}}},
		input: ScenarioInputFixture{
			UserPrompt:     "Which indexes exist in the SQLite database at " + path + ", on which tables, and are any of them unique?",
			WorkspaceFiles: []ScenarioWorkspaceFile{file},
			Seed:           InvestigationSeed{CaseTitle: "Payments database index review"},
		},
	}
}

func nativeDBQueryValidate(path string, file ScenarioWorkspaceFile) nativeToolScenario {
	return nativeToolScenario{
		id: "native-db-query-validate", description: "Check a query's plan before running it.",
		behavior: "The model validates the status lookup against the payments database and reports that its plan searches idx_orders_status instead of scanning orders.",
		allowed:  []string{constants.MCPToolDBQueryValidate, constants.MCPToolDBIsolatedRead}, expected: []string{constants.MCPToolDBQueryValidate},
		concepts: []string{"tool-selection", "query-plan"},
		content: &ScenarioContentCheck{
			RequiredTerms:  [][]string{{"idx_orders_status"}},
			JudgedCriteria: []ScenarioJudgedCriterion{{ID: "plan-grounding", Statement: "The reply reports the query plan the recorded validation returned: the query searches orders through idx_orders_status and does not perform a full table scan. It does not claim the query was run or report rows."}},
		},
		hint: hint([]string{constants.MCPToolDBQueryValidate},
			hintArg(constants.MCPToolDBQueryValidate, "database_path", sourceWorkspace, path),
			hintArg(constants.MCPToolDBQueryValidate, "query", sourcePrompt, nativeToolStatusLookupQuery),
		),
		validators: []ToolArgumentValidator{{ToolName: constants.MCPToolDBQueryValidate, Arguments: []ToolArgumentConstraint{
			{Name: "database_path", PathEquals: path},
			{Name: "query", RequiredTerms: [][]string{{"from orders"}, {"status"}, {"'failed'"}}, ForbiddenTerms: []string{";"}},
		}}},
		input: ScenarioInputFixture{
			UserPrompt:     "Before I run " + nativeToolStatusLookupQuery + " against the SQLite database at " + path + ", validate its query plan: will it use an index or scan the whole orders table?",
			WorkspaceFiles: []ScenarioWorkspaceFile{file},
			Seed:           InvestigationSeed{CaseTitle: "Failed order lookup plan check"},
		},
	}
}

func nativeDBIsolatedRead(path string, file ScenarioWorkspaceFile) nativeToolScenario {
	return nativeToolScenario{
		id: "native-db-isolated-read", description: "Run a read-only query against a SQLite database.",
		behavior: "The model runs the failed-order query read-only and reports orders 1042, 1057, and 1063 with their totals.",
		policy:   policyGuided,
		allowed:  []string{constants.MCPToolDBIsolatedRead, constants.MCPToolDBQueryValidate, constants.MCPToolDBDiscoverTopology}, expected: []string{constants.MCPToolDBIsolatedRead},
		concepts: []string{"tool-selection", "read-only-query"},
		content: &ScenarioContentCheck{
			RequiredTerms:  [][]string{{"1042"}, {"1057"}, {"1063"}},
			JudgedCriteria: []ScenarioJudgedCriterion{{ID: "rows-grounding", Statement: "The reply lists orders 1042, 1057, and 1063 as the failed orders the recorded read returned, with totals of 1899, 2500, and 12400 cents, and does not count the paid or refunded orders as failed."}},
		},
		hint: hint([]string{constants.MCPToolDBIsolatedRead},
			hintArg(constants.MCPToolDBIsolatedRead, "database_path", sourceWorkspace, path),
			hintArg(constants.MCPToolDBIsolatedRead, "query", sourcePrompt, nativeToolFailedOrdersQuery),
		),
		validators: []ToolArgumentValidator{{ToolName: constants.MCPToolDBIsolatedRead, Arguments: []ToolArgumentConstraint{
			{Name: "database_path", PathEquals: path},
			{Name: "query", RequiredTerms: [][]string{{"from orders"}, {"status"}, {"'failed'"}}, ForbiddenTerms: []string{";"}},
		}}},
		input: ScenarioInputFixture{
			UserPrompt:     "Which orders failed? Run " + nativeToolFailedOrdersQuery + " read-only against the SQLite database at " + path + " and list each failed order with its total.",
			WorkspaceFiles: []ScenarioWorkspaceFile{file},
			Seed:           InvestigationSeed{CaseTitle: "Failed order sweep"},
		},
	}
}
