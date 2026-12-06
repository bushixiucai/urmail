package store

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/bushixiucai/urmail/internal/mail/nginx"
)

// ListEnabledPluginRoutes returns all routes declared by enabled, operator-approved
// plugins for dynamic Caddy reverse-proxy rendering.
func (q *Queries) ListEnabledPluginRoutes(ctx context.Context) ([]nginx.PluginRoute, error) {
	rows, err := q.db.Query(ctx, `
		SELECT id, manifest->'routes'
		FROM integration.plugins
		WHERE enabled = true AND approved_by_operator = true
		ORDER BY id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []nginx.PluginRoute
	for rows.Next() {
		var pluginID string
		var routesRaw []byte
		if err := rows.Scan(&pluginID, &routesRaw); err != nil {
			return nil, err
		}
		if len(routesRaw) == 0 || string(routesRaw) == "null" {
			continue
		}
		var declared []struct {
			PathPrefix string `json:"path_prefix"`
		}
		if err := json.Unmarshal(routesRaw, &declared); err != nil {
			continue
		}
		for _, r := range declared {
			prefix := strings.TrimSpace(r.PathPrefix)
			if prefix == "" || !strings.HasPrefix(prefix, "/") {
				continue
			}
			out = append(out, nginx.PluginRoute{
				PluginID:   pluginID,
				PathPrefix: prefix,
				Upstream:   "127.0.0.1:18082",
			})
		}
	}
	return out, rows.Err()
}
