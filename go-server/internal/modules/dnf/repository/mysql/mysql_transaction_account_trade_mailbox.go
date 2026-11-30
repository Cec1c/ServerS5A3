package mysql

import (
	"context"
	r "longheng.io/server/internal/modules/dnf/repository"
	"slices"
	"strings"
)

var _ r.AccountTradeMailboxUnitOfWork = (*mysqlMailboxAssetUnitOfWork)(nil)

func (u *mysqlMailboxAssetUnitOfWork) WithinAccountTradeMailbox(ctx context.Context, accountID string, ids []string, mailID string, apply func(r.AccountRepository, r.CharacterRepository, r.InventoryRepository, r.MailboxRepository) error) error {
	accountID, mailID = strings.TrimSpace(accountID), strings.TrimSpace(mailID)
	ids, err := r.CharacterInventoryGroupIDs(ids)
	if err != nil {
		return err
	}
	if u == nil || accountID == "" || mailID == "" || !slices.Contains(ids, mailID) || apply == nil {
		return r.ErrMailboxAssetTransactionUnavailable
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	b, ok := u.router.db.(sqlTxBeginner)
	if !ok || len(u.router.writeDBs) == 0 {
		return r.ErrMailboxAssetTransactionUnavailable
	}
	tx, err := beginObservedSQLTransaction(ctx, b, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	router := u.router
	router.db = newSQLTransactionDB(tx.Tx, router.db)
	router.readDBs = append([]string(nil), u.router.writeDBs...)
	router.writeDBs = append([]string(nil), u.router.writeDBs...)
	router.lockReads = true
	base := newMySQLGroupFromRouter(router, false)
	base.Account.(*mysqlAccountStore).trackMetadataChanges = true
	if len(ids) == 1 {
		base.Character.(*mysqlCharStore).trackStatChanges = true
		enableInventoryDeltaTracking(base)
	}
	scope := map[string]struct{}{}
	for _, id := range ids {
		scope[id] = struct{}{}
	}
	c := &characterTradeScopedCharacterRepository{allowed: scope, base: base.Character}
	i := &characterTradeScopedInventoryRepository{allowed: scope, base: base.Inventory}
	// Account-first matches the ledger and account-asset unit-of-work lock order.
	// A concurrent ledger write must not acquire the account after this path has
	// already locked a participant character.
	a := &rentalScopedAccountRepository{accountID: accountID, base: base.Account}
	found, err := router.lockAccountRow(ctx, accountID)
	if err != nil {
		return err
	}
	if !found {
		return r.ErrMailboxAssetTransactionUnavailable
	}
	// Then lock participant characters in stable order. The mailbox owner's
	// account remains sourced from the character row read inside this tx.
	for _, id := range ids {
		ch, found, e := c.Load(ctx, id)
		if e != nil {
			return e
		}
		if !found || ch.CharacterID != id {
			return r.ErrMailboxAssetTransactionUnavailable
		}
		if id == mailID && (ch.AccountID != accountID || ch.Stats["delete_flag"] != 0) {
			return r.ErrAccountCharacterMailboxOwnership
		}
	}
	m := &mailboxAssetScopedMailboxRepository{characterID: mailID, base: base.Mailbox}
	if err = apply(a, c, i, m); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return tx.Commit()
}
