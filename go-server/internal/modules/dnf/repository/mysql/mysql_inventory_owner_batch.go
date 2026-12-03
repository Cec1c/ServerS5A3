package mysql

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"longheng.io/server/internal/modules/dnf/repository"
)

// Each logical writer schema is on the same physical connection. Pin both
// projections for every shard to one repeatable-read view, including the
// inventory owner row when its LEFT JOIN has no matching item.
func (u *mysqlCharacterTradeUnitOfWork) LoadInventoryItemOwners(ctx context.Context, ids []string, itemID int64) (map[string]repository.InventoryItemOwner,error) {
	ordered,err:=repository.CharacterInventoryGroupIDs(ids)
	if err!=nil {return nil,err}
	if u==nil || len(u.router.writeDBs)==0 || itemID<=0 {return nil,fmt.Errorf("invalid inventory owner batch")}
	beginner,ok:=u.router.db.(sqlTxBeginner)
	if !ok {return nil,fmt.Errorf("inventory owner batch requires a SQL transaction")}
	groups:=make([][]string,len(u.router.writeDBs))
	for _,id:=range ordered {
		shard:=pickDatabase(id,len(groups))
		groups[shard]=append(groups[shard],id)
	}
	tx,err:=beginObservedSQLTransaction(ctx,beginner,&sql.TxOptions{ReadOnly:true,Isolation:sql.LevelRepeatableRead})
	if err!=nil{return nil,err}
	defer tx.Rollback()
	db:=newSQLTransactionDB(tx.Tx,u.router.db)
	result:=make(map[string]repository.InventoryItemOwner,len(ids))
	for shard,group:=range groups {
		if len(group)==0 {continue}
		args:=make([]any,len(group))
		for i,id:=range group {args[i]=id}
		database:=u.router.writeDBs[shard]
		prefix:=u.router.tablePrefix
		in:=" IN ("+strings.TrimSuffix(strings.Repeat("?,",len(group)),",")+")"
		roleQuery:="SELECT character_id, account_id FROM "+mysqlTable(database,prefix,mysqlCharTable)+" WHERE character_id"+in
		if err:=readInventoryBatchCharacters(ctx,db,roleQuery,args,result);err!=nil{return nil,err}
		bagQuery:="SELECT b.character_id, i.entry_key, i.item_count FROM "+mysqlTable(database,prefix,mysqlBagTable)+" b"+
			" LEFT JOIN "+mysqlTable(database,prefix,mysqlInventoryItemsTable)+" i ON i.character_id = b.character_id AND i.collection_name = ? AND i.item_id = ? AND i.item_count > 0"+
			" WHERE b.character_id"+in
		if err:=readInventoryBatchSlots(ctx,db,bagQuery,append([]any{"slots",itemID},args...),result);err!=nil{return nil,err}
	}
	if err:=tx.Commit();err!=nil{return nil,err}
	return result,nil
}

func readInventoryBatchCharacters(ctx context.Context, db SQLDB, query string,args []any,result map[string]repository.InventoryItemOwner) error {
	rows,err:=db.QueryContext(ctx,query,args...)
	if err!=nil{return err}
	defer rows.Close()
	for rows.Next(){
		var id,account string
		if err:=rows.Scan(&id,&account);err!=nil{return err}
		result[id]=repository.InventoryItemOwner{AccountID:account}
	}
	return rows.Err()
}

func readInventoryBatchSlots(ctx context.Context, db SQLDB, query string,args []any,result map[string]repository.InventoryItemOwner) error {
	rows,err:=db.QueryContext(ctx,query,args...)
	if err!=nil{return err}
	defer rows.Close()
	for rows.Next(){
		var id string
		var key sql.NullString
		var count sql.NullInt64
		if err:=rows.Scan(&id,&key,&count);err!=nil{return err}
		owner,found:=result[id]
		if !found{continue} // orphan inventory is not a character
		owner.InventoryFound=true
		if key.Valid && count.Valid {
			if owner.SlotCounts==nil{owner.SlotCounts=make(map[string]int64)}
			owner.SlotCounts[key.String]=count.Int64
		}
		result[id]=owner
	}
	return rows.Err()
}
