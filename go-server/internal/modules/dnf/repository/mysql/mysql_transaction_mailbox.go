package mysql

import (
	"context"
	"errors"
	"longheng.io/server/internal/modules/dnf/repository"
	"strings"
)

type mysqlMailboxAssetUnitOfWork struct {
	router mysqlRouter
}

func (u *mysqlMailboxAssetUnitOfWork) WithinMailboxAssets(
	ctx context.Context,
	assetCharacterID string,
	mailboxCharacterID string,
	apply func(repository.CharacterRepository, repository.InventoryRepository, repository.MailboxRepository) error,
) error {
	assetCharacterID = strings.TrimSpace(assetCharacterID)
	mailboxCharacterID = strings.TrimSpace(mailboxCharacterID)
	if assetCharacterID == "" || mailboxCharacterID == "" || apply == nil || u == nil {
		return repository.ErrMailboxAssetTransactionUnavailable
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	beginner, ok := u.router.db.(sqlTxBeginner)
	if !ok || len(u.router.writeDBs) == 0 {
		return repository.ErrMailboxAssetTransactionUnavailable
	}
	tx, err := beginObservedSQLTransaction(ctx, beginner, nil)
	if err != nil {
		return err
	}
	// Preserve rollback on callback or repository panics; Commit errors remain ambiguous.
	defer tx.Rollback()
	txRouter := u.router
	txRouter.db = newSQLTransactionDB(tx.Tx, txRouter.db)
	txRouter.readDBs = append([]string(nil), u.router.writeDBs...)
	txRouter.writeDBs = append([]string(nil), u.router.writeDBs...)
	txRouter.lockReads = true
	base := newMySQLGroupFromRouter(txRouter, false)
	// The inventory repository handed to apply is pinned to assetCharacterID,
	// so this store can register at most one owner's before-image for the
	// lifetime of the transaction. Enable the existing dirty-slot comparison so
	// escrow outbound saves rewrite only the slots they changed; a collection
	// that was never loaded still falls back to a full write.
	enableInventoryDeltaTracking(base)
	base.Character.(*mysqlCharStore).activity = &mysqlCharacterActivityStore{mysqlActivityStore: base.Activity.(*mysqlActivityStore), characterID: assetCharacterID}
	characters := &characterSettlementScopedCharacterRepository{
		characterID: assetCharacterID,
		base:        base.Character,
	}
	inventories := &characterSettlementScopedInventoryRepository{
		characterID: assetCharacterID,
		base:        base.Inventory,
	}
	mailboxes := &mailboxAssetScopedMailboxRepository{
		characterID: mailboxCharacterID,
		base:        base.Mailbox,
	}
	scoped := &mailboxAssetCharacterRepository{characterSettlementScopedCharacterRepository: characters, recipientID: mailboxCharacterID}
	if err := apply(scoped, inventories, mailboxes); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	if err := ctx.Err(); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	return tx.Commit()
}

// Reads of the mailbox owner use the same locked writer as the sender.
// All mutations, including activity, keep the embedded sender scope.
type mailboxAssetCharacterRepository struct {
	*characterSettlementScopedCharacterRepository
	recipientID string
}

func (r *mailboxAssetCharacterRepository) Load(ctx context.Context, id string) (repository.CharacterRecord, bool, error) {
	if strings.TrimSpace(id) == r.recipientID && r.recipientID != r.characterID {
		return r.base.Load(ctx, r.recipientID)
	}
	return r.characterSettlementScopedCharacterRepository.Load(ctx, id)
}

type mailboxAssetScopedMailboxRepository struct {
	characterID string
	base        repository.MailboxRepository
}

func (r *mailboxAssetScopedMailboxRepository) Load(ctx context.Context, characterID string) (repository.MailboxRecord, bool, error) {
	if err := repository.TransactionKeyError(ctx, r.characterID, characterID); err != nil {
		return repository.MailboxRecord{}, false, err
	}
	return r.base.Load(ctx, characterID)
}

func (r *mailboxAssetScopedMailboxRepository) Save(ctx context.Context, record repository.MailboxRecord) error {
	if err := repository.TransactionKeyError(ctx, r.characterID, record.CharacterID); err != nil {
		return err
	}
	return r.base.Save(ctx, record)
}

func (r *mailboxAssetScopedMailboxRepository) SaveFields(ctx context.Context, record repository.MailboxRecord, fields ...repository.MailboxField) error {
	if err := repository.TransactionKeyError(ctx, r.characterID, record.CharacterID); err != nil {
		return err
	}
	return repository.SaveMailboxFields(ctx, r.base, record, fields...)
}
