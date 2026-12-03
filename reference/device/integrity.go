package device

import (
	"context"
	"errors"

	"github.com/mohanraj00/aavanam/backend/cmd/aavanam-check/storecheck"
)

// CheckIntegrity checks the store with the rules of the check of the backend (docs/how-to/check-a-store.md).
// It reads each payload that the store keeps, and it compares the SHA-256 digest of the bytes with the digest
// that names the payload (IDN-CAN-2). It follows the references of each snapshot (KND-DEP-3).
//
// A local output store finds an object and the payload bytes of its device store (BUN-IMP-8). A withheld
// payload (BUN-IMP-9) is not a problem. A device store has no sections, so the bound is a collection or
// nothing. The check reads one state of the store in one transaction, and it does not write.
func (s *Store) CheckIntegrity(ctx context.Context, bound storecheck.Bound) (storecheck.Report, error) {
	if bound.HasSection {
		return storecheck.Report{}, errors.New("a device store has no sections")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return storecheck.Report{}, err
	}
	defer func() { _ = tx.Rollback() }()
	return storecheck.Run(view{s: s, ctx: ctx, q: tx}, bound)
}
