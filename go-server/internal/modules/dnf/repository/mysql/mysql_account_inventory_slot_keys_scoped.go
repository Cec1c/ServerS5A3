package mysql

import (
	"context"
	"longheng.io/server/internal/modules/dnf/repository"
	"strings"
)

func (r *accountInventoryScopedRepository) LoadAccountInventorySlotKeys(ctx context.Context, id string, keys []string) (repository.AccountInventorySlotKeys, bool, error) {
	if err := repository.TransactionKeyError(ctx, r.accountID, id); err != nil {
		return repository.AccountInventorySlotKeys{}, false, err
	}
	return repository.LoadAccountInventorySlotKeys(ctx, r.base, id, keys)
}
func (r *characterSettlementAccountInventoryRepository) LoadAccountInventorySlotKeys(ctx context.Context, id string, keys []string) (repository.AccountInventorySlotKeys, bool, error) {
	owner, err := r.accountID(ctx)
	if err != nil {
		return repository.AccountInventorySlotKeys{}, false, err
	}
	if err := repository.TransactionKeyError(ctx, owner, id); err != nil {
		return repository.AccountInventorySlotKeys{}, false, err
	}
	return repository.LoadAccountInventorySlotKeys(ctx, r.accounts, id, keys)
}
func (r *warehouseTradeScopedAccountRepository) LoadAccountInventorySlotKeys(ctx context.Context, id string, keys []string) (repository.AccountInventorySlotKeys, bool, error) {
	id = strings.TrimSpace(id)
	if _, ok := r.allowed[id]; !ok {
		return repository.AccountInventorySlotKeys{}, false, repository.ErrCharacterTradeTransactionUnavailable
	}
	return repository.LoadAccountInventorySlotKeys(ctx, r.base, id, keys)
}
