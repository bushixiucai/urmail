package gateway

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/bushixiucai/urmail/internal/store"
)

// importAIBudgets completes the encrypted part of migration 0215. The migration
// pins the source application at upgrade time; a newly selected provider cannot
// alter an existing site policy. An explicit administrator policy wins a race.
func importAIBudgets(ctx context.Context, q *store.Queries, configs interface {
	GetPluginConfig(context.Context, string) (PluginSelfConfig, error)
}) error {
	rows, err := q.AIPendingBudgetImports(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		cfg, err := configs.GetPluginConfig(ctx, row.SourceApp)
		if err != nil {
			return fmt.Errorf("load previous budget: %w", err)
		}
		limits := struct {
			Calls  int64 `json:"daily_call_limit_per_mailbox"`
			Tokens int64 `json:"daily_token_limit_per_mailbox"`
		}{Calls: 200, Tokens: 500000}
		// Select only the two numeric ceiling fields from the existing secret
		// transport. The new tables never receive models, endpoints, or keys.
		numeric := map[string]any{}
		for _, name := range []string{"daily_call_limit_per_mailbox", "daily_token_limit_per_mailbox"} {
			if value, ok := cfg.Config[name]; ok {
				if value == nil {
					return fmt.Errorf("invalid previous limit %s", name)
				}
				numeric[name] = value
			}
		}
		raw, err := json.Marshal(numeric)
		if err != nil || json.Unmarshal(raw, &limits) != nil || limits.Calls < 0 || limits.Tokens < 0 || limits.Calls > 1<<53-1 || limits.Tokens > 1<<53-1 {
			return fmt.Errorf("invalid previous AI budget")
		}
		if err = q.AIImportLegacyBudget(ctx, store.AIImportLegacyBudgetParams{TenantID: row.TenantID, SourceApp: row.SourceApp, CallLimit: limits.Calls, TokenLimit: limits.Tokens}); err != nil {
			return err
		}
	}
	return nil
}
