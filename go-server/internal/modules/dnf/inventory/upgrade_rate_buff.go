// 「强化/增幅成功率 buff 药水」的服务端记账与成功率加成。
//
// 运维需求（2026-09-29）：「强化的奥秘 增幅秘药 使用正常 在pvf写入参数 也在服务器加入
// 字段 增加的成功率为**乘算的百分之10**增加」，并由上游确认为
// **`newRate = oldRate × 1.1`**（乘算，不是加 10 个百分点）。
//
// # 为什么需要"记账"
//
// 这一族药水在 PVF 里是 `[stackable type] [item upgrad buff usual upgrade]`（强化）
// / `[item upgrad buff amplify upgrade]`（增幅），效果由 `[stat change duration]` 描述
// 角色账本同时用于 op50 掷点和 class0/op174 的道具图标与剩余时间。
//
// op50 请求体里没有任何 buff 字段（线上 62/62 条 op50 都是 16+nameLen 字节，没有尾随
// 数据；`ticket=-1` 同理），所以唯一可行的口径是：**op44 使用药水时记账，op50 掷点前读账**。
//
// # 存在哪里
//
// 角色记录的 `Stats` 映射（`dnf_character_stats` 的"额外键"）：
//
//	upgrade_rate_buff_reinforce_until_unix    强化 buff 到期时间（Unix 秒）
//	upgrade_rate_buff_reinforce_bonus         强化 buff 的十万分比加成（10000 = ×1.1）
//	upgrade_rate_buff_reinforce_item_id       强化 buff 来自哪件药水（取证用）
//	upgrade_rate_buff_amplify_*           增幅侧同形三键
//
// 每个来源另存 _source_<itemID>_bonus、_until_unix、_until_ms。旧记录只有秒字段时按原截止点恢复。
//
// 为什么不是新表/新 scope：op44 的"消耗药水"与 op50 的"读 buff"都要同一条记录，
// 而 `Upgrade` 本来就已经 `o.characters.Load` 拿这条记录（金币就在同一个 Stats 里）。
// 记账发生在**同一个角色资产事务**里（`UseStackable` 对这几件道具改用
// `withinCharacterAssetTransaction`），所以"药水被扣掉"与"buff 被记上"要么一起成立、
// 要么一起不成立 —— 不会出现"扣了药水没有 buff"或"白送 buff"。
//
// # 叠加规则（同模式只取一件，取最高）
//
// 当前已确认药水缺省加成为10000，显式PVF值优先，所以"取最高"与"取最新"在当前
// 数据下不可区分；实现按更保守的**同模式取最高有效加成，各来源独立到期**（`max`），因此
// 「强化的奥秘 + 强化秘药」不会叠成 ×1.21。厂商参考里**没有**这族药水的任何实现
// （C# `ItemUpgradeConsumableResolver` 只认券/便携/随机附魔三族），所以这条规则是
// 按上游"厂商无参考就只取最高的一件"的指示定的，不是抄来的。
//
// 强化 buff 与增幅 buff 分属两个键、互不影响：强化 buff 永远不会加成增幅掷点，反之亦然。
//
// # 开关
//
//	DNFBRIDGE_UPGRADE_SUCCESS_BOOST
//	  未设置 / 空        = 默认档：加成值取 PVF `[upgrade prob increase]`（字段缺省时，两类已确认Buff采用10000 ⇒ ×1.1）。
//	  数字（如 `1.1`）    = 运营覆盖：所有模式的加成强制用这个**乘数**（1.1 = ×1.1）。
//	                       写成 `1.0` / `1` / `off` / `none` / `legacy` / `0` = **不加成**
//	                       （= 逐字节回到改动前：药水照旧只被消耗）。
//	  其它无法解析的值    = 默认档（绝不静默变成"不加成"）。
//
// 乘算实现只有一处（`applyUpgradeSuccessMultiplier`）：`weight * (100000+bonus)/100000`。
// 若上游要把口径改成"加 10 个百分点"，只需把该函数里的乘法那**一行**换成加法
// （见该函数注释，以及测试 TestApplyUpgradeSuccessMultiplierMultipliesAndCaps）。
package inventory

import (
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

const (
	// UpgradeRateBuffBoostEnv 是运营覆盖成功率高加成的环境变量名。
	UpgradeRateBuffBoostEnv = "DNFBRIDGE_UPGRADE_SUCCESS_BOOST"

	// upgradeRateBuffUntilKeyPrefix / bonus / item 三键按模式拼后缀。
	upgradeRateBuffUntilKeyPrefix = "upgrade_rate_buff_"
	upgradeRateBuffBonusSuffix    = "_bonus"
	upgradeRateBuffItemSuffix     = "_item_id"
	upgradeRateBuffUntilSuffix    = "_until_unix"

	// upgradeRateBuffReinforceMode / amplify 是这条账本支持的两个模式（只有这两条
	// 强化/增幅路径会读它；掉落、附魔、锻造、净化一概不读）。
	upgradeRateBuffReinforceMode = "reinforce"
	upgradeRateBuffAmplifyMode   = "amplify"

	// upgradeRateBuffNoBoost 是"加成被显式关掉"的哨兵值（与"没记账"= 0 区分）。
	upgradeRateBuffNoBoost = -1
)

// upgradeRateBuffKeys 返回某个模式的三键名。
func upgradeRateBuffKeys(mode string) (untilKey, bonusKey, itemKey string, ok bool) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case upgradeRateBuffReinforceMode:
		mode = upgradeRateBuffReinforceMode
	case upgradeRateBuffAmplifyMode:
		mode = upgradeRateBuffAmplifyMode
	default:
		return "", "", "", false
	}
	base := upgradeRateBuffUntilKeyPrefix + mode
	return base + upgradeRateBuffUntilSuffix, base + upgradeRateBuffBonusSuffix, base + upgradeRateBuffItemSuffix, true
}

// upgradeRateBuffBoostOverride 解析 DNFBRIDGE_UPGRADE_SUCCESS_BOOST。
//
// 返回 (bonusWeight, override)：
//
//	override=false          = 没设置/空/无法解析 ⇒ 用 PVF 的值（默认档）
//	override=true, bonus<0  = 显式关掉加成（`1` / `off` / …）
//	override=true, bonus>=0 = 用这个十万分比加成（`1.1` → 10000）
func upgradeRateBuffBoostOverride() (int, bool) {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(UpgradeRateBuffBoostEnv)))
	if raw == "" {
		return 0, false
	}
	switch raw {
	case "off", "none", "legacy", "disabled":
		return upgradeRateBuffNoBoost, true
	}
	factor, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, false
	}
	if factor <= 1 {
		return upgradeRateBuffNoBoost, true
	}
	bonus := int((factor - 1) * float64(upgradeSuccessWeightScale))
	if bonus <= 0 {
		return upgradeRateBuffNoBoost, true
	}
	return bonus, true
}

// upgradeRateBuffPVFBonus 把解析器给出的 PVF 加成归一化：只有正数才算加成。
func upgradeRateBuffPVFBonus(resolution alignedcmd.UpgradeRateBuffResolution) int {
	if resolution.BonusWeight > 0 {
		return resolution.BonusWeight
	}
	return upgradeRateBuffNoBoost
}

// upgradeRateBuffApplyBonus 按开关决定这次"记账"要写下的加成值。
func upgradeRateBuffApplyBonus(resolution alignedcmd.UpgradeRateBuffResolution) int {
	if bonus, override := upgradeRateBuffBoostOverride(); override {
		return bonus
	}
	return upgradeRateBuffPVFBonus(resolution)
}

// recordUpgradeRateBuff 把一次药水使用记进角色 Stats（会在调用方的事务里落库）。
//
// 同模式只保留**最高**的加成（max），到期时间取"现在 + PVF 持续时间"。
// 显式关掉加成（bonus < 0）时仍然刷新到期时间——客户端那边 buff 图标照样会出现，
// 我们只是不把它算进掷点。
func recordUpgradeRateBuff(character *dnfrepo.CharacterRecord, resolution alignedcmd.UpgradeRateBuffResolution, itemID int64, now time.Time) (int64, int, bool) {
	if character == nil || resolution.DurationMillis <= 0 || itemID <= 0 || itemID > math.MaxUint32 {
		return 0, 0, false
	}
	untilKey, bonusKey, itemKey, ok := upgradeRateBuffKeys(resolution.Mode)
	if !ok {
		return 0, 0, false
	}
	if character.Stats == nil {
		character.Stats = make(map[string]int64)
	}
	base := strings.TrimSuffix(untilKey, upgradeRateBuffUntilSuffix)
	stats := character.Stats
	// Migrate the pre-source ledger before replacing its item_id.
	sources := upgradePotionSources(stats, base)
	if len(sources) == 1 && sources[0].key == base && sources[0].end.After(now) {
		name := "legacy"
		if id := sources[0].item; id != 0 {
			name = strconv.FormatUint(uint64(id), 10)
		}
		key := base + "_source_" + name
		stats[key+upgradeRateBuffUntilSuffix] = stats[untilKey]
		stats[key+upgradeRateBuffBonusSuffix] = stats[bonusKey]
	}
	PruneExpiredUpgradePotions(*character, now)
	source := base + "_source_" + strconv.FormatInt(itemID, 10)
	end := time.UnixMilli(now.UnixMilli() + resolution.DurationMillis)
	stats[source+upgradeRateBuffUntilSuffix] = end.Unix()
	stats[source+"_until_ms"] = end.UnixMilli()
	stats[source+upgradeRateBuffBonusSuffix] = int64(upgradeRateBuffApplyBonus(resolution))
	best, _ := strongestUpgradePotion(upgradePotionSources(stats, base), now)
	stats[untilKey], stats[bonusKey], stats[itemKey] = best.end.Unix(), int64(best.bonus), int64(best.item)
	return best.end.Unix(), max(0, best.bonus), true
}

type upgradePotionSource struct {
	key   string
	item  uint32
	bonus int
	end   time.Time
}

// Read both generations of the ledger. A source named "legacy" written by
// older servers can lack an item identity. It still participates in rolls.
func upgradePotionSources(stats map[string]int64, base string) []upgradePotionSource {
	var sources []upgradePotionSource
	prefix := base + "_source_"
	for key, unix := range stats {
		if !strings.HasPrefix(key, prefix) || !strings.HasSuffix(key, upgradeRateBuffUntilSuffix) {
			continue
		}
		source := strings.TrimSuffix(key, upgradeRateBuffUntilSuffix)
		id, err := strconv.ParseUint(strings.TrimPrefix(source, prefix), 10, 32)
		if err != nil {
			id = 0
		}
		end := time.Unix(unix, 0)
		if ms, ok := stats[source+"_until_ms"]; ok && ms/1000 == unix {
			end = time.UnixMilli(ms)
		}
		sources = append(sources, upgradePotionSource{source, uint32(id), int(stats[source+upgradeRateBuffBonusSuffix]), end})
	}
	if len(sources) == 0 {
		if unix, ok := stats[base+upgradeRateBuffUntilSuffix]; ok {
			id := stats[base+upgradeRateBuffItemSuffix]
			if id < 0 || id > math.MaxUint32 {
				id = 0
			}
			sources = append(sources, upgradePotionSource{base, uint32(id), int(stats[base+upgradeRateBuffBonusSuffix]), time.Unix(unix, 0)})
		}
	}
	return sources
}

func strongestUpgradePotion(sources []upgradePotionSource, now time.Time) (best upgradePotionSource, expired bool) {
	for _, source := range sources {
		if !source.end.After(now) {
			expired = true
			continue
		}
		if best.key == "" || source.bonus > best.bonus || source.bonus == best.bonus &&
			(source.end.After(best.end) || source.end.Equal(best.end) && source.item > best.item) {
			best = source
		}
	}
	return best, expired
}

// UpgradePotionDeadlines returns the effective source per mode and reports
// whether a locked reread is needed to remove expired rows.
func UpgradePotionDeadlines(c dnfrepo.CharacterRecord, now time.Time) (map[uint32]time.Time, bool) {
	var rows map[uint32]time.Time
	var stale bool
	for _, mode := range []string{upgradeRateBuffReinforceMode, upgradeRateBuffAmplifyMode} {
		best, expired := strongestUpgradePotion(upgradePotionSources(c.Stats, upgradeRateBuffUntilKeyPrefix+mode), now)
		stale = stale || expired
		if best.item != 0 {
			if rows == nil {
				rows = make(map[uint32]time.Time, 2)
			}
			rows[best.item] = best.end
		}
	}
	return rows, stale
}

// PruneExpiredUpgradePotions must run on a record loaded inside its character
// transaction. Refresh the compatibility summary from any surviving source.
func PruneExpiredUpgradePotions(c dnfrepo.CharacterRecord, now time.Time) bool {
	changed := false
	for _, mode := range []string{upgradeRateBuffReinforceMode, upgradeRateBuffAmplifyMode} {
		base := upgradeRateBuffUntilKeyPrefix + mode
		sources := upgradePotionSources(c.Stats, base)
		best, expired := strongestUpgradePotion(sources, now)
		if !expired {
			continue
		}
		changed = true
		for _, src := range sources {
			if !src.end.After(now) {
				delete(c.Stats, src.key+upgradeRateBuffUntilSuffix)
				delete(c.Stats, src.key+upgradeRateBuffBonusSuffix)
				delete(c.Stats, src.key+"_until_ms")
			}
		}
		if best.key == "" {
			delete(c.Stats, base+upgradeRateBuffUntilSuffix)
			delete(c.Stats, base+upgradeRateBuffBonusSuffix)
			delete(c.Stats, base+upgradeRateBuffItemSuffix)
		} else {
			c.Stats[base+upgradeRateBuffUntilSuffix] = best.end.Unix()
			c.Stats[base+upgradeRateBuffBonusSuffix] = int64(best.bonus)
			c.Stats[base+upgradeRateBuffItemSuffix] = int64(best.item)
		}
	}
	return changed
}

// Highest active source wins. A short potion cannot borrow a long potion's life.
func upgradeRateBuffActiveBonus(character dnfrepo.CharacterRecord, mode string, now time.Time) (int, int64) {
	untilKey, _, _, ok := upgradeRateBuffKeys(mode)
	if !ok {
		return 0, 0
	}
	best, _ := strongestUpgradePotion(upgradePotionSources(character.Stats, strings.TrimSuffix(untilKey, upgradeRateBuffUntilSuffix)), now)
	if best.key == "" {
		return 0, 0
	}
	until := best.end.Unix()
	bonus := best.bonus
	if bonus <= 0 {
		return 0, until
	}
	bonus = min(upgradeSuccessWeightScale, bonus)
	if override, found := upgradeRateBuffBoostOverride(); found {
		if override <= 0 {
			return 0, until
		}
		bonus = override
	}
	return bonus, until
}
