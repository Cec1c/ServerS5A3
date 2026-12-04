package mysql

import (
	"context"
	"errors"
	"longheng.io/server/internal/modules/dnf/repository"
	"strings"
	"time"
)

// mysqlCharacterSettlementUnitOfWork keeps quest state, progression, wallet,
// inventory and equipment changes for one character in a single SQL
// transaction. Domain code still decides what to grant; this layer only owns
// transactionality and owner scoping.
type mysqlCharacterSettlementUnitOfWork struct {
	router mysqlRouter
}

func (u *mysqlCharacterSettlementUnitOfWork) WithinCharacterSettlement(
	ctx context.Context,
	characterID string,
	apply func(repository.Group) error,
) error {
	return u.withinSettlement(ctx, characterID, nil, "", true, apply)
}
func (u *mysqlCharacterSettlementUnitOfWork) WithinGuildSettlement(ctx context.Context, owner repository.GuildOwner, completion string, apply func(repository.Group) error) error {
	if _, err := repository.GuildOwners([]repository.GuildOwner{owner}); err != nil {
		return err
	}
	if completion == "" {
		return repository.ErrGuildTransaction
	}
	return u.withinSettlement(ctx, owner.CharacterID, &owner, repository.GuildSettlementReceiptScope(owner, completion), true, apply)
}

// Personal kill receipts need no global guild-registry lock.
func (u *mysqlCharacterSettlementUnitOfWork) WithinGuildDungeonKill(ctx context.Context, owner repository.GuildOwner, run string, apply func(repository.Group) error) error {
	if _, err := repository.GuildOwners([]repository.GuildOwner{owner}); err != nil {
		return err
	}
	if run == "" || u == nil {
		return repository.ErrGuildTransaction
	}
	return u.withinSettlement(ctx, owner.CharacterID, &owner, repository.GuildDungeonKillReceiptScope(owner, run), false, apply)
}

func (u *mysqlCharacterSettlementUnitOfWork) withinSettlement(ctx context.Context, characterID string, owner *repository.GuildOwner, receiptScope string, registry bool, apply func(repository.Group) error) error {
	characterID = strings.TrimSpace(characterID)
	if characterID == "" || apply == nil || u == nil {
		return repository.ErrCharacterSettlementTransactionUnavailable
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	beginner, ok := u.router.db.(sqlTxBeginner)
	if !ok || len(u.router.writeDBs) == 0 {
		return repository.ErrCharacterSettlementTransactionUnavailable
	}
	// Settlements can update Account metadata. Guild settlements first take the
	// global guild-registry row used by every guild unit of work, then lock the
	// account, then the character. Non-guild settlements start at the account.
	// Resolve ownership on the primary before BEGIN. A consistent read inside
	// the transaction creates a stale read view while the account lock waits:
	// a concurrent character update can then make MariaDB reject the later
	// locking read with error 1020. This hint grants no authority; re-read the
	// character under its lock and validate the account association below.
	var settlementAccountID string
	if owner != nil {
		settlementAccountID = strings.TrimSpace(owner.AccountID)
	} else {
		lookupRouter := u.router
		lookupRouter.readDBs = append([]string(nil), u.router.writeDBs...)
		lookupRouter.lockReads = false
		lookup := newMySQLGroupFromRouter(lookupRouter, false)
		character, found, lookupErr := repository.LoadCharacterIdentity(ctx, lookup.Character, characterID)
		if lookupErr != nil {
			return lookupErr
		}
		if !found || character.CharacterID != characterID {
			return repository.ErrCharacterSettlementTransactionUnavailable
		}
		settlementAccountID = strings.TrimSpace(character.AccountID)
	}
	if settlementAccountID == "" {
		return repository.ErrCharacterSettlementTransactionUnavailable
	}
	tx, err := beginTimedObservedSQLTransaction(ctx, beginner)
	if err != nil {
		return err
	}
	defer rollbackTimedSQLTransaction(ctx, tx)
	txRouter := u.router
	txRouter.db = newSQLTransactionDB(tx.Tx, txRouter.db)
	// Character settlement can also consume account-owned crystal/soul slots.
	// Keep the full logical database plan inside the same physical SQL
	// transaction so the character and account keys may route independently.
	txRouter.readDBs = append([]string(nil), u.router.writeDBs...)
	txRouter.writeDBs = append([]string(nil), u.router.writeDBs...)
	txRouter.lockReads = true

	base := newMySQLGroupFromRouter(txRouter, false)
	base.Account.(*mysqlAccountStore).trackMetadataChanges = true
	base.Character.(*mysqlCharStore).trackStatChanges = true
	if store, ok := base.Settings.(*mysqlSettingsStore); ok {
		store.cacheLockedReads = true
	}
	enableInventoryDeltaTracking(base)

	if owner != nil && registry {
		table, err := txRouter.writeTable(mysqlSettingsTable, repository.GuildRegistryScope)
		if err != nil {
			return err
		}
		if _, err = txRouter.db.ExecContext(ctx, "INSERT INTO "+table+" (scope, updated_at) VALUES (?, ?) ON DUPLICATE KEY UPDATE scope = VALUES(scope)", repository.GuildRegistryScope, txRouter.now()); err != nil {
			return err
		}
		if _, _, err := base.Settings.Load(ctx, repository.GuildRegistryScope); err != nil {
			return err
		}
	}
	if _, lockErr := txRouter.lockAccountRow(ctx, settlementAccountID); lockErr != nil {
		return lockErr
	}
	lockedCharacter, found, lockErr := repository.LoadCharacterIdentity(ctx, base.Character, characterID)
	if lockErr != nil {
		return lockErr
	}
	if !found || lockedCharacter.CharacterID != characterID || strings.TrimSpace(lockedCharacter.AccountID) != settlementAccountID {
		if owner != nil {
			return repository.ErrGuildTransaction
		}
		return repository.ErrCharacterSettlementTransactionUnavailable
	}

	verifiedOwner := newSettlementOwnerRead(txRouter.db, settlementAccountID)

	txGroup := repository.Group{
		Account: &characterSettlementAccountRepository{
			characterID:   characterID,
			verifiedOwner: verifiedOwner,
			characters:    base.Character,
			accounts:      base.Account,
		},
		AccountInventory: &characterSettlementAccountInventoryRepository{
			characterID:   characterID,
			verifiedOwner: verifiedOwner,
			characters:    base.Character,
			accounts:      base.AccountInventory,
		},
		Character: &characterSettlementScopedCharacterRepository{characterID: characterID, base: base.Character},
		Quest:     &characterSettlementScopedQuestRepository{characterID: characterID, base: base.Quest},
		Settings:  &characterComboSettingsRepository{characterID: characterID, base: base.Settings},
		Skill:     &characterSettlementScopedSkillRepository{characterID: characterID, base: base.Skill},
		Inventory: &characterSettlementScopedInventoryRepository{characterID: characterID, base: base.Inventory},
		Equipment: &characterSettlementScopedEquipmentRepository{characterID: characterID, base: base.Equipment},
		Pet:       &characterPetScopedPetRepository{characterID: characterID, base: base.Pet},
	}
	if owner != nil {
		txGroup.Settings = repository.GuildSettlementSettings(base.Settings, receiptScope)
		if !registry {
			txGroup.Settings = repository.GuildDungeonKillSettings(base.Settings, receiptScope)
		}
		txGroup.Mailbox = &mailboxAssetScopedMailboxRepository{characterID: characterID, base: base.Mailbox}
	}
	txGroup.Skill = scopeSkillPointLedger(txGroup.Skill, base.Skill, characterID)
	txGroup.Activity = &mysqlCharacterActivityStore{mysqlActivityStore: base.Activity.(*mysqlActivityStore), characterID: characterID}
	base.Character.(*mysqlCharStore).activity = txGroup.Activity
	txGroup.Settings = repository.WithCharacterContainerRead(txGroup.Settings, base.Settings, characterID)
	if err := apply(txGroup); err != nil {
		return errors.Join(err, rollbackTimedSQLTransaction(ctx, tx))
	}
	if err := ctx.Err(); err != nil {
		return errors.Join(err, rollbackTimedSQLTransaction(ctx, tx))
	}
	if err := commitTimedSQLTransaction(ctx, tx); err != nil {
		if owner != nil {
			return errors.Join(repository.ErrGuildCommitUnknown, err)
		}
		return err
	}
	return nil
}

// characterSettlementAccountRepository scopes account metadata and currencies
// to the selected character's owner inside the same SQL transaction.
type characterSettlementAccountRepository struct {
	verifiedOwner *settlementOwnerRead
	characterID   string
	characters    repository.CharacterRepository
	accounts      repository.AccountRepository
}

func (r *characterSettlementAccountRepository) accountID(ctx context.Context) (string, error) {
	if r == nil || r.characters == nil || r.accounts == nil {
		return "", repository.ErrCharacterSettlementTransactionUnavailable
	}
	if r.verifiedOwner != nil {
		return r.verifiedOwner.accountID(ctx, r.characters, r.characterID)
	}
	character, found, err := repository.LoadCharacterIdentity(ctx, r.characters, r.characterID)
	if err != nil {
		return "", err
	}
	accountID := strings.TrimSpace(character.AccountID)
	if !found || accountID == "" {
		return "", repository.ErrCharacterSettlementTransactionUnavailable
	}
	return accountID, nil
}

func (r *characterSettlementAccountRepository) Load(ctx context.Context, accountID string) (repository.AccountRecord, bool, error) {
	want, err := r.accountID(ctx)
	if err != nil {
		return repository.AccountRecord{}, false, err
	}
	if err := repository.TransactionKeyError(ctx, want, accountID); err != nil {
		return repository.AccountRecord{}, false, err
	}
	return r.accounts.Load(ctx, accountID)
}

func (r *characterSettlementAccountRepository) Save(ctx context.Context, record repository.AccountRecord) error {
	want, err := r.accountID(ctx)
	if err != nil {
		return err
	}
	if err := repository.TransactionKeyError(ctx, want, record.AccountID); err != nil {
		return err
	}
	return r.accounts.Save(ctx, record)
}

// SaveMetadataEntry keeps the metadata update to one row while re-verifying
// that the requested account still owns the settlement character inside the
// same transaction.
func (r *characterSettlementAccountRepository) SaveMetadataEntry(ctx context.Context, accountID, key, value string, at time.Time) error {
	want, err := r.accountID(ctx)
	if err != nil {
		return err
	}
	if err := repository.TransactionKeyError(ctx, want, accountID); err != nil {
		return err
	}
	writer, ok := r.accounts.(repository.AccountMetadataEntryWriter)
	if !ok {
		return repository.ErrAccountMetadataUnavailable
	}
	return writer.SaveMetadataEntry(ctx, accountID, key, value, at)
}

// characterSettlementAccountInventoryRepository resolves and verifies the
// account owner while keeping the transaction limited to the selected
// character's account inventory record.
type characterSettlementAccountInventoryRepository struct {
	verifiedOwner *settlementOwnerRead
	characterID   string
	characters    repository.CharacterRepository
	accounts      repository.AccountInventoryRepository
}

func (r *characterSettlementAccountInventoryRepository) accountID(ctx context.Context) (string, error) {
	if r == nil || r.characters == nil || r.accounts == nil {
		return "", repository.ErrCharacterSettlementTransactionUnavailable
	}
	if r.verifiedOwner != nil {
		return r.verifiedOwner.accountID(ctx, r.characters, r.characterID)
	}
	character, found, err := repository.LoadCharacterIdentity(ctx, r.characters, r.characterID)
	if err != nil {
		return "", err
	}
	accountID := strings.TrimSpace(character.AccountID)
	if !found || accountID == "" {
		return "", repository.ErrCharacterSettlementTransactionUnavailable
	}
	return accountID, nil
}

func (r *characterSettlementAccountInventoryRepository) Load(ctx context.Context, accountID string) (repository.AccountInventoryRecord, bool, error) {
	want, err := r.accountID(ctx)
	if err != nil {
		return repository.AccountInventoryRecord{}, false, err
	}
	if err := repository.TransactionKeyError(ctx, want, accountID); err != nil {
		return repository.AccountInventoryRecord{}, false, err
	}
	return r.accounts.Load(ctx, accountID)
}

func (r *characterSettlementAccountInventoryRepository) Save(ctx context.Context, record repository.AccountInventoryRecord) error {
	want, err := r.accountID(ctx)
	if err != nil {
		return err
	}
	if err := repository.TransactionKeyError(ctx, want, record.AccountID); err != nil {
		return err
	}
	return r.accounts.Save(ctx, record)
}

type characterSettlementScopedCharacterRepository struct {
	characterID string
	base        repository.CharacterRepository
}

func (r *characterSettlementScopedCharacterRepository) Load(ctx context.Context, characterID string) (repository.CharacterRecord, bool, error) {
	if err := repository.TransactionKeyError(ctx, r.characterID, characterID); err != nil {
		return repository.CharacterRecord{}, false, err
	}
	return r.base.Load(ctx, characterID)
}

func (r *characterSettlementScopedCharacterRepository) Save(ctx context.Context, record repository.CharacterRecord) error {
	if err := repository.TransactionKeyError(ctx, r.characterID, record.CharacterID); err != nil {
		return err
	}
	return r.base.Save(ctx, record)
}

func (r *characterSettlementScopedCharacterRepository) SaveFields(ctx context.Context, record repository.CharacterRecord, fields ...repository.CharacterField) error {
	if err := repository.TransactionKeyError(ctx, r.characterID, record.CharacterID); err != nil {
		return err
	}
	return repository.SaveCharacterFields(ctx, r.base, record, fields...)
}

func (r *characterSettlementScopedCharacterRepository) SaveExpertJobExperience(ctx context.Context, record repository.CharacterRecord) error {
	if err := repository.TransactionKeyError(ctx, r.characterID, record.CharacterID); err != nil {
		return err
	}
	return repository.SaveCharacterExpertExperience(ctx, r.base, record)
}

func (r *characterSettlementScopedCharacterRepository) ListByAccount(context.Context, string, int) ([]repository.CharacterRecord, error) {
	return nil, repository.ErrCharacterSettlementTransactionUnavailable
}

func (r *characterSettlementScopedCharacterRepository) FindIDByName(context.Context, string) (string, bool, error) {
	return "", false, repository.ErrCharacterSettlementTransactionUnavailable
}

func (r *characterSettlementScopedCharacterRepository) NextNumericID(context.Context) (int, error) {
	return 0, repository.ErrCharacterSettlementTransactionUnavailable
}

type characterSettlementScopedQuestRepository struct {
	characterID string
	base        repository.QuestRepository
}

func (r *characterSettlementScopedQuestRepository) Load(ctx context.Context, characterID string) (repository.QuestRecord, bool, error) {
	if err := repository.TransactionKeyError(ctx, r.characterID, characterID); err != nil {
		return repository.QuestRecord{}, false, err
	}
	return r.base.Load(ctx, characterID)
}

func (r *characterSettlementScopedQuestRepository) Save(ctx context.Context, record repository.QuestRecord) error {
	if err := repository.TransactionKeyError(ctx, r.characterID, record.CharacterID); err != nil {
		return err
	}
	return r.base.Save(ctx, record)
}

func (r *characterSettlementScopedQuestRepository) SaveFields(ctx context.Context, record repository.QuestRecord, fields ...repository.QuestField) error {
	if err := repository.TransactionKeyError(ctx, r.characterID, record.CharacterID); err != nil {
		return err
	}
	return repository.SaveQuestFields(ctx, r.base, record, fields...)
}

type characterSettlementScopedSkillRepository struct {
	characterID string
	base        repository.SkillRepository
}

func (r *characterSettlementScopedSkillRepository) Load(ctx context.Context, characterID string) (repository.SkillRecord, bool, error) {
	if err := repository.TransactionKeyError(ctx, r.characterID, characterID); err != nil {
		return repository.SkillRecord{}, false, err
	}
	return r.base.Load(ctx, characterID)
}

func (r *characterSettlementScopedSkillRepository) Save(ctx context.Context, record repository.SkillRecord) error {
	if err := repository.TransactionKeyError(ctx, r.characterID, record.CharacterID); err != nil {
		return err
	}
	return r.base.Save(ctx, record)
}

func (r *characterSettlementScopedSkillRepository) SaveFields(ctx context.Context, record repository.SkillRecord, fields ...repository.SkillField) error {
	if err := repository.TransactionKeyError(ctx, r.characterID, record.CharacterID); err != nil {
		return err
	}
	return repository.SaveSkillFields(ctx, r.base, record, fields...)
}

type characterSettlementScopedInventoryRepository struct {
	characterID string
	base        repository.InventoryRepository
}

func (r *characterSettlementScopedInventoryRepository) Load(ctx context.Context, characterID string) (repository.InventoryRecord, bool, error) {
	if err := repository.TransactionKeyError(ctx, r.characterID, characterID); err != nil {
		return repository.InventoryRecord{}, false, err
	}
	return r.base.Load(ctx, characterID)
}

func (r *characterSettlementScopedInventoryRepository) Save(ctx context.Context, record repository.InventoryRecord) error {
	if err := repository.TransactionKeyError(ctx, r.characterID, record.CharacterID); err != nil {
		return err
	}
	return r.base.Save(ctx, record)
}

func (r *characterSettlementScopedInventoryRepository) SaveFields(ctx context.Context, record repository.InventoryRecord, fields ...repository.InventoryField) error {
	if err := repository.TransactionKeyError(ctx, r.characterID, record.CharacterID); err != nil {
		return err
	}
	return repository.SaveInventoryFields(ctx, r.base, record, fields...)
}

type characterSettlementScopedEquipmentRepository struct {
	characterID string
	base        repository.EquipmentRepository
}

func (r *characterSettlementScopedEquipmentRepository) Load(ctx context.Context, characterID string) (repository.EquipmentRecord, bool, error) {
	if err := repository.TransactionKeyError(ctx, r.characterID, characterID); err != nil {
		return repository.EquipmentRecord{}, false, err
	}
	return r.base.Load(ctx, characterID)
}

func (r *characterSettlementScopedEquipmentRepository) Save(ctx context.Context, record repository.EquipmentRecord) error {
	if err := repository.TransactionKeyError(ctx, r.characterID, record.CharacterID); err != nil {
		return err
	}
	return r.base.Save(ctx, record)
}

func (r *characterSettlementScopedEquipmentRepository) SaveFields(ctx context.Context, record repository.EquipmentRecord, fields ...repository.EquipmentField) error {
	if err := repository.TransactionKeyError(ctx, r.characterID, record.CharacterID); err != nil {
		return err
	}
	return repository.SaveEquipmentFields(ctx, r.base, record, fields...)
}

func (r *characterSettlementScopedCharacterRepository) RecordActivity(ctx context.Context, event repository.ActivityEvent) (bool, error) {
	if err := repository.TransactionKeyError(ctx, r.characterID, event.CharacterID); err != nil {
		return false, err
	}
	return repository.RecordCharacterActivity(ctx, r.base, event)
}

// This is transaction-local lock evidence, never a cross-request owner cache.
// Any SQL write invalidates it, including callback changes to Character.AccountID.
type settlementOwnerRead struct {
	db      SQLDB
	owner   string
	version uint64
	valid   bool
}

func newSettlementOwnerRead(db SQLDB, owner string) *settlementOwnerRead {
	r := &settlementOwnerRead{db: db, owner: owner}
	if v, ok := db.(interface{ transactionWriteVersion() (uint64, bool) }); ok {
		r.version, r.valid = v.transactionWriteVersion()
	}
	return r
}
func (r *settlementOwnerRead) accountID(ctx context.Context, chars repository.CharacterRepository, id string) (string, error) {
	if err := ctxErr(ctx); err != nil {
		return "", err
	}
	versioned, ok := r.db.(interface{ transactionWriteVersion() (uint64, bool) })
	var version uint64
	var valid bool
	if ok {
		version, valid = versioned.transactionWriteVersion()
	}
	if r.valid && valid && version == r.version {
		return r.owner, nil
	}
	c, found, err := repository.LoadCharacterIdentity(ctx, chars, id)
	if err != nil {
		return "", err
	}
	owner := strings.TrimSpace(c.AccountID)
	if !found || owner == "" {
		return "", repository.ErrCharacterSettlementTransactionUnavailable
	}
	r.owner, r.version, r.valid = owner, version, valid
	return owner, nil
}
