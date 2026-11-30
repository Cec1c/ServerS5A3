# Wave 3.3 Batch 2: caller audit

Base: f18c68b2. Offline only. No production access, push, PR or deployment.

## Converted

- Inventory (7 sites): dungeon_drop_pickup (requested key), guardian_gem_refresh (warehouse key), item_slot_family_guard (source key), golden_wax (material key), limited_cube (ticket key), experience_item_use (source key), lottery_item (official-24.9 committed reward delta keys; legacy search remains full).
- Quest (6 sites): death_tower and first dungeon_hell_region_quest read (existence), dungeon_cinematic_apc_death (one quest), pvp_fatigue (2670–2678), character_roster_channel_permissions (three catalog IDs), guardian_shield_projection (resolve deck, gather clear-quest IDs, one header read). All owner checks remain. Guardian deck resolution completes before its single quest snapshot; failure remains before any send or write.
- Account (16 sites): account_record_bootstrap (existence), cargo upgrade (account_cargo_level), seria_luck (SeriaLuckMetadataKey), silent_forest_count / silent_forest_entry (dungeon_account_daily_entry_6062_v1), raid_fate_projection (raid_fate_balance_v1 / raid_fate_week_v1 / raid_fate_earned_v1), mileage_shop (MetadataKey), level_aiming (LevelAimingMetadataKey), both level_challenge reads (LevelChallengeMetadataKey), rental_state (rental_lucky_stars), story_digest (AccountStoryDigestViewedLevelMetadataKey), item_space_sync (owner), epic_entry (black-diamond metadata), pvp_total_actors (TotalProgressMetadataKey), current_item_list_account (account_cargo_level / account_cargo_gold).
- Character (3 sites): item_trade_crystal, item_space_sync, raid_fate_projection. Only persisted CharacterID / AccountID are consumed.

## Required semantic boundaries

- dungeon_consumption_receipt: currentDungeonCommittedPickupSlot first checks original destination, then searches the whole matching inventory list and rejects multiple matches. A one-slot result would hide ambiguity.
- fatigue_potion: the same pre-use full inventory is later passed to sendCurrentFatiguePotionUsage -> buildCurrentItemUsageBodies; source-slot-only is not its full downstream contract.
- guardian_gem_projection: currentGuardianGemInspectInventoryMap parses every key and sums all matching coordinates; parse-equivalent noncanonical keys can contribute. Existing InventorySlotKeysReader selects exact Go keys, so canonical-only selection is not equivalent. Warehouse contributes nothing, but a coordinate-aware SQL projection is a separate contract.
- dungeon_hell_region_quest second read: buildCurrentActiveQuestSnapshotBody publishes a full snapshot, not only result.Completions.
- quest_trigger: currentSetTriggerHasLinkedObjectiveEvidence reads Extra.quest_type/main_quest_id and searches every child's Extra. Header-only selected IDs would lose evidence.
- account_honor: table.Resolve consumes HonorExp, not Metadata. Full Load remains.

## Owner-preserving metadata projection

Existing LoadAccountMetadataKeys returns no database owner. Filling AccountRecord.AccountID from the request would silently remove ownership checks. AccountMetadataOwner is a dedicated read-only projection; MySQL returns actual a.account_id plus only exact selected metadata keys in one LEFT JOIN (parent-only for empty keys). Locked/tracked readers and unextended adapters retain full Load and return the actual owner. Bridge adapters are consumed only by pure read helpers; no projection is passed to Save.

## Verification

Targeted Windows Go tests recorded outside the worktree in wave33b-bridge.jsonl and wave33b-mysql.jsonl. TestWave33Batch2NarrowReads covers dispatch without full-Load implementations; owner regression uses a persisted identity different from the requested identity. Linux/real-DB and gameplay validation are not claimed.
