package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/store"
)

// recoveryModeState represents the singleton row in ops.recovery_mode_state.
type recoveryModeState struct {
	Enabled   bool       `json:"enabled"`
	Reason    string     `json:"reason,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

type safeModeStore interface {
	GetState(ctx context.Context) (recoveryModeState, error)
	SetState(ctx context.Context, enabled bool, reason string) (recoveryModeState, error)
}

type pgSafeModeStore struct {
	pool *db.Pool
}

func (s *pgSafeModeStore) GetState(ctx context.Context) (recoveryModeState, error) {
	pctx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	var state recoveryModeState
	var updatedAt time.Time
	err := s.pool.QueryRow(pctx,
		`SELECT active, COALESCE(reason, ''), updated_at
		   FROM ops.recovery_mode_state
		  WHERE id = 1`,
	).Scan(&state.Enabled, &state.Reason, &updatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return recoveryModeState{Enabled: false}, nil
	}
	if err != nil {
		return recoveryModeState{}, err
	}
	state.UpdatedAt = &updatedAt
	return state, nil
}

func (s *pgSafeModeStore) SetState(ctx context.Context, enabled bool, reason string) (recoveryModeState, error) {
	pctx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	tx, err := s.pool.Begin(pctx)
	if err != nil {
		return recoveryModeState{}, err
	}
	defer func() { _ = tx.Rollback(pctx) }()

	var state recoveryModeState
	var updatedAt time.Time
	err = tx.QueryRow(pctx,
		`INSERT INTO ops.recovery_mode_state (id, active, reason, activated_by, activated_at, updated_at)
		 VALUES (1, $1, $2, CASE WHEN $1 THEN 'urmailctl' ELSE '' END, CASE WHEN $1 THEN NOW() ELSE NULL END, NOW())
		 ON CONFLICT (id) DO UPDATE
		    SET active = EXCLUDED.active,
		        reason = EXCLUDED.reason,
		        activated_by = CASE WHEN EXCLUDED.active THEN 'urmailctl' ELSE '' END,
		        activated_at = CASE WHEN EXCLUDED.active THEN NOW() ELSE NULL END,
		        updated_at = NOW()
		 RETURNING active, COALESCE(reason, ''), updated_at`,
		enabled, reason,
	).Scan(&state.Enabled, &state.Reason, &updatedAt)
	if err != nil {
		return recoveryModeState{}, err
	}
	state.UpdatedAt = &updatedAt

	action := "ops.safe_mode_disabled"
	if enabled {
		action = "ops.safe_mode_enabled"
	}
	detail, _ := json.Marshal(map[string]any{
		"actor_type": "root_operator",
		"source":     "urmailctl",
		"enabled":    enabled,
		"reason":     reason,
	})
	// db.Queries wraps tx with the PostgreSQL compatibility layer that converts
	// timestamptz columns to the int64 microseconds sqlc generated; store.New(tx)
	// would fail scanning audit_log.created_at.
	q := db.Queries(tx)
	if _, err := q.CreateAuditLog(pctx, store.CreateAuditLogParams{
		Action:     action,
		TargetType: pgtype.Text{String: "recovery_mode_state", Valid: true},
		TargetID:   pgtype.Text{String: "1", Valid: true},
		Detail:     detail,
	}); err != nil {
		return recoveryModeState{}, err
	}

	if err := tx.Commit(pctx); err != nil {
		return recoveryModeState{}, err
	}
	return state, nil
}

func runSafeMode(ctx context.Context, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	pool, err := db.OpenPlatform(ctx, cfg.DatabaseURLPlatform)
	if err != nil {
		return err
	}
	defer pool.Close()

	return runSafeModeWithStore(ctx, &pgSafeModeStore{pool: pool}, args, os.Stdout)
}

func runSafeModeWithStore(ctx context.Context, st safeModeStore, args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("safe-mode requires a subcommand: enable, disable, or status")
	}

	switch args[0] {
	case "enable":
		fs := flag.NewFlagSet("safe-mode enable", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		reason := fs.String("reason", "", "reason for enabling recovery safe-mode")
		jsonOut := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		trimmedReason := strings.TrimSpace(*reason)
		if trimmedReason == "" {
			return fmt.Errorf("safe-mode enable requires --reason")
		}
		state, err := st.SetState(ctx, true, trimmedReason)
		if err != nil {
			return err
		}
		return printSafeModeState(out, state, *jsonOut)

	case "disable":
		fs := flag.NewFlagSet("safe-mode disable", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		reason := fs.String("reason", "", "optional reason for disabling recovery safe-mode")
		jsonOut := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		state, err := st.SetState(ctx, false, strings.TrimSpace(*reason))
		if err != nil {
			return err
		}
		return printSafeModeState(out, state, *jsonOut)

	case "status":
		fs := flag.NewFlagSet("safe-mode status", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		jsonOut := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		state, err := st.GetState(ctx)
		if err != nil {
			return err
		}
		return printSafeModeState(out, state, *jsonOut)

	default:
		return fmt.Errorf("unknown safe-mode subcommand %q (expected enable, disable, or status)", args[0])
	}
}

func printSafeModeState(out io.Writer, state recoveryModeState, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(state)
	}
	status := "disabled"
	if state.Enabled {
		status = "enabled"
	}
	if state.Reason != "" {
		_, err := fmt.Fprintf(out, "safe-mode: %s (reason: %s)\n", status, state.Reason)
		return err
	}
	_, err := fmt.Fprintf(out, "safe-mode: %s\n", status)
	return err
}
