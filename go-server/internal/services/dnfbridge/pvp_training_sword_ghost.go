package dnfbridge

import (
	"context"
	"strconv"

	dnfquest "longheng.io/server/internal/modules/dnf/quest"
	repo "longheng.io/server/internal/modules/dnf/repository"
)

func (s *Service) completeSwordGhostPVPPractice(member *currentPVPMember) error {
	session := member.session
	repos, ok := s.repositoryGroup()
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	catalog, err := s.loadQuestCatalog(ctx)
	if err != nil {
		return err
	}
	if !catalog.SwordGhostEnabled() {
		return nil
	}
	owner, err := dnfquest.NewOwner(repos)
	if err != nil {
		return err
	}
	allocate := func(inventory *repo.InventoryRecord, request dnfquest.FinishItemGrantRequest) ([]dnfquest.FinishCommittedItem, error) {
		_, items, err := s.currentQuestFinishResources(ctx)
		if err != nil {
			return nil, err
		}
		return currentQuestFinishItemAllocator(items)(inventory, request)
	}
	result, err := owner.ApplySwordGhostPVPPractice(ctx, catalog, session.accountID,
		strconv.Itoa(int(member.characterID)), s.gameplayNow(), allocate)
	if err != nil {
		s.logGameEvent(session, "剑影风铃任务进度提交失败", "角色", member.characterID, "原因", err)
		return nil
	}
	if len(result.Ready) == 0 {
		return nil
	}
	if result.Book.ItemID != 0 {
		if err := s.sendCurrentPVPTrainingBook(session, result.Book); err != nil {
			return err
		}
	}
	s.logGameEvent(session, "剑影完成风铃修炼进出房条件", "角色", member.characterID, "任务", result.Ready)
	return s.sendCurrentActiveQuestSnapshotFromCommittedQuest(session, result.Quests, "剑影风铃修炼房返场")
}
