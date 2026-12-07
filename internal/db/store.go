package db

import (
	"github.com/bushixiucai/urmail/internal/store"
)

// Queries returns a *store.Queries bound to tx.
func Queries(tx store.DBTX) *store.Queries {
	if tx == nil {
		panic("db.Queries: nil DBTX")
	}
	return store.New(store.PostgresCompatibleDBTX(tx))
}

// Querier returns the store.Querier interface bound to tx.
func Querier(tx store.DBTX) store.Querier {
	return Queries(tx)
}
