package dnfbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"reflect"
	"testing"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/skillcmd"
)

func isolationRequest(t *testing.T, s *Service, g *gameSession, op uint16, body []byte, success bool) []byte {
	t.Helper()
	conn := g.conn.(*bufferConn)
	conn.write.Reset()
	handled, err := s.handleAlignedGameCommand(g, byte(dnfenum.GameCmdCommand), op, body)
	if err != nil || !handled || conn.write.Len() == 0 {
		t.Fatalf("op%d handled=%v err=%v bytes=%d", op, handled, err, conn.write.Len())
	}
	ack, rest := splitCurrentGameServerUpperPacketAuto(t, conn.write.Bytes())
	if ack.Header.MsgID != op || ack.Header.Classification != 1 || len(ack.Body) == 0 || (ack.Body[0] == 1) != success {
		t.Fatalf("op%d class=%d id=%d ack=%x", op, ack.Header.Classification, ack.Header.MsgID, ack.Body)
	}
	if !success && !bytes.Equal(ack.Body, []byte{0, 0xfa}) {
		t.Fatalf("op%d failed without error code: %x", op, ack.Body)
	}
	if op == 331 || op == 332 {
		if len(rest) != 0 || success && !bytes.Equal(ack.Body, append([]byte{1}, body...)) {
			t.Fatalf("op%d ack=%x extra=%d", op, ack.Body, len(rest))
		}
	}
	if op == 260 && success {
		refresh, tail := splitCurrentGameServerUpperPacketAuto(t, rest)
		if refresh.Header.MsgID != 19 || refresh.Header.Classification != 0 || len(tail) != 0 {
			t.Fatal("op260 missing two-page refresh")
		}
		return bytes.Clone(refresh.Body)
	}
	return nil
}

func isolationWireCommands(t *testing.T, body []byte) [2]map[uint16][]byte {
	t.Helper()
	if len(body) < 4 || int(binary.LittleEndian.Uint32(body)) != len(body)-4 {
		t.Fatal("invalid skill info length")
	}
	_, msg := consumeCurrentSkillInfoFields(t, body[4:])
	if len(msg[2]) != 2 {
		t.Fatalf("trees=%d", len(msg[2]))
	}
	result := [2]map[uint16][]byte{{}, {}}
	for page, tree := range msg[2] {
		_, rows := consumeCurrentSkillInfoFields(t, tree)
		for _, raw := range rows[3] {
			fields, nested := consumeCurrentSkillInfoFields(t, raw)
			if len(nested[4]) > 0 {
				if len(nested[4]) != 1 || len(nested[4][0]) == 0 {
					t.Fatal("empty or duplicate command")
				}
				result[page][uint16(fields[2][0])] = bytes.Clone(nested[4][0])
			}
		}
	}
	return result
}

func TestPVPSkillIsolationMode0SwitchBuyAndColdReload(t *testing.T) {
	ctx := context.Background()
	s, g, r, pk := dojoSlotTestScene(t, 6)
	g.pvpRoom = nil
	g.townPositionSnapshot.AreaID = 0
	s.skillCatalog = skillCommandProjectionCatalog(t)
	c, _, _ := r.Character.Load(ctx, "31")
	c.Level = 10 // 等级 1 只能学习第一级，升到第二级需要满足间隔。
	c.Stats = map[string]int64{"grow_type": 0, "skill_tree_index": -1}
	if err := r.Character.Save(ctx, c); err != nil {
		t.Fatal(err)
	}
	ordinary, _, _ := r.Skill.Load(ctx, "31")
	pk.Skills = ordinary.Skills
	pk.Points = ordinary.Points
	pk.Points.SyncedLevel = c.Level
	pk.Layouts = ordinary.Layouts
	pk.Trees.Other = repo.SkillProfile{Skills: ordinary.Skills, Points: pk.Points}
	if err := skillcmd.PVPRepositories(r, g.accountID, "31").CharacterSkills.WithinCharacterSkill(ctx, "31", func(store repo.SkillRepository) error { return store.Save(ctx, pk) }); err != nil {
		t.Fatal(err)
	}
	checkTail := func(channel string, want byte) {
		t.Helper()
		g.channel.Group = channel
		body, err := s.buildCurrentSceneObjectListBodyForSessionInContextStrict(ctx, g, 31, "tester", c, true, currentSceneObjectContext)
		if err != nil {
			t.Fatal(err)
		}
		_, off, ok := currentSceneObjectLevelForLog(body)
		if !ok {
			t.Fatal("invalid scene object")
		}
		tail := body[off:]
		end, ok := currentSceneObjectEquipSummaryEnd(tail, 6)
		if !ok || end+96 >= len(tail) || tail[end+96] != want {
			t.Fatalf("%s want page %x tail=%x", channel, want, tail)
		}
	}
	checkTail("normal", 0xff)
	checkTail("pvp", 0)
	projection, ok, err := s.buildCurrentSceneSkillInfoProjection(g, ctx, c, "inactive layout")
	if err != nil || !ok {
		t.Fatal(err)
	}
	_, msg := consumeCurrentSkillInfoFields(t, projection.body[4:])
	_, rows := consumeCurrentSkillInfoFields(t, msg[2][1])
	if len(rows[3]) != 1 {
		t.Fatal("inactive page lacks initial layout")
	}
	isolationRequest(t, s, g, 260, []byte{0, 0, 0, 0, 0}, true)
	checkTail("pvp", 1)
	isolationRequest(t, s, g, 29, []byte{1, 1, 46, 0, 0, 1, 3}, true)
	checkTail("normal", 0xff)
	checkTail("pvp", 1)
	reload, err := skillcmd.PreparePVPSkills(ctx, r, g.accountID, "31")
	if err != nil || reload.Trees.Active != 1 || reload.Skills[46].Level != 2 || reload.Points.RemainingSP != 80 || reload.Trees.Other.Skills[46].Level != 1 {
		t.Fatalf("buy persisted %+v %v", reload, err)
	}
	isolationRequest(t, s, g, 260, []byte{1, 0, 0, 0, 0}, true)
	checkTail("pvp", 0)
	after, _, _ := r.Skill.Load(ctx, "31")
	afterChar, _, _ := r.Character.Load(ctx, "31")
	if !reflect.DeepEqual(ordinary, after) || afterChar.Stats["skill_tree_index"] != -1 {
		t.Fatal("PVP changed ordinary progress")
	}
}

func TestPVPSkillIsolationCommandsFourPagesAndFailureAck(t *testing.T) {
	ctx := context.Background()
	s, g, r, _ := dojoSlotTestScene(t, 6)
	g.pvpRoom = nil
	g.townPositionSnapshot.AreaID = 0
	c, _, _ := r.Character.Load(ctx, "31")
	ordinary, _, _ := r.Skill.Load(ctx, "31")
	ordinary.Trees = repo.SkillTreeState{Expanded: true, Other: repo.SkillProfile{Skills: ordinary.Skills, Points: ordinary.Points}}
	ordinary.Layouts[1] = repo.SkillLayout{198: 46}
	if err := r.Skill.Save(ctx, ordinary); err != nil {
		t.Fatal(err)
	}
	check := func(channel string, first, second byte) {
		t.Helper()
		g.channel.Group = channel
		projection, ok, err := s.buildCurrentSceneSkillInfoProjection(g, ctx, c, "command isolation")
		if err != nil || !ok {
			t.Fatal(err)
		}
		got := isolationWireCommands(t, projection.body)
		for page, want := range []byte{first, second} {
			value, exists := got[page][46]
			if (want == 0 && exists) || (want != 0 && !bytes.Equal(value, []byte{want})) {
				t.Fatalf("%s page %d commands=%x want=%x", channel, page, got[page], want)
			}
		}
	}
	if err := r.Settings.Save(ctx, repo.SettingsRecord{Scope: skillcmd.SkillCommandScope("31"), Values: map[string]string{"command_46": "01"}}); err != nil {
		t.Fatal(err)
	}
	check("normal", 1, 0)
	isolationRequest(t, s, g, 260, []byte{0, 0, 0, 0, 0}, true)
	isolationRequest(t, s, g, 331, []byte{1, 46, 0, 1, 2}, true)
	check("normal", 1, 2)
	check("pvp", 0, 0)
	isolationRequest(t, s, g, 331, []byte{2, 46, 0, 1, 3, 47, 0, 1, 6}, true)
	wire := isolationRequest(t, s, g, 260, []byte{0, 0, 0, 0, 0}, true)
	if got := isolationWireCommands(t, wire); !bytes.Equal(got[0][47], []byte{6}) || got[1][47] != nil {
		t.Fatalf("PK-only command on switch: %v", got)
	}
	isolationRequest(t, s, g, 331, []byte{1, 46, 0, 1, 4}, true)
	check("pvp", 3, 4)
	check("normal", 1, 2)
	check("pvp", 3, 4)
	for _, bad := range [][]byte{nil, {2, 46, 0, 1, 7}, {1, 46, 0, 2, 1}, {2, 46, 0, 1, 5, 99, 0, 1, 6}} {
		isolationRequest(t, s, g, 331, bad, false)
	}
	isolationRequest(t, s, g, 332, []byte{1}, false)
	check("pvp", 3, 4)
	isolationRequest(t, s, g, 331, []byte{1, 46, 0, 0}, true)
	check("pvp", 3, 0)
	isolationRequest(t, s, g, 331, []byte{1, 46, 0, 1, 5}, true)
	isolationRequest(t, s, g, 332, nil, true)
	check("pvp", 3, 0)
	check("normal", 1, 2)
	isolationRequest(t, s, g, 332, nil, true)
	check("normal", 1, 0)
	check("pvp", 3, 0)
}

func TestPVPDojoSkillCommandBatchAndRoomGuard(t *testing.T) {
	ctx := context.Background()
	s, g, r, pk := dojoSlotTestScene(t, 6)
	g.pvpRoom.started = false
	delete(pk.Skills, 47)
	delete(pk.Layouts[0], 198)
	if err := skillcmd.DojoRepositories(r, g.accountID, "31").CharacterSkills.WithinCharacterSkill(ctx, "31", func(store repo.SkillRepository) error { return store.Save(ctx, pk) }); err != nil {
		t.Fatal(err)
	}
	body := []byte{2, 46, 0, 1, 3, 47, 0, 1, 4}
	isolationRequest(t, s, g, 331, body, true)
	saved, found, err := r.Settings.Load(ctx, skillcmd.PVPSkillCommandScope("31"))
	if err != nil || !found || saved.Values["command_46"] != "03" || saved.Values["command_47"] != "04" || saved.Values["command_count"] != "2" {
		t.Fatalf("mixed pages %v %v", saved, err)
	}
	g.pvpRoom.started = true
	isolationRequest(t, s, g, 332, nil, false)
	isolationRequest(t, s, g, 331, []byte{1, 46, 0, 0}, false)
	after, _, _ := r.Settings.Load(ctx, saved.Scope)
	if !reflect.DeepEqual(saved, after) {
		t.Fatal("match guard changed commands")
	}
	g.pvpRoom.started = false
	isolationRequest(t, s, g, 332, nil, true)
	if _, found, err := r.Settings.Load(ctx, skillcmd.SkillCommandScope("31")); found || err != nil {
		t.Fatalf("wrote ordinary commands %v", err)
	}
}

func TestPVPSkillOptionsAllWordsAndSharedPreferences(t *testing.T) {
	t.Setenv(currentCharacterOptionProjectionEnv, "off")
	s, g, conn, r := testGameOptionFixture(t)
	s.options.currentClientVersion = "official-24.9"
	makeFrame := func(start int) []byte {
		blob := make([]byte, 512)
		for i := range 256 {
			binary.LittleEndian.PutUint16(blob[i*2:], uint16(start+i))
		}
		return testLengthPrefixedBlob(blob)
	}
	save := func(group string, frame []byte) {
		t.Helper()
		g.channel.Group = group
		before := bytes.Clone(frame)
		if handled, err := s.handleGameOptionCommand(g, 447, frame); err != nil || !handled || !bytes.Equal(frame, before) {
			t.Fatalf("save %s: %v", group, err)
		}
	}
	verify := func(group string, shared, skills int) {
		t.Helper()
		g.channel.Group = group
		if err := s.sendCharacterOptionNotice(g, "channel change"); err != nil {
			t.Fatal(err)
		}
		packets := drainUpperPackets(t, conn)
		if len(packets) != 1 || packets[0].msgID != 390 || len(packets[0].body) != 516 || binary.LittleEndian.Uint32(packets[0].body) != 512 {
			t.Fatalf("%s notice=%v", group, packets)
		}
		for i := range 256 {
			want := uint16(shared + i)
			if i >= 2 && i <= 41 || i >= 128 {
				want = uint16(skills + i)
				if skills < 0 {
					want = 0xffff
				}
			}
			if v := binary.LittleEndian.Uint16(packets[0].body[4+2*i:]); v != want {
				t.Fatalf("%s word %d got %x want %x", group, i, v, want)
			}
		}
	}
	save("normal", makeFrame(10))
	verify("pvp", 10, -1)
	save("pvp", makeFrame(300))
	verify("normal", 300, 10)
	verify("pvp", 300, 300)
	save("normal", makeFrame(600))
	verify("pvp", 600, 300)
	verify("normal", 600, 600)
	saved, found, err := r.Settings.Load(context.Background(), pvpSkillOptionScope("19"))
	data, decodeErr := hex.DecodeString(saved.Values["skill_words_hex"])
	if err != nil || decodeErr != nil || !found || len(data) != 336 || saved.Values["character_option_hex"] != "" {
		t.Fatalf("unexpected PVP payload: %d %v", len(data), err)
	}
}

func TestPVPSkillIsolationMySQLCommandAndOptions(t *testing.T) {
	ctx := context.Background()
	db := clearSettlementMySQLFixture(t)
	s, g, mem, _ := dojoSlotTestScene(t, 6)
	g.pvpRoom = nil
	g.channel.Group = "pvp"
	g.townPositionSnapshot.AreaID = 0
	s.options.currentClientVersion = "official-24.9"
	c, _, _ := mem.Character.Load(ctx, "31")
	ordinary, _, _ := mem.Skill.Load(ctx, "31")
	c.Name = "SkillTest"
	if err := db.Account.Save(ctx, repo.AccountRecord{AccountID: c.AccountID}); err != nil {
		t.Fatal(err)
	}
	if err := db.Character.Save(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err := db.Skill.Save(ctx, ordinary); err != nil {
		t.Fatal(err)
	}
	s.repositoryProvider = func() (repo.Group, bool) { return db, true }
	isolationRequest(t, s, g, 331, []byte{1, 46, 0, 1, 4}, true)
	frame := testLengthPrefixedBlob(bytes.Repeat([]byte{0x34}, 512))
	if err := s.handleSaveCharacterOption(g, frame); err != nil {
		t.Fatal(err)
	}
	saved, ok, err := skillcmd.LoadSkillCommands(ctx, skillcmd.PVPRepositories(db, c.AccountID, "31"), "31")
	if err != nil || !ok || !bytes.Equal(saved.Trees[0][46], []byte{4}) {
		t.Fatalf("PVP reload %+v %v", saved, err)
	}
	if _, found, err := skillcmd.LoadSkillCommands(ctx, db, "31"); err != nil || found {
		t.Fatal("PVE command leak", err)
	}
	for _, group := range []string{"normal", "pvp"} {
		g.channel.Group = group
		conn := g.conn.(*bufferConn)
		conn.write.Reset()
		if err := s.sendCharacterOptionNotice(g, "reload"); err != nil {
			t.Fatal(err)
		}
		packets := drainUpperPackets(t, conn)
		if len(packets) != 1 || packets[0].msgID != 390 || len(packets[0].body) != 516 {
			t.Fatal("bad option frame")
		}
		want := byte(0xff)
		if group == "pvp" {
			want = 0x34
		}
		if !bytes.Equal(skillOptionBytes(packets[0].body[4:]), bytes.Repeat([]byte{want}, 336)) || packets[0].body[4+43*2] != 0x34 {
			t.Fatalf("%s invalid option isolation", group)
		}
	}
	isolationRequest(t, s, g, 331, []byte{1, 46, 0, 0}, true)
	row, ok, err := db.Settings.Load(ctx, skillcmd.PVPSkillCommandScope("31"))
	if err != nil || !ok || row.Values["command_count"] != "0" {
		t.Fatalf("reset %+v %v", row, err)
	}
	if _, exists := row.Values["command_46"]; exists {
		t.Fatal("custom command survived reset")
	}
}

func TestPVPSkillIsolationDojoAndCommittedRefresh(t *testing.T) {
	ctx := context.Background()
	s, g, r, _ := dojoSlotTestScene(t, 6)
	g.pvpRoom = nil
	c, _, _ := r.Character.Load(ctx, "31")
	ordinary, _, _ := r.Skill.Load(ctx, "31")
	for scope, value := range map[string]string{skillcmd.SkillCommandScope("31"): "01", skillcmd.PVPSkillCommandScope("31"): "02"} {
		if err := r.Settings.Save(ctx, repo.SettingsRecord{Scope: scope, Values: map[string]string{"command_46": value, "t1_command_46": "03"}}); err != nil {
			t.Fatal(err)
		}
	}
	conn := g.conn.(*bufferConn)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		packets := drainUpperPackets(t, conn)
		if len(packets) != 1 || packets[0].msgID != 19 {
			t.Fatal("missing skill refresh")
		}
		commands := isolationWireCommands(t, packets[0].body)
		if !bytes.Equal(commands[0][46], []byte{2}) || !bytes.Equal(commands[1][46], []byte{3}) {
			t.Fatalf("wrong skill domain: %v", commands)
		}
	}
	check(s.sendCurrentPVPDojoSkillWindow(ctx, g, c))
	g.townPositionSnapshot.AreaID = 0
	g.channel.Group = "pvp"
	check(s.sendCommittedDarkKnightSkillRefresh(g, c, ordinary, "committed PK refresh"))
}

func TestSkillCommandTagTournamentUsesSelectedOrdinaryPage(t *testing.T) {
	row := currentTagTournamentCharacterProjection{character: repo.CharacterRecord{CharacterID: "31"}, skills: []currentTagTournamentSkillWire{{id: 46, slot: 2, level: 1}}}
	settings := repo.SettingsRecord{Scope: skillcmd.SkillCommandScope("31"), Values: map[string]string{"command_46": "01", "t1_command_46": "02", "command_count": "2"}}
	for tree := byte(0); tree < 2; tree++ {
		row.skillTree = tree
		var w packetWriter
		if err := writeCurrentTagTournamentSkillCommands(&w, row, settings, true); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(w.bytes(), []byte{1, 2, 46, 0, 1, 1, 1 + tree}) {
			t.Fatalf("tree %d command=%x", tree, w.bytes())
		}
	}
}
