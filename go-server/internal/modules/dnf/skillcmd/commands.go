// 本文件把 op331/op332 技能指令自定义落库，并把已保存的指令投影给技能信息包。
//
// 现场证据（HK dnf90.out 2026-09-25 18:16–18:19，角色 14 / dnf:10013 连续 8 次）：
// 每一次 op331 都只走到 `skill_command_customizing ... response_allowed=false ...
// success ACK is blocked`，既没有落库也没有回包，玩家看到的就是"指令改了不生效"。
//
// 参考实现（86JP/A21 `Network/Handlers/SkillHandler.cs`）：
//   - `Handle_CHANGE_SKILL_COMMAND`：先回 `0x01 + 原样回显请求体`（class1/0x014B），
//     再把每个技能的指令字节按技能号写库；
//   - `Handle_RESET_ALL_SKILL_COMMANDS`（op332）：回 `0x01` 并清空全部指令。
//
// 存储复用既有 settings 家族（`dnf_settings` / `dnf_setting_values`），不新增表：
// 普通树 0 保留 command_<id>。各频道的树 1 使用 t1_command_<id>，值为指令字节的十六进制。
package skillcmd

import (
	"context"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

// SkillCommandScope 是单个角色技能指令配置的 settings scope。
func SkillCommandScope(characterID string) string {
	return "character:" + strings.TrimSpace(characterID) + ":skill_commands"
}

func PVPSkillCommandScope(characterID string) string {
	return "character:" + strings.TrimSpace(characterID) + ":pvp_skill_commands_v1"
}

func SkillCommandPrefix(tree int) string {
	if tree == 1 {
		return "t1_command_"
	}
	return "command_"
}

func parseSkillCommandKey(key string) (int, uint16, bool) {
	for tree := 0; tree < 2; tree++ {
		if raw, ok := strings.CutPrefix(key, SkillCommandPrefix(tree)); ok {
			id, err := strconv.ParseUint(raw, 10, 16)
			return tree, uint16(id), err == nil
		}
	}
	return 0, 0, false
}

type SkillCommandsByTree map[int]map[uint16][]byte

type SkillCommandSettings struct {
	CharacterID string
	Commands    map[uint16][]byte // 树 0 兼容视图
	Trees       SkillCommandsByTree
	UpdatedAt   time.Time
}

// LoadSkillCommands 读取角色已保存的技能指令；没有记录时返回 found=false。
// 传 nil settings 仓储时返回 found=false 而不是错误：技能信息投影必须能在
// 内存仓储/裁剪过的测试仓储下继续工作。
func LoadSkillCommands(ctx context.Context, repos dnfrepo.Group, characterID string) (SkillCommandSettings, bool, error) {
	characterID = strings.TrimSpace(characterID)
	if characterID == "" || repos.Settings == nil {
		return SkillCommandSettings{}, false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	record, found, err := repos.Settings.Load(ctx, SkillCommandScope(characterID))
	if err != nil || !found {
		return SkillCommandSettings{}, false, err
	}
	commands := SkillCommandsByTree{0: {}, 1: {}}
	for key, value := range record.Values {
		tree, skillID, ok := parseSkillCommandKey(key)
		if !ok {
			continue
		}
		decoded, err := hex.DecodeString(strings.TrimSpace(value))
		if err != nil || len(decoded) == 0 {
			continue
		}
		commands[tree][skillID] = decoded
	}
	return SkillCommandSettings{
		CharacterID: characterID,
		Commands:    commands[0],
		Trees:       commands,
		UpdatedAt:   record.UpdatedAt,
	}, true, nil
}

// SkillCommandMutationResult 描述一次指令自定义/清空的结果。
type SkillCommandMutationResult struct {
	CharacterID string
	Applied     []SkillCommandRecord
	Total       int
	Cleared     int
}

// op331/332 都不带页码。和切页共用角色事务，让读取的活动页和指令写入一致。
func (o *Owner) ApplySkillCommands(ctx context.Context, cmd Command) (SkillCommandMutationResult, error) {
	if len(cmd.SkillCommandRecords) == 0 {
		return SkillCommandMutationResult{}, ErrSkillCommandEmpty
	}
	return o.mutateSkillCommands(ctx, cmd, false)
}

func (o *Owner) ClearSkillCommands(ctx context.Context, cmd Command) (SkillCommandMutationResult, error) {
	return o.mutateSkillCommands(ctx, cmd, true)
}

func (o *Owner) mutateSkillCommands(ctx context.Context, cmd Command, clearPage bool) (SkillCommandMutationResult, error) {
	if o == nil || o.skills == nil || o.characters == nil {
		return SkillCommandMutationResult{}, ErrOwnerUnavailable
	}
	if o.settings == nil {
		return SkillCommandMutationResult{}, ErrSkillCommandStorageUnavailable
	}
	if cmd.SelectedCharacterID == 0 {
		return SkillCommandMutationResult{}, ErrCharacterRequired
	}
	id := strconv.FormatUint(uint64(cmd.SelectedCharacterID), 10)
	if o.settlement == nil {
		return o.updateCommandPage(ctx, cmd, id, clearPage)
	}
	var result SkillCommandMutationResult
	err := o.settlement.WithinCharacterSettlement(ctx, id, func(tx dnfrepo.Group) error {
		owner, err := NewOwner(tx)
		if err != nil {
			return err
		}
		if owner.settings == nil {
			return ErrSkillCommandStorageUnavailable
		}
		result, err = owner.updateCommandPage(ctx, cmd, id, clearPage)
		return err
	})
	if err != nil {
		return SkillCommandMutationResult{}, err
	}
	return result, nil
}

func (o *Owner) updateCommandPage(ctx context.Context, cmd Command, characterID string, clearPage bool) (SkillCommandMutationResult, error) {
	character, ok, err := o.characters.Load(ctx, characterID)
	if err != nil {
		return SkillCommandMutationResult{}, err
	}
	if !ok {
		return SkillCommandMutationResult{}, ErrCharacterNotFound
	}
	if accountID := strings.TrimSpace(cmd.AccountID); accountID != "" && accountID != strings.TrimSpace(character.AccountID) {
		return SkillCommandMutationResult{}, ErrCharacterOwner
	}
	record, ok, err := o.skills.Load(ctx, characterID)
	if err != nil {
		return SkillCommandMutationResult{}, err
	}
	if !ok {
		return SkillCommandMutationResult{}, ErrSkillPointLedger
	}
	active := dnfrepo.ActiveSkillTree(record)
	settings, found, err := o.loadSkillCommandSettings(ctx, characterID)
	if err != nil {
		return SkillCommandMutationResult{}, err
	}
	if !found {
		settings = dnfrepo.SettingsRecord{Scope: SkillCommandScope(characterID)}
	}
	settings = dnfrepo.CloneSettings(settings)
	if settings.Values == nil {
		settings.Values = map[string]string{}
	}
	result := SkillCommandMutationResult{CharacterID: characterID}
	if clearPage {
		settings.Values["source"] = "current_exe_op332_skill_command_all_default"
	} else {
		// 原生客户端整批提交两页已学技能。只修改当前页，不能从另一页覆盖同名技能。
		for _, entry := range cmd.SkillCommandRecords {
			id := int64(entry.SkillID)
			if record.Skills[id].Level <= 0 && (!record.Trees.Expanded || record.Trees.Other.Skills[id].Level <= 0) {
				return SkillCommandMutationResult{}, fmt.Errorf("%w: skill=%d", ErrSkillCommandUnlearned, entry.SkillID)
			}
			if err := validateSkillCommandBytes(entry.CommandBytes); err != nil {
				return SkillCommandMutationResult{}, err
			}
			key := SkillCommandPrefix(active) + strconv.FormatUint(uint64(entry.SkillID), 10)
			if len(entry.CommandBytes) == 0 {
				delete(settings.Values, key)
			} else {
				settings.Values[key] = hex.EncodeToString(entry.CommandBytes)
			}
			result.Applied = append(result.Applied, SkillCommandRecord{SkillID: entry.SkillID, CommandBytes: append([]byte(nil), entry.CommandBytes...)})
		}
		settings.Values["source"] = "current_exe_op331_skill_command_customizing"
	}
	for key := range settings.Values {
		tree, _, ok := parseSkillCommandKey(key)
		if !ok {
			continue
		}
		if clearPage && tree == active {
			delete(settings.Values, key)
			result.Cleared++
		} else {
			result.Total++
		}
	}
	settings.Values["command_count"] = strconv.Itoa(result.Total)
	if err := o.saveSkillCommandSettings(ctx, settings); err != nil {
		return SkillCommandMutationResult{}, err
	}
	return result, nil
}

func (o *Owner) loadSkillCommandSettings(ctx context.Context, characterID string) (dnfrepo.SettingsRecord, bool, error) {
	record, found, err := o.settings.Load(ctx, SkillCommandScope(characterID))
	if err != nil || !found {
		return dnfrepo.SettingsRecord{}, false, err
	}
	return record, true, nil
}

func (o *Owner) saveSkillCommandSettings(ctx context.Context, record dnfrepo.SettingsRecord) error {
	record.UpdatedAt = time.Now().UTC()
	if record.Values == nil {
		record.Values = map[string]string{}
	}
	record.Values["updated_at"] = record.UpdatedAt.Format(time.RFC3339Nano)
	return o.settings.Save(ctx, record)
}

// validateSkillCommandBytes bounds one skill's command vector. The live current
// EXE writes a short direction/attack key sequence (observed lengths 1..5); the
// bound only has to stop a malformed length byte from growing the settings row
// without limit.
func validateSkillCommandBytes(command []byte) error {
	if len(command) > maxSkillCommandBytes {
		return fmt.Errorf("%w: len=%d max=%d", ErrSkillCommandTooLong, len(command), maxSkillCommandBytes)
	}
	return nil
}

// SortedSkillCommandIDs is a deterministic view for logging and tests.
func SortedSkillCommandIDs(commands map[uint16][]byte) []uint16 {
	ids := make([]uint16, 0, len(commands))
	for skillID := range commands {
		ids = append(ids, skillID)
	}
	sort.Slice(ids, func(left, right int) bool { return ids[left] < ids[right] })
	return ids
}
