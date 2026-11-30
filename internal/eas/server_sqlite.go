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
	var allowed func(ctx context.Context, sess Session) (map[string]bool, error)
	if emailFolders != nil {
		allowed = func(ctx context.Context, sess Session) (map[string]bool, error) {
			tokenHash, _ := ctx.Value(tokenHashKey{}).(string)
			if tokenHash == "" {
				tokenHash = sess.TokenHash
			}
			folders, err := emailFolders(ctx, sess, tokenHash)
			if err != nil {
				return nil, err
			}
			ids := make(map[string]bool, len(folders))
			for _, f := range folders {
				ids[f.ID] = true
			}
			return ids, nil
		}
	}
	return &Server{
		Store:          store,
		SliceEAS:       true,
		Sync:           NewSyncBackendSQLite(store),
		AllowedFolders: allowed,
		Vault:          vault,
		Mail:           mail,
		EmailFolders:   emailFolders,
		Submitter:      submitter,
		Dialer:         dialer,
		MaySend:        maySend,
		SenderAllowed:  senderAllowed,
		PingBudget:     DefaultPingBudget,
		PollInterval:   500 * 1e6,
	}
}
