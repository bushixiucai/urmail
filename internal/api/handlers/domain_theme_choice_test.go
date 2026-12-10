package handlers

import (
	"context"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/services/integration/theme"
	"github.com/bushixiucai/urmail/internal/testdb"
)

func TestDomainThemeChoiceMigrationPG(t *testing.T) {
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, 217)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err = pool.Exec(ctx, `UPDATE integration.appearance_settings SET user_choice_enabled=true,user_choice_theme_ids=ARRAY['frost'] WHERE scope='platform';
	INSERT INTO integration.appearance_settings(scope,domain_id,user_choice_enabled,user_choice_theme_ids)
	VALUES ('domain',101,false,'{}'),('domain',102,false,ARRAY['frost']);
	INSERT INTO integration.themes(id,publisher) VALUES ('frost','fixture');
	INSERT INTO integration.theme_options(scope,domain_id,theme_id,options,options_draft)
	VALUES ('domain',101,'frost','{"extension_layout":"old","custom":{"extension_layout":"owned"}}','{"extension_layout":null}')`); err != nil {
		t.Fatal(err)
	}
	testdb.MigrateTo(t, dsn, 218)
	var clean bool
	if err = pool.QueryRow(ctx, `SELECT NOT (options ? 'extension_layout' OR options_draft ? 'extension_layout')
	AND options #>> '{custom,extension_layout}'='owned' FROM integration.theme_options WHERE domain_id=101`).Scan(&clean); err != nil || !clean {
		t.Fatalf("extension layout migration: %v", err)
	}
	store := theme.NewPGStore(pool)
	check := func(domain int64, enabled bool, list []string) {
		t.Helper()
		_, got, ids := resolveAppearanceConfig(ctx, store, domain)
		if got != enabled || !slices.Equal(ids, list) {
			t.Fatalf("domain %d enabled=%v, ids=%v", domain, got, ids)
		}
	}
	inherited, explicit := int64(101), int64(102)
	check(inherited, true, []string{"frost"})
	check(explicit, false, []string{"frost"})
	off := false
	if _, err := store.SaveAppearanceDraft(ctx, theme.ScopeDomain, &inherited, nil, nil, &off, []string{}, false); err != nil {
		t.Fatal(err)
	}
	check(inherited, false, nil)
	if _, err := store.SaveAppearanceDraft(ctx, theme.ScopeDomain, &explicit, nil, nil, nil, nil, true); err != nil {
		t.Fatal(err)
	}
	check(explicit, true, []string{"frost"})
	testdb.MigrateTo(t, dsn, 217)
	if err = pool.QueryRow(ctx, `SELECT options->>'extension_layout'='old' AND options_draft->'extension_layout'='null'::jsonb
	FROM integration.theme_options WHERE domain_id=101`).Scan(&clean); err != nil || !clean {
		t.Fatalf("extension layout rollback: %v", err)
	}
	var locked bool
	if err = pool.QueryRow(ctx, `SELECT NOT user_choice_enabled AND cardinality(user_choice_theme_ids)>0 FROM integration.appearance_settings WHERE domain_id=$1`, inherited).Scan(&locked); err != nil || !locked {
		t.Fatalf("downgrade lost forced base: %v", err)
	}
	testdb.MigrateTo(t, dsn, 218)
	check(inherited, false, []string{theme.BuiltinDefaultID})
	check(explicit, true, []string{"frost"})
}
