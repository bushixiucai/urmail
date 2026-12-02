package reversemigrate

import (
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/datamigrate"
)

func TestPG16LiveCompositeMailboxUsageDate(t *testing.T) {
	source, target := isolatedReversePair(t)
	seedReversePair(t, source, target,
		`CREATE TABLE mailbox_usage (
			mailbox_id INTEGER NOT NULL,
			day TEXT NOT NULL,
			used_bytes INTEGER NOT NULL,
			PRIMARY KEY (mailbox_id, day)
		);
		INSERT INTO mailbox_usage VALUES (17, '2026-12-01', 1234), (17, '2026-12-02', 5678)`,
		`CREATE TABLE mailbox_usage (
			mailbox_id bigint NOT NULL,
			day date NOT NULL,
			used_bytes bigint NOT NULL,
			PRIMARY KEY (mailbox_id, day)
		)`)
	tm := datamigrate.TypeMap{"mailbox_usage": {
		"mailbox_id": {Table: "mailbox_usage", Column: "mailbox_id", PGType: "bigint", Encoding: datamigrate.EncodingPassthrough},
		"day":        {Table: "mailbox_usage", Column: "day", PGType: "date", Encoding: datamigrate.EncodingPassthrough},
		"used_bytes": {Table: "mailbox_usage", Column: "used_bytes", PGType: "bigint", Encoding: datamigrate.EncodingPassthrough},
	}}

	// An empty PG target has no delete candidates and must not require a baseline.
	rep, err := MigrateDBSQLiteToPG(t.Context(), source, target, tm, nil, false)
	if err != nil || !rep.ZeroDiff || rep.RowsUpserted != 2 || rep.RowsDeleted != 0 || rep.RowsVerified != 2 {
		t.Fatalf("mailbox_usage date migration report=%+v err=%v", rep, err)
	}
	var rows string
	if err := target.QueryRow(t.Context(), `SELECT string_agg(to_char(day,'YYYY-MM-DD') || ':' || used_bytes, ',' ORDER BY day) FROM mailbox_usage`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != "2026-12-01:1234,2026-12-02:5678" {
		t.Fatalf("mailbox_usage date readback = %q", rows)
	}
}

func TestPG16LiveCompositeDeliveryQueueContexts(t *testing.T) {
	source, target := isolatedReversePair(t)
	seedReversePair(t, source, target,
		`CREATE TABLE delivery_queue_contexts (
			stream TEXT NOT NULL,
			instance TEXT NOT NULL,
			queue_id TEXT NOT NULL,
			context TEXT NOT NULL,
			PRIMARY KEY (stream, instance, queue_id)
		);
		INSERT INTO delivery_queue_contexts VALUES
			('smtp','pool-a','q-1','sqlite-updated'),
			('smtp','pool-b','q-1','sqlite-added')`,
		`CREATE TABLE delivery_queue_contexts (
			stream text NOT NULL,
			instance text NOT NULL,
			queue_id text NOT NULL,
			context text NOT NULL,
			PRIMARY KEY (stream, instance, queue_id)
		);
		INSERT INTO delivery_queue_contexts VALUES
			('smtp','pool-a','q-1','pg-stale'),
			('smtp','pool-b','q-1','pg-stale')`)
	tm := datamigrate.TypeMap{"delivery_queue_contexts": {
		"stream":   {Table: "delivery_queue_contexts", Column: "stream", PGType: "text", Encoding: datamigrate.EncodingPassthrough},
		"instance": {Table: "delivery_queue_contexts", Column: "instance", PGType: "text", Encoding: datamigrate.EncodingPassthrough},
		"queue_id": {Table: "delivery_queue_contexts", Column: "queue_id", PGType: "text", Encoding: datamigrate.EncodingPassthrough},
		"context":  {Table: "delivery_queue_contexts", Column: "context", PGType: "text", Encoding: datamigrate.EncodingPassthrough},
	}}

	// Existing target keys must upsert without a baseline while every key part is
	// included in readback verification.
	rep, err := MigrateDBSQLiteToPG(t.Context(), source, target, tm, nil, false)
	if err != nil || !rep.ZeroDiff || rep.RowsUpserted != 2 || rep.RowsDeleted != 0 || rep.RowsVerified != 2 {
		t.Fatalf("delivery_queue_contexts migration report=%+v err=%v", rep, err)
	}
	var values string
	if err := target.QueryRow(t.Context(), `SELECT string_agg(stream || '/' || instance || '/' || queue_id || ':' || context, ',' ORDER BY instance) FROM delivery_queue_contexts`).Scan(&values); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(values, "smtp/pool-a/q-1:sqlite-updated") || !strings.Contains(values, "smtp/pool-b/q-1:sqlite-added") {
		t.Fatalf("three-part key readback/update = %q", values)
	}
}
