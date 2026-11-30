package eas

// Slice-runtime server construction and helpers (contract v4, route (b)
// local-offline synthetic package; production wiring deferred pending
// approval).

import (
	"context"
	"errors"

	"github.com/bushixiucai/urmail/internal/webmail"
)

// ErrFeatureUnavailable marks slice-mode Sync requests that address
// contacts/calendar collections: the command answers HTTP 503
// FEATURE_UNAVAILABLE with zero side effects (contract §0 — the collab
// mechanism stays on the PG face and is out of the slice scope).
var ErrFeatureUnavailable = errors.New("eas: contacts/calendar sync unavailable on this runtime")

// NewServerSQLite assembles the slice-runtime EAS transport over the SQLite
// storage mirror (M1) with the same mail-source wiring the webmail uses.
func NewServerSQLite(store SyncStorage, mail MailSourceFactory, emailFolders EmailFolderLister, submitter webmail.Submitter, dialer webmail.Dialer, vault webmail.CredentialVault, maySend func(context.Context, int64, int64) (bool, error), senderAllowed func(context.Context, int64, string, string) (bool, error)) *Server {
	return &Server{
		Store:         store,
		SliceEAS:      true,
		Mail:          mail,
		EmailFolders:  emailFolders,
		Submitter:     submitter,
		Dialer:        dialer,
		MaySend:       maySend,
		SenderAllowed: senderAllowed,
		PingBudget:    DefaultPingBudget,
		PollInterval:  500 * 1e6,
	}
}
