// 本文件提供 DNF 仓储的内存实现，用于本地开发和单元测试。
package memory

import (
	"longheng.io/server/internal/modules/dnf/repository"
	"sync"

	"longheng.io/server/internal/platform/db"
)

// NewMemoryGroup 创建完整的内存仓储聚合。
// 该实现不提供生产持久化，只用于本地开发、单测和 owner 接口验证。
func NewMemoryGroup() repository.Group {
	accounts := newMemoryAccountStore()
	accountInventory := db.NewMemoryStore(repository.AccountInventoryKey, repository.CloneAccountInventory)
	characters := newMemoryCharStore()
	inventory := db.NewMemoryStore(repository.InventoryKey, repository.CloneInventory)
	equipment := db.NewMemoryStore(repository.EquipmentKey, repository.CloneEquipment)
	pets := db.NewMemoryStore(repository.PetKey, repository.ClonePet)
	quests := db.NewMemoryStore(repository.QuestKey, repository.CloneQuest)
	skills := db.NewMemoryStore(repository.SkillKey, repository.CloneSkill)
	dungeonPermissions := newMemoryDungeonPermissionStore()
	settings := &memorySettingsStore{db.NewMemoryStore(repository.SettingsKey, repository.CloneSettings)}
	mailboxes := db.NewMemoryStore(repository.MailboxKey, repository.CloneMailbox)
	aggregateTxMu := &sync.Mutex{}
	activity := newMemoryActivityStore()
	levelUpChanges := &repository.LevelUpChangeFeed{}
	return repository.Group{
		LevelUpChanges:       levelUpChanges,
		Activity:             activity,
		Account:              accounts,
		AccountInventory:     &memoryAccountInventoryStore{accountInventory},
		Character:            characters,
		Inventory:            inventory,
		Equipment:            equipment,
		Pet:                  pets,
		Quest:                quests,
		Skill:                skills,
		DungeonPermission:    dungeonPermissions,
		PacketTemplate:       db.NewMemoryStore(repository.PacketTemplateKey, repository.ClonePacketTemplate),
		Settings:             settings,
		Mailbox:              mailboxes,
		CharacterCreate:      &memoryCharacterCreationUnitOfWork{sharedMu: aggregateTxMu},
		CharacterItems:       &memoryCharacterItemUnitOfWork{sharedMu: aggregateTxMu, inventory: inventory, equipment: equipment},
		CharacterTrade:       &memoryCharacterTradeUnitOfWork{account: accounts, activity: activity, sharedMu: aggregateTxMu, character: characters, inventory: inventory, accountInventory: accountInventory, settings: settings, quests: quests, mailbox: mailboxes},
		CharacterPets:        &memoryCharacterPetUnitOfWork{sharedMu: aggregateTxMu, inventory: inventory, equipment: equipment, pets: pets},
		AccountItems:         &memoryAccountCharacterItemUnitOfWork{sharedMu: aggregateTxMu, accountInventory: accountInventory, inventory: inventory},
		CharacterAssets:      &memoryCharacterAssetUnitOfWork{levelUpChanges: levelUpChanges, activity: activity, sharedMu: aggregateTxMu, character: characters, inventory: inventory, equipment: equipment, quests: quests},
		MailboxAssets:        &memoryMailboxAssetUnitOfWork{activity: activity, sharedMu: aggregateTxMu, accountInventory: accountInventory, account: accounts, character: characters, inventory: inventory, mailbox: mailboxes},
		AccountAssets:        &memoryAccountCharacterAssetUnitOfWork{activity: activity, skills: skills, sharedMu: aggregateTxMu, account: accounts, accountInventory: accountInventory, character: characters, inventory: inventory, equipment: equipment, pet: pets, mailbox: mailboxes},
		RentalAssets:         &memoryRentalAssetUnitOfWork{activity: activity, sharedMu: aggregateTxMu, account: accounts, character: characters, inventory: inventory, equipment: equipment},
		CeraShopAssets:       &memoryCeraShopAssetUnitOfWork{sharedMu: aggregateTxMu, account: accounts, character: characters, inventory: inventory, equipment: equipment, settings: settings, pet: pets, skills: skills},
		CharacterSkills:      &memoryCharacterSkillUnitOfWork{sharedMu: aggregateTxMu, skills: skills},
		CharacterProgression: &memoryCharacterProgressionUnitOfWork{levelUpChanges: levelUpChanges, sharedMu: aggregateTxMu, character: characters, skills: skills},
		QuestMaterialPlan:    &memoryQuestMaterialPreparation{mu: aggregateTxMu, quests: quests, settings: settings},
		CharacterSettlement:  &memoryCharacterSettlementUnitOfWork{activity: activity, sharedMu: aggregateTxMu, settings: settings, account: accounts, accountInventory: accountInventory, character: characters, quests: quests, inventory: inventory, equipment: equipment, skills: skills, mailbox: mailboxes, pets: pets},
		SemesterClear:        &memorySemesterClearUnitOfWork{sharedMu: aggregateTxMu, character: characters, quest: quests, settings: settings},
		Guild:                &memoryGuildUnitOfWork{sharedMu: aggregateTxMu, character: characters, settings: settings, inventory: inventory},
	}
}
