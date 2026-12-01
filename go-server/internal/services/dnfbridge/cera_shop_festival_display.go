package dnfbridge

// 多买多送（2018 春节等）显示层：
//   1) 本次购买达到档位的赠礼要写进 class1/op64 购买回包的 bonus 行，
//      客户端结果窗才会列出赠品；只发邮件客户端不画。
//   2) 账号累计购买套数用 class0/0x040B（u32）推送，登录与购买后各一次。

import (
	"context"
	"encoding/binary"
	"strings"

	"longheng.io/server/internal/modules/dnf/festival"
)

const currentPrivateFestivalBuyCountOpcode uint16 = 0x040B

func festivalAwardBonusItems(awards []festival.Award) []currentCeraShopBonusItem {
	out := make([]currentCeraShopBonusItem, 0, len(awards))
	for _, a := range awards {
		if a.Reward.Item == 0 || a.Reward.Count == 0 {
			continue
		}
		out = append(out, currentCeraShopBonusItem{ItemID: a.Reward.Item, Count: a.Reward.Count})
	}
	return out
}

func (s *Service) sendPrivateFestivalBuyCount(session *gameSession, count uint32) error {
	body := make([]byte, 4)
	binary.LittleEndian.PutUint32(body, count)
	return s.sendGameUpperRawClass(session, currentPrivateFestivalBuyCountOpcode, body, 0)
}

// privateFestivalAccountBuyCount 读账号累计购买套数（取所有活动期的最大值），
// 用于登录/打开活动日历时的计数包；失败按 0 处理，不影响主流程。
func (s *Service) privateFestivalAccountBuyCount(session *gameSession) uint32 {
	ctx := context.Background()
	repos, ok := s.repositoryGroup()
	if !ok {
		return 0
	}
	accountID := strings.TrimSpace(s.accountIDForSession(session))
	if accountID == "" {
		return 0
	}
	a, found, err := repos.Account.Load(ctx, accountID)
	if err != nil || !found {
		return 0
	}
	st, err := festival.Load(a.Metadata[festival.MetadataKey])
	if err != nil {
		return 0
	}
	var max uint32
	for _, n := range st.Counts {
		if n > max {
			max = n
		}
	}
	return max
}
