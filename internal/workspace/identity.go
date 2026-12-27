//go:build !daemon

package workspace

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
	"github.com/oines/astral/internal/securetransport"
)

// A daemon pins the workspace, not the worker's disk. The SQLite installation
// keeps its original identity.pem. Hosted identities use the credential vault.
func computerIdentity(ctx context.Context, store *persistence.Store, dir string) (*securetransport.Identity, error) {
	if store.PostgresSchema() == "" {
		return securetransport.Load(filepath.Join(dir, "computer-identity"))
	}
	const kind = "workspace_identity"
	var ref struct {
		domain.Meta
		CredentialID string `json:"credential_id"`
	}
	err := store.Get(ctx, kind, "computer", &ref)
	if domain.IsMissing(err) {
		raw, genErr := securetransport.GeneratePEM()
		if genErr != nil {
			return nil, genErr
		}
		err = store.Update(ctx, func(tx *persistence.Tx) error {
			if err := tx.Get(ctx, kind, "computer", &ref); !domain.IsMissing(err) {
				return err
			}
			id, err := tx.PutSecret(ctx, string(raw))
			if err != nil {
				return err
			}
			ref.ID, ref.CredentialID = "computer", id
			return tx.SaveCurrent(ctx, kind, &ref.Meta, ref)
		})
	}
	if err != nil {
		return nil, err
	}
	if ref.CredentialID == "" {
		return nil, errors.New("missing computer identity reference")
	}
	pem, err := store.Secret(ctx, ref.CredentialID)
	if err != nil {
		return nil, err
	}
	return securetransport.ParsePEM([]byte(pem))
}
