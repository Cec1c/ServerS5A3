package memory

import "context"

// Use the same aggregate lock as durable mail grants, trades and raid debits.
// Calling through the supplied stores preserves scoped/test projections.
func (u *memoryCharacterTradeUnitOfWork) WithinInventoryItemOwnerRead(ctx context.Context, read func() error) error {
	lock:=u.sharedMu
	if lock==nil {lock=&u.mu}
	lock.Lock()
	defer lock.Unlock()
	if err:=ctx.Err();err!=nil{return err}
	return read()
}
