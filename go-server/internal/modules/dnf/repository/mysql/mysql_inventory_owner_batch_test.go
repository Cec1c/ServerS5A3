package mysql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

type admissionSQLConnector struct {
	guildReadBatchSQLConnector
}

func (c admissionSQLConnector) Connect(context.Context) (driver.Conn,error) {
	return admissionSQLConn{guildReadBatchSQLConn{state:c.state}}, nil
}

type admissionSQLConn struct{ guildReadBatchSQLConn }

func (c admissionSQLConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows,error) {
	s:=c.state
	if !s.openTx || !s.readOnly || s.isolation!=driver.IsolationLevel(sql.LevelRepeatableRead) {
		return nil, errors.New("admission query outside a read-only repeatable read")
	}
	s.queries=append(s.queries,query)
	role:=strings.HasPrefix(query,"SELECT character_id, account_id FROM ")
	rows:=&pairSQLRows{columns:[]string{"character_id","account_id"}}
	if !role {
		if !strings.HasPrefix(query,"SELECT b.character_id, i.entry_key, i.item_count FROM ") ||
			strings.Count(query," JOIN ")!=1 || !strings.Contains(query," LEFT JOIN ") ||
			!strings.Contains(query,"i.collection_name = ? AND i.item_id = ?") ||
			len(args)<3 || args[0].Value!="slots" || args[1].Value!=int64(11) {
			return nil,fmt.Errorf("wide or unfiltered admission query: %s %v",query,args)
		}
		rows.columns=[]string{"character_id","entry_key","item_count"}
		args=args[2:]
	}
	if s.scenario=="failure" && len(s.queries)==3 {return nil,errors.New("second shard failed")}
	for _, arg:=range args {
		id:=arg.Value.(string)
		db:=[]string{"first","second"}[pickDatabase(id,2)]
		table:=mysqlTable(db,"dnf_",mysqlCharTable)
		if !role {table=mysqlTable(db,"dnf_",mysqlBagTable)}
		if !strings.Contains(query,table) || !strings.Contains(query," IN (") || strings.Contains(query,"FOR UPDATE") ||
			(!role && !strings.Contains(query,mysqlTable(db,"dnf_",mysqlInventoryItemsTable))) {
			return nil,fmt.Errorf("id %s incorrectly routed: %s",id,query)
		}
		if role {
			if id!="4" {rows.rows=append(rows.rows,[]driver.Value{id,"acct"+id})}
		} else {
			switch id {
			case "1":rows.rows=append(rows.rows,[]driver.Value{id,"00:50",int64(2)},[]driver.Value{id,"0:51",int64(3)})
			case "2","4":rows.rows=append(rows.rows,[]driver.Value{id,nil,nil})
			}
		}
	}
	return rows,nil
}

func TestInventoryOwnerBatchReadsShardsInOneSnapshot(t *testing.T) {
	for _, scenario:=range []string{"success","failure"} {
		t.Run(scenario,func(t *testing.T) {
			state:=newGuildReadBatchSQLState(scenario)
			db:=sql.OpenDB(admissionSQLConnector{guildReadBatchSQLConnector{state}})
			defer db.Close()
			u:=&mysqlCharacterTradeUnitOfWork{router:mysqlRouter{db:SQLDBAdapter{DB:db},writeDBs:[]string{"first","second"},readDBs:[]string{"replica"},tablePrefix:"dnf_"}}
			got,err:=u.LoadInventoryItemOwners(context.Background(),[]string{"4","2","3","1"},11)
			if scenario=="failure" {
				if err==nil || got!=nil || state.commits!=0 || state.rollbacks!=1 {t.Fatalf("partial snapshot=%+v err=%v commits=%d rollbacks=%d",got,err,state.commits,state.rollbacks)}
				return
			}
			if err!=nil {t.Fatal(err)}
			if state.begins!=1 || state.commits!=1 || state.rollbacks!=0 || len(state.queries)!=4 {t.Fatalf("transaction %d/%d/%d queries=%v",state.begins,state.commits,state.rollbacks,state.queries)}
			if len(got)!=3 || got["1"].AccountID!="acct1" || !got["1"].InventoryFound || !reflect.DeepEqual(got["1"].SlotCounts,map[string]int64{"00:50":2,"0:51":3}) ||
				!got["2"].InventoryFound || len(got["2"].SlotCounts)!=0 || got["3"].AccountID!="acct3" || got["3"].InventoryFound {t.Fatalf("missing character/bag/empty or narrow rows collapsed: %+v",got)}
		})
	}
}
