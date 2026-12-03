package dnfbridge

// Return only fixed categories; repository errors can contain private data.
func currentEmpireRosterRejection(err error) string {
	if err == nil {
		return "none"
	}
	switch err.Error() {
	case "帝国竞技场角色列表已变更，请重新获取后设置队员":
		return "changed_roster"
	case "帝国竞技场队员等级不足":
		return "level"
	case "帝国竞技场队员不存在、已删除或不属当前账号":
		return "ownership"
	case "帝国竞技场账号不存在":
		return "account_missing"
	case "帝国竞技场账号日账本不完整", "帝国竞技场日账本时间超前", "帝国竞技场账号账本长度无效", "帝国竞技场账号账本存在尾随内容", "帝国竞技场挑战名单缺少凭据":
		return "day_ledger"
	default:
		return "other"
	}
}

// Return only fixed categories; repository errors can contain private data.
func currentEmpireEntryStage(stage string) string {
	switch stage {
	case "请求和会话":
		return "entry_session"
	case "账号付费模式和已注册队伍":
		return "entry_roster_mode"
	case "逐角色属性、装备、技能和宠物":
		return "entry_characters"
	case "备用角色完整创建正文":
		return "entry_wire"
	case "双角色独立选项":
		return "entry_options"
	case "双角色技能指令和Buff换装":
		return "entry_skill_state"
	case "今日地图、机制对象和入场发包预检":
		return "entry_layout"
	case "地图准备后的角色选项和技能资料复核":
		return "entry_recheck"
	case "日计划快照和金币事务":
		return "entry_fee_commit"
	default:
		return "entry_other"
	}
}

// Return only fixed categories; repository errors can contain private data.
func currentEmpireEntryRejection(err error) string {
	if err == nil {
		return "none"
	}
	if roster := currentEmpireRosterRejection(err); roster != "other" {
		return roster
	}
	switch err.Error() {
	case "帝国竞技场挑战正文或休息室状态无效":
		return "lobby_state"
	case "帝国竞技场已有未结束挑战":
		return "active_battle"
	case "帝国竞技场仅允许单人双角色参加，请先退出普通队伍":
		return "in_party"
	case "帝国竞技场挑战会话已失效", "帝国竞技场准备期间会话已经变化", "帝国竞技场准备技能资料期间会话变化", "帝国竞技场技能资料会话失效":
		return "session_stale"
	case "帝国竞技场当前角色不在休息室":
		return "not_in_lobby"
	case "帝国竞技场注册队伍已变化":
		return "roster_changed"
	case "帝国竞技场重入需要当日已支付的同模式资格":
		return "unpaid_reentry"
	case "帝国竞技场地图准备期间角色设置已变化，请重试", "帝国竞技场准备期间技能指令变化", "帝国竞技场准备期间Buff换装资料变化", "帝国竞技场准备技能资料期间穿戴或宠物变化", "帝国竞技场准备技能资料期间角色变化", "帝国竞技场准备技能资料期间技能页变化":
		return "concurrent_change"
	case "帝国竞技场Buff换装行数越界":
		return "buff_swap_invalid"
	case "帝国竞技场选图与已付费挑战不符或已经进图":
		return "dungeon_mismatch"
	default:
		return "other"
	}
}

// Keep the team-window handshake observable without enabling raw packet logs.
// Only bounded routing/count metadata is retained, never account or error text.
func (s *Service) logEmpireTeamSetupDiagnostic(kind string, fields ...any) {
	if !isEmpireTeamSetupDiagnostic(kind) {
		return
	}
	args := []any{"kind", kind}
	for i := 0; i+1 < len(fields); i += 2 {
		key, ok := fields[i].(string)
		if !ok {
			continue
		}
		switch key {
		case "conn_id", "channel_id", "body_len", "server", "count", "other_servers", "first_selector", "second_selector", "first_server", "second_server", "dungeon_id":
			args = append(args, key, fields[i+1])
		case "stage":
			if value, ok := fields[i+1].(string); ok {
				switch value {
				case "decode", "sent_roster", "session", "selector", "current_member", "lobby_ready", "asset_reservation", "owner", "current_record", "current_town", "register_transaction",
					"entry_session", "entry_roster_mode", "entry_characters", "entry_wire", "entry_options", "entry_skill_state", "entry_layout", "entry_recheck", "entry_fee_commit", "entry_other", "dungeon_select":
					args = append(args, key, value)
				}
			}
		case "rejection":
			if value, ok := fields[i+1].(string); ok {
				switch value {
				case "none", "changed_roster", "level", "ownership", "account_missing", "day_ledger",
					"lobby_state", "active_battle", "in_party", "session_stale", "not_in_lobby", "roster_changed", "unpaid_reentry", "concurrent_change", "buff_swap_invalid", "dungeon_mismatch", "other":
					args = append(args, key, value)
				}
			}
		case "error":
			args = append(args, "failed", fields[i+1] != nil)
		case "reason":
			// These are fixed call-site reasons; arbitrary caller text is omitted.
			if value, ok := fields[i+1].(string); ok {
				switch value {
				case "角色未就绪或请求正文无效", "角色会话已失效", "休息室角色状态尚未完成":
					args = append(args, key, value)
				}
			}
		}
	}
	s.logInfo("dnfbridge empire team setup diagnostic", args...)
}

func isEmpireTeamSetupDiagnostic(kind string) bool {
	switch kind {
	case "帝国竞技场队伍框资料请求已收到", "帝国竞技场队伍框资料请求已忽略",
		"帝国竞技场应组队设置请求打开队伍框", "帝国竞技场休息室角色表尚未就绪",
		"帝国竞技场选择框角色明细未就绪", "帝国竞技场已恢复保存队伍",
		"帝国竞技场队员设置已拒绝，未扣费", "帝国竞技场队员设置已保存",
		"帝国竞技场挑战请求未入场，本次未扣费", "帝国竞技场进图请求已拒绝":
		return true
	default:
		return false
	}
}
