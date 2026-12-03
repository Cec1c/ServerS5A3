package dnfbridge

import (
    "context"
    "encoding/binary"
    "testing"
    "strconv"

    dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

type raidQueryCountingCharacter struct {
    dnfrepo.CharacterRepository
    viewer string
    identities, loads int
}

func (r *raidQueryCountingCharacter) LoadCharacterIdentity(ctx context.Context, id string) (dnfrepo.CharacterIdentity, bool, error) {
    if id == r.viewer { r.identities++ }
    return dnfrepo.LoadCharacterIdentity(ctx, r.CharacterRepository, id)
}

func (r *raidQueryCountingCharacter) Load(ctx context.Context, id string) (dnfrepo.CharacterRecord, bool, error) {
    if id == r.viewer { r.loads++ }
    return r.CharacterRepository.Load(ctx,id)
}

func TestRaidInfoHotRequestReadsViewerIdentityOnce(t *testing.T) {
    s, viewer, _, conn, _, state := prepareApprovedCurrentRaid(t)
    repos, _ := s.repositoryGroup()
    reader := &raidQueryCountingCharacter{CharacterRepository:repos.Character, viewer:strconv.Itoa(int(viewer.selectedCharacterID))}
    repos.Character = reader
    s.repositoryProvider = func() (dnfrepo.Group,bool) { return repos,true }
    req := []byte{1,0,0,0,0}
    binary.LittleEndian.PutUint32(req[1:],state.RaidKey)
    if ok,err := s.handleOnlineRaidCommand(viewer,1359,req); err!=nil || !ok { t.Fatalf("handled=%v err=%v",ok,err) }
    profiles,appearances := currentRaidProfileAndAppearanceFrameCounts(t,conn.write.Bytes())
    frames := splitAllGameServerUpperPackets(t,conn.write.Bytes())
    if len(frames)<2 || frames[0].Header.MsgID!=1359 || frames[1].Header.MsgID!=591 {t.Fatal("missing ACK or roster")}
    t.Logf("viewer identity=%d full=%d 752=%d mode8=%d",reader.identities,reader.loads,profiles,appearances)
    if reader.identities!=1 || reader.loads!=0 || profiles!=0 || appearances!=0 { t.Fail() }
}

