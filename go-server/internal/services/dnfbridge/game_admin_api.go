package dnfbridge

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"longheng.io/server/internal/modules/dnf/adminapi"
	"longheng.io/server/internal/modules/dnf/moderation"
	"longheng.io/server/internal/modules/dnf/onlineevent"
	"longheng.io/server/internal/modules/dnf/qqbinding"
	"longheng.io/server/internal/modules/dnf/repository"
)

// Only runtime-owned facts and operations belong here. GM pages, credentials,
// campaigns and batch jobs live in the separately deployed GM process.
func (a *accountAPIServer) handleGameAdmin(w http.ResponseWriter, r *http.Request) {
	secret := a.service.options.playerAdminSecret
	if len(secret) < 32 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+secret)) != 1 {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req adminapi.Request
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
	d.DisallowUnknownFields()
	if d.Decode(&req) != nil || d.Decode(new(any)) != io.EOF || req.Version != adminapi.Version {
		http.Error(w, "invalid management request", http.StatusBadRequest)
		return
	}
	out := adminapi.Response{Version: adminapi.Version, OK: true}
	s := a.service
	switch req.Action {
	case "reset_account_password":
		var err error
		if req.PasswordReset == nil {
			err = securityError(400, "invalid_reset", "重置参数无效")
		} else {
			out.PasswordReset, err = a.resetAccountPassword(r.Context(), req.AccountID, *req.PasswordReset)
		}
		if err != nil {
			out.OK = false
			out.ErrorCode, out.Error = "reset_unavailable", "密码重置服务暂不可用"
			var failure *accountSecurityError
			if errors.As(err, &failure) {
				out.ErrorCode, out.Error = failure.code, failure.message
			}
		}
	case "qq_change", "qq_checks", "qq_check_result", "qq_check_due", "qq_settings", "qq_settings_save", "qq_bindings", "qq_complete", "qq_jobs", "qq_ack", "qq_blocked", "ban_targets":
		var err error
		switch req.Action {
		case "qq_change":
			if req.QQChange == nil {
				err = errors.New("missing binding change")
			} else {
				out.QQBinding, err = a.changeQQBinding(r.Context(), *req.QQChange)
				out.QQChanged = err == nil
			}
		case "qq_checks":
			out.QQChecks, err = a.claimQQChecks(r.Context())
		case "qq_check_due":
			err = a.queueQQCheck(r.Context(), req.QQ)
			out.QQChanged = err == nil
		case "qq_check_result":
			if req.QQCheck == nil {
				err = errors.New("missing membership result")
			} else {
				out.QQChanged, err = a.finishQQCheck(r.Context(), *req.QQCheck)
			}
		case "ban_targets":
			out.BanTargets, err = a.banTargets(r.Context(), a.db, req.AccountID)
		case "qq_jobs":
			out.QQActions, err = a.claimQQActions(r.Context())
		case "qq_ack":
			if req.QQAck == nil {
				err = errors.New("missing acknowledgement")
			} else {
				err = a.ackQQAction(r.Context(), *req.QQAck)
			}
		case "qq_blocked":
			out.QQBlocked, err = a.qqBlacklisted(r.Context(), req.QQ)
		case "qq_settings":
			out.QQSettings, err = a.qqSettings(r.Context())
		case "qq_settings_save":
			if req.QQSettings == nil {
				err = errors.New("missing settings")
			} else {
				out.QQSettings, err = a.saveQQSettings(r.Context(), *req.QQSettings)
			}
		case "qq_bindings":
			q := qqbinding.Query{}
			if req.QQQuery != nil {
				q = *req.QQQuery
			}
			out.QQBindings, err = a.queryQQBindings(r.Context(), q)
		case "qq_complete":
			if req.QQComplete == nil {
				err = errors.New("missing binding")
			} else {
				out.QQBinding, err = a.completeQQBinding(r.Context(), *req.QQComplete)
			}
		}
		if err != nil {
			out.OK = false
			out.Error = "绑定服务暂不可用"
			if !strings.Contains(err.Error(), "Error ") && !strings.Contains(err.Error(), "sql:") {
				out.Error = err.Error()
			}
		}

	case "clear_stats", "moderation_accounts", "bans", "change_ban":
		var err error
		if req.Action == "change_ban" {
			if req.BanChange == nil {
				err = errors.New("invalid ban request")
			} else {
				out.Ban, err = a.changeBan(r.Context(), *req.BanChange)
			}
		} else {
			q := moderation.Query{}
			if req.ModerationQuery != nil {
				q = *req.ModerationQuery
			}
			switch req.Action {
			case "bans":
				out.Bans, err = a.moderationBans(r.Context(), q)
			case "moderation_accounts":
				out.ModerationAccounts, err = a.moderationAccounts(r.Context(), q)
			case "clear_stats":
				group, _ := s.repositoryGroup()
				reader, ok := group.Character.(repository.ClearHistoryReader)
				if !ok {
					err = errors.New("clear history unavailable")
				} else {
					var page moderation.ClearPage
					page, err = reader.QueryClears(r.Context(), q)
					out.Clears = &page
				}
			}
		}
		if err != nil {
			out.OK = false
			out.Error = moderationError(err)
		}

	case "character_edit_status":
		if req.Revision != 0 || len(req.Changes) != 0 || req.ListType != 0 || req.Slot != 0 || req.Stack != nil {
			out.OK = false
			out.Error = "invalid character edit status request"
			break
		}
		var err error
		out.CharacterEdit, err = s.administrativeCharacterEditStatus(req.AccountID, req.CharacterID)
		if err != nil {
			out.OK = false
			out.Error = err.Error()
		}
	case "account_edit_status":
		if req.CharacterID != 0 || req.Revision != 0 || len(req.Changes) != 0 || req.ListType != 0 || req.Slot != 0 || req.Stack != nil {
			out.OK = false
			out.Error = "invalid account edit status request"
			break
		}
		var err error
		out.AccountEdit, err = s.administrativeAccountEditStatus(req.AccountID)
		if err != nil {
			out.OK = false
			out.Error = err.Error()
		}

	case "account_hotkey_mode":
		if req.CharacterID != 0 || req.Revision != 0 || len(req.Changes) != 0 || req.ListType != 0 || req.Slot != 0 || req.Stack != nil {
			out.OK = false
			out.Error = "invalid account hotkey mode request"
			break
		}
		mode, err := s.adminAccountHotkeyMode(r.Context(), req.AccountID, req.HotkeyMode)
		if err != nil {
			out.OK = false
			out.Error = err.Error()
			break
		}
		out.HotkeyMode = mode
	case "online_snapshot":
		if req.CharacterID != 0 || req.Revision != 0 || len(req.Changes) != 0 || req.ListType != 0 || req.Slot != 0 || req.Stack != nil {
			out.OK = false
			out.Error = "invalid online snapshot request"
			break
		}
		var err error
		out.OnlineSnapshot, err = s.administrativeOnlineSnapshot()
		if err != nil {
			out.OK = false
			out.Error = "online session snapshot unavailable"
		}
	case "activity_rank", "activity_rank_settle", "activity_rank_rewards":
		s.handleActivityRankAdmin(r.Context(), req, &out)
	case "account_activity", "account_activity_events":
		repos, ok := s.repositoryGroup()
		if !ok || repos.Activity == nil || req.ActivityQuery == nil {
			out.OK = false
			out.Error = "账号统计查询参数或仓储不可用"
			break
		}
		if err := req.ActivityQuery.Validate(); err != nil {
			out.OK = false
			out.Error = "账号统计查询范围无效"
			break
		}
		if req.Action == "account_activity" {
			value, err := repos.Activity.Summary(r.Context(), *req.ActivityQuery)
			if err != nil {
				out.OK = false
				out.Error = "账号统计读取失败"
			} else {
				out.ActivitySummary = &value
				gold, goldErr := repository.SummarizeActivityGold(value.Metrics)
				if goldErr != nil {
					out.OK = false
					out.Error = "金币统计合计无效"
					break
				}
				out.GoldSummary = &gold
				out.CharacterGold = map[string]repository.ActivityGoldSummary{}
				for _, ch := range value.Characters {
					v, err := repository.SummarizeActivityGold(ch.Metrics)
					if err != nil {
						out.OK = false
						out.Error = "角色金币统计合计无效"
						break
					}
					out.CharacterGold[ch.CharacterID] = v
				}
			}
		} else {
			value, err := repos.Activity.Events(r.Context(), *req.ActivityQuery)
			if err != nil {
				out.OK = false
				out.Error = "账号统计明细读取失败"
			} else {
				out.ActivityEvents = value
			}
		}
	case "online":
		if req.CharacterID == 0 {
			out.OK = false
			out.Error = "character required"
			break
		}
		_, out.Online = s.onlineGameSession(req.CharacterID)
	case adminapi.ActionNotifyMailbox:
		if req.CharacterID == 0 {
			out.OK = false
			out.Error = "character required"
			break
		}
		var err error
		out.Online, err = s.queueMailboxAlarmForOnlineRecipient(req.CharacterID)
		if err != nil {
			s.logWarn("dnfbridge admin mailbox notification deferred",
				"char_id", req.CharacterID,
				"error", err)
			out.OK = false
			out.Error = "mailbox notification unavailable"
		}
	case adminapi.ActionBroadcastNotice:
		var err error
		out.BroadcastNotice, err = s.administrativeBroadcastNotice(r.Context(), req.BroadcastNotice)
		if err != nil {
			out.OK = false
			out.ErrorCode, out.Error = broadcastNoticeError(err)
		}
	case "catalog":
		var err error
		out.PremiumTypes, err = s.currentGMAdministrativePremiumTypes()
		if err != nil {
			out.OK = false
			out.Error = "premium catalog unavailable"
			break
		}
		catalog, err := s.currentPremiumCatalog()
		if err != nil {
			out.OK = false
			out.Error = "crystal catalog unavailable"
			break
		}
		out.CrystalCubeItemIDs = catalog.crystalCubeIDs
	case "activities", "save_activities":
		if s.activityControls == nil {
			out.OK = false
			out.Error = "activities unavailable"
			break
		}
		snapshot := s.activityControls.Snapshot()
		if req.Action == "save_activities" {
			var err error
			snapshot, err = s.activityControls.Save(r.Context(), req.Revision, req.Changes)
			if err != nil {
				out.OK = false
				out.Error = activitySaveErrorPrompt(err)
				break
			}
			s.logInfo("game-admin-activities-saved", "revision", snapshot.Revision)
		}
		out.Activities = &snapshot
	case "encode_stack":
		if req.Stack == nil || req.Slot < 0 || req.Stack.ItemID <= 0 || req.Stack.Count <= 0 {
			out.OK = false
			out.Error = "invalid stack"
			break
		}
		entry := currentItemListEntryFromStack(req.ListType, req.Slot, *req.Stack)
		out.StackRow = append([]byte(nil), entry.data[:]...)
	default:
		out.OK = false
		out.Error = "unknown operation"
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// Storage failures remain generic even when they wrap an operator sentinel.
func activitySaveErrorPrompt(err error) string {
	switch {
	case errors.Is(err, onlineevent.ErrControlPersist):
		return "保存活动设置失败，请稍后重试或查看服务端日志"
	case errors.Is(err, onlineevent.ErrControlRevisionStale):
		return "活动设置已更新，请刷新后重试"
	case errors.Is(err, onlineevent.ErrControlSelectionInvalid):
		return "请选择要修改的活动后重试"
	case errors.Is(err, onlineevent.ErrControlUnsupported):
		return "所选活动当前服务端不支持，请刷新后重试"
	case errors.Is(err, onlineevent.ErrControlDuplicate):
		return "同一活动重复提交，请刷新后重试"
	case errors.Is(err, onlineevent.ErrControlRevisionExhausted):
		return "活动设置版本号已用尽，无法继续保存，请联系管理员检查服务端配置"
	default:
		return "保存活动设置失败，请稍后重试或查看服务端日志"
	}
}
