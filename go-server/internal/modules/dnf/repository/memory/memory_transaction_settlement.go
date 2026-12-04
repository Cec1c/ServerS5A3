package memory

import (
	"context"
	"errors"
	"longheng.io/server/internal/modules/dnf/repository"
	"strings"
	"sync"
)

// memoryCharacterSettlementUnitOfWork buffers all settlement aggregates
// before committing them under the shared aggregate transaction mutex.
type memoryCharacterSettlementUnitOfWork struct {
	activity         *memoryActivityStore
	mu               sync.Mutex
	sharedMu         *sync.Mutex
	account          repository.AccountRepository
	accountInventory repository.AccountInventoryRepository
	character        repository.CharacterRepository
	quests           repository.QuestRepository
	inventory        repository.InventoryRepository
	equipment        repository.EquipmentRepository
	skills           repository.SkillRepository
	settings         repository.SettingsRepository
	mailbox          repository.MailboxRepository
	pets             repository.PetRepository
}

func (u *memoryCharacterSettlementUnitOfWork) WithinCharacterSettlement(
	ctx context.Context,
	characterID string,
	apply func(repository.Group) error,
) error {
	return u.withinSettlement(ctx, characterID, nil, "", true, apply)
}

func (u *memoryCharacterSettlementUnitOfWork) WithinGuildSettlement(ctx context.Context, owner repository.GuildOwner, completion string, apply func(repository.Group) error) error {
	if _, err := repository.GuildOwners([]repository.GuildOwner{owner}); err != nil {
		return err
	}
	if completion == "" || u == nil || u.settings == nil {
		return repository.ErrGuildTransaction
	}
	return u.withinSettlement(ctx, owner.CharacterID, &owner, repository.GuildSettlementReceiptScope(owner, completion), true, apply)
}

// Personal kill receipts need no global guild-registry lock.
func (u *memoryCharacterSettlementUnitOfWork) WithinGuildDungeonKill(ctx context.Context, owner repository.GuildOwner, run string, apply func(repository.Group) error) error {
	if _, err := repository.GuildOwners([]repository.GuildOwner{owner}); err != nil {
		return err
	}
	if run == "" || u == nil {
		return repository.ErrGuildTransaction
	}
	return u.withinSettlement(ctx, owner.CharacterID, &owner, repository.GuildDungeonKillReceiptScope(owner, run), false, apply)
}

func (u *memoryCharacterSettlementUnitOfWork) withinSettlement(ctx context.Context, characterID string, owner *repository.GuildOwner, receiptScope string, registry bool, apply func(repository.Group) error) (result error) {
	characterID = strings.TrimSpace(characterID)
	if characterID == "" || apply == nil || u == nil || u.character == nil ||
		u.quests == nil || u.inventory == nil || u.equipment == nil || u.skills == nil {
		return repository.ErrCharacterSettlementTransactionUnavailable
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	lock := &u.mu
	if u.sharedMu != nil {
		lock = u.sharedMu
	}
	lock.Lock()
	defer lock.Unlock()

	character, characterExists, err := u.character.Load(ctx, characterID)
	if err != nil {
		return err
	}
	if owner != nil && (!characterExists || character.CharacterID != owner.CharacterID || character.AccountID != owner.AccountID) {
		return repository.ErrGuildTransaction
	}
	accountID := strings.TrimSpace(character.AccountID)
	var account repository.AccountRecord
	var accountExists bool
	if accountID != "" && u.account != nil {
		account, accountExists, err = u.account.Load(ctx, accountID)
		if err != nil {
			return err
		}
	}
	var accountInventory repository.AccountInventoryRecord
	var accountInventoryExists bool
	if accountID != "" && u.accountInventory != nil {
		accountInventory, accountInventoryExists, err = u.accountInventory.Load(ctx, accountID)
		if err != nil {
			return err
		}
	}
	questRecord, questExists, err := u.quests.Load(ctx, characterID)
	if err != nil {
		return err
	}
	inventory, inventoryExists, err := u.inventory.Load(ctx, characterID)
	if err != nil {
		return err
	}
	equipment, equipmentExists, err := u.equipment.Load(ctx, characterID)
	if err != nil {
		return err
	}
	skills, skillExists, err := u.skills.Load(ctx, characterID)
	if err != nil {
		return err
	}

	characterTx := &memoryCharacterTransaction{
		characterID: characterID,
		record:      repository.CloneCharacter(character),
		exists:      characterExists,
	}
	questTx := &memoryQuestTransaction{
		characterID: characterID,
		record:      repository.CloneQuest(questRecord),
		exists:      questExists,
	}
	inventoryTx := &memoryInventoryTransaction{
		characterID: characterID,
		record:      repository.CloneInventory(inventory),
		exists:      inventoryExists,
	}
	equipmentTx := &memoryEquipmentTransaction{
		characterID: characterID,
		record:      repository.CloneEquipment(equipment),
		exists:      equipmentExists,
	}
	skillTx := &memorySkillTransaction{
		characterID: characterID,
		record:      repository.CloneSkill(skills),
		exists:      skillExists,
	}
	accountInventoryTx := &memoryAccountInventoryTransaction{
		accountID: accountID,
		record:    repository.CloneAccountInventory(accountInventory),
		exists:    accountInventoryExists,
	}
	var accountTx *memoryAccountTransaction
	if u.account != nil {
		accountTx = &memoryAccountTransaction{
			accountID: accountID,
			record:    repository.CloneAccount(account),
			exists:    accountExists,
		}
	}

	var mailbox repository.MailboxRecord
	var mailboxExists bool
	var mailboxTx *memoryMailboxTransaction
	if owner != nil && u.mailbox != nil {
		mailbox, mailboxExists, err = u.mailbox.Load(ctx, characterID)
		if err != nil {
			return err
		}
		mailboxTx = &memoryMailboxTransaction{characterID: characterID, record: repository.CloneMailbox(mailbox), exists: mailboxExists}
	}
	var comboSettingsTx *memorySettlementSettingsTransaction
	var guildSettingsSet *memoryGuildSettingsTxSet
	if owner != nil {
		if u.settings == nil {
			return repository.ErrGuildTransaction
		}
		guildSettingsSet = newMemoryGuildSettingsTxSet(u.settings, registry)
		if registry {
			if err := guildSettingsSet.preload(ctx, repository.GuildRegistryScope); err != nil {
				return err
			}
		}
		if err := guildSettingsSet.preload(ctx, receiptScope); err != nil {
			return err
		}
	} else if u.settings != nil {
		comboSettingsTx = &memorySettlementSettingsTransaction{
			characterID: characterID, base: u.settings,
			records: make(map[string]repository.SettingsRecord), exists: make(map[string]bool),
			original: make(map[string]repository.SettingsRecord), originalExists: make(map[string]bool), dirty: make(map[string]bool),
		}
	}
	txGroup := repository.Group{
		Account:          accountTx,
		AccountInventory: accountInventoryTx,
		Character:        characterTx,
		Quest:            questTx,
		Inventory:        inventoryTx,
		Equipment:        equipmentTx,
		Skill:            skillTx,
	}
	var pet repository.PetRecord
	var petExists bool
	var petTx *memoryPetTransaction
	if u.pets != nil {
		pet, petExists, err = u.pets.Load(ctx, characterID)
		if err != nil {
			return err
		}
		petTx = &memoryPetTransaction{characterID: characterID, record: repository.ClonePet(pet), exists: petExists}
		txGroup.Pet = petTx
	}
	if owner != nil {
		txGroup.Settings = guildSettingsSet
		if mailboxTx != nil {
			txGroup.Mailbox = mailboxTx
		}
	} else if comboSettingsTx != nil {
		txGroup.Settings = comboSettingsTx
	}
	var activityTx *memoryActivityTransaction
	if u.activity != nil && characterExists {
		activityTx = u.activity.transaction()
		txGroup.Activity = repository.ScopeCharacterActivity(activityTx, character)
		characterTx.activity = txGroup.Activity
	}
	txGroup.Settings = repository.WithCharacterContainerRead(txGroup.Settings, u.settings, characterID)
	if err := apply(txGroup); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// Register rollback before each write: repositories may fail after writing.
	var undo []func() error
	committed := false
	defer func() {
		if !committed {
			for i := len(undo) - 1; i >= 0; i-- {
				result = errors.Join(result, undo[i]())
			}
		}
	}()
	writes := []struct {
		dirty         bool
		save, restore func() error
	}{
		{characterTx.dirty, func() error { return characterTx.commit(ctx, u.character) }, func() error {
			return restoreCharacterRecord(u.character, characterID, character, characterExists, true)
		}},
		{questTx.dirty, func() error { return u.quests.Save(ctx, questTx.record) }, func() error { return restoreQuestRecordIfDirty(u.quests, characterID, questRecord, questExists, true) }},
		{skillTx.dirty, func() error { return u.skills.Save(ctx, skillTx.record) }, func() error { return restoreSkillRecord(u.skills, characterID, skills, skillExists, true) }},
		{inventoryTx.dirty, func() error { return u.inventory.Save(ctx, inventoryTx.record) }, func() error {
			return restoreInventoryRecordIfDirty(u.inventory, characterID, inventory, inventoryExists, true)
		}},
		{equipmentTx.dirty, func() error { return u.equipment.Save(ctx, equipmentTx.record) }, func() error {
			return restoreEquipmentRecordIfDirty(u.equipment, characterID, equipment, equipmentExists, true)
		}},
		{accountInventoryTx.dirty, func() error {
			if u.accountInventory == nil {
				return repository.ErrCharacterSettlementTransactionUnavailable
			}
			return u.accountInventory.Save(ctx, accountInventoryTx.record)
		}, func() error {
			return restoreAccountInventoryRecordIfDirty(u.accountInventory, accountID, accountInventory, accountInventoryExists, u.accountInventory != nil)
		}},
	}
	if mailboxTx != nil {
		writes = append(writes, struct {
			dirty         bool
			save, restore func() error
		}{mailboxTx.dirty, func() error { return u.mailbox.Save(ctx, mailboxTx.record) }, func() error {
			return restoreMailboxRecordIfDirty(u.mailbox, characterID, mailbox, mailboxExists, true)
		}})
	}
	if accountTx != nil {
		writes = append(writes, struct {
			dirty         bool
			save, restore func() error
		}{accountTx.dirty, func() error { return u.account.Save(ctx, accountTx.record) }, func() error { return restoreAccountRecord(u.account, accountID, account, accountExists, true) }})
	}
	if petTx != nil {
		writes = append(writes, struct {
			dirty         bool
			save, restore func() error
		}{petTx.dirty, func() error { return u.pets.Save(ctx, petTx.record) }, func() error {
			return restorePetRecordIfDirty(u.pets, characterID, pet, petExists, true)
		}})
	}
	for _, w := range writes {
		if !w.dirty {
			continue
		}
		undo = append(undo, w.restore)
		if err := w.save(); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	// The shared aggregate mutex remains held until these durable records commit.
	if owner != nil {
		for _, scope := range guildSettingsSet.order {
			tx := guildSettingsSet.txs[scope]
			if tx == nil || !tx.dirty {
				continue
			}
			restoreScope := scope
			restoreBefore := guildSettingsSet.before[scope]
			restoreExisted := guildSettingsSet.existed[scope]
			undo = append(undo, func() error {
				return restoreSettingsRecord(u.settings, restoreScope, restoreBefore, restoreExisted, true)
			})
			if err := u.settings.Save(ctx, tx.record); err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
		}
	} else if comboSettingsTx != nil && comboSettingsTx.dirtyCount() > 0 {
		undo = append(undo, comboSettingsTx.rollback)
		if err := comboSettingsTx.commit(ctx); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if characterTx.clear != nil {
		writer, ok := u.character.(repository.ClearHistoryWriter)
		if !ok {
			return repository.ErrCharacterSettlementTransactionUnavailable
		}
		if err := writer.AppendClear(ctx, *characterTx.clear); err != nil {
			return err
		}
	}
	if activityTx != nil {
		activityTx.commit()
	}
	committed = true
	return nil
}

type memoryQuestTransaction struct {
	characterID string
	record      repository.QuestRecord
	exists      bool
	dirty       bool
}

func (tx *memoryQuestTransaction) Load(ctx context.Context, characterID string) (repository.QuestRecord, bool, error) {
	if err := repository.TransactionKeyError(ctx, tx.characterID, characterID); err != nil {
		return repository.QuestRecord{}, false, err
	}
	return repository.CloneQuest(tx.record), tx.exists, nil
}

func (tx *memoryQuestTransaction) Save(ctx context.Context, record repository.QuestRecord) error {
	if err := repository.TransactionKeyError(ctx, tx.characterID, record.CharacterID); err != nil {
		return err
	}
	tx.record = repository.CloneQuest(record)
	tx.exists = true
	tx.dirty = true
	return nil
}

func restoreQuestRecordIfDirty(
	repo repository.QuestRepository,
	characterID string,
	record repository.QuestRecord,
	existed bool,
	dirty bool,
) error {
	if !dirty {
		return nil
	}
	if existed {
		return repo.Save(context.Background(), record)
	}
	deleter, ok := repo.(interface {
		Delete(context.Context, string) error
	})
	if !ok {
		return errors.New("quest rollback cannot remove newly created record")
	}
	return deleter.Delete(context.Background(), characterID)
}

// Only explicitly preloaded settings records are accessible.
type memorySettlementSettings map[string]*memorySettingsTransaction

func (s memorySettlementSettings) Load(ctx context.Context, scope string) (repository.SettingsRecord, bool, error) {
	if tx := s[scope]; tx != nil {
		return tx.Load(ctx, scope)
	}
	return repository.SettingsRecord{}, false, repository.ErrGuildTransaction
}
func (s memorySettlementSettings) Save(ctx context.Context, record repository.SettingsRecord) error {
	if tx := s[record.Scope]; tx != nil {
		return tx.Save(ctx, record)
	}
	return repository.ErrGuildTransaction
}
