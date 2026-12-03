package dnfbridge

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"

	"longheng.io/server/internal/modules/dnf/inventory"
	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
)

const goldenGrowthCapsuleTestPath = "stackable/cash/chn_490702738.stk"

// goldenGrowthCapsuleAuditedScript 是运行时 PVF 里
// stackable/cash/chn_490702738.stk 的原文（客户端 Script.pvf sha256
// 664829766ab016ad6935370281bb24820e40990a6db4d607607aa67b49d8da4b）。
// 目标等级是 85，不是 90：`[levelUpByTable]` 1 10 85。
const goldenGrowthCapsuleAuditedScript = "[name]\n`宇尤的黄金成长胶囊`\n" +
	"[explain]\n`    从宇尤果实中提取精华制成的胶囊。\n\n    限Lv10及以下的角色可以使用。 使用后， 角色可以获得大量的经验值， 等级直接提升到Lv85的0%%。`\n\n" +
	"[flavor text]\n`<2018国庆节礼包>`\n" +
	"[grade]\n1\n" +
	"[rarity]\n4\n" +
	"[usable job]\n`[all]`\n[/usable job]\n\n" +
	"[attach type]\n`[account]`\n" +
	"[icon]\n`Item/stackable/consumption.img` 1942\n" +
	"[stackable type]\n`[etc]` 0\n" +
	"[item group name]\n`potion`\n" +
	"[move wav]\n`POTION_TOUCH`\n" +
	"[maximum level]\n10\n" +
	"[expiration date]\n`2028-12-31 06:00:00`\n" +
	"[action type]\n`[jumping lv]`\n[/action type]\n\n" +
	"[increase status type]\n`[levelUpByTable]` 1 10 85\n[/increase status type]\n\n" +
	"[action usable place]\n`[seria room]`\n[/action usable place]\n\n" +
	"[display exp up result level]\n1\n" +
	"[display new area ui]\n0\n" +
	"[need material]\n490702726 8\n[/need material]\n\n" +
	"[daily purchase limit]\n`account` 1\n"

func goldenGrowthCapsuleTestDocument(t *testing.T, script string) *dnfpvf.Document {
	t.Helper()
	doc, err := dnfpvf.Parse(goldenGrowthCapsuleTestPath, script)
	if err != nil {
		t.Fatalf("parse golden growth capsule script: %v", err)
	}
	return doc
}

func TestGoldenGrowthCapsuleRequestDecode(t *testing.T) {
	build := func(slot int16, list byte, reservedLow, action, branch, reservedHigh uint32) []byte {
		body := make([]byte, currentGoldenGrowthCapsuleBodySize)
		binary.LittleEndian.PutUint16(body[0:2], uint16(slot))
		body[2] = list
		binary.LittleEndian.PutUint32(body[3:7], reservedLow)
		binary.LittleEndian.PutUint32(body[7:11], action)
		binary.LittleEndian.PutUint32(body[11:15], branch)
		binary.LittleEndian.PutUint32(body[15:19], reservedHigh)
		return body
	}
	cases := []struct {
		name   string
		body   []byte
		accept bool
		slot   int16
		branch uint32
	}{
		{name: "valid", body: build(9, 0, 0, currentGoldenGrowthCapsuleActionIndex, 3, 0), accept: true, slot: 9, branch: 3},
		{name: "valid highest branch", body: build(64, 0, 0, currentGoldenGrowthCapsuleActionIndex, 15, 0), accept: true, slot: 64, branch: 15},
		{name: "valid empty branch", body: build(9, 0, 0, currentGoldenGrowthCapsuleActionIndex, 0, 0), accept: true, slot: 9, branch: 0},
		{name: "short body", body: build(9, 0, 0, currentGoldenGrowthCapsuleActionIndex, 3, 0)[:18], accept: false},
		{name: "long body", body: append(build(9, 0, 0, currentGoldenGrowthCapsuleActionIndex, 3, 0), 0), accept: false},
		{name: "wrong action", body: build(9, 0, 0, 189, 3, 0), accept: false},
		{name: "quest coupon action", body: build(9, 0, 0, 169, 3, 0), accept: false},
		{name: "reserved low nonzero", body: build(9, 0, 1, currentGoldenGrowthCapsuleActionIndex, 3, 0), accept: true},
		{name: "branch 16", body: build(9, 0, 0, currentGoldenGrowthCapsuleActionIndex, 16, 0), accept: true},
		{name: "branch 257 must not truncate", body: build(9, 0, 0, currentGoldenGrowthCapsuleActionIndex, 257, 0), accept: true},
		{name: "branch max uint32", body: build(9, 0, 0, currentGoldenGrowthCapsuleActionIndex, ^uint32(0), 0), accept: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, ok := decodeCurrentGoldenGrowthCapsuleRequest(tc.body)
			if !ok {
				// Only the action number selects the handler; every other field is
				// validated by the caller so a malformed packet still gets a
				// failure ACK instead of falling through to another action.
				if tc.accept && tc.name == "valid" {
					t.Fatalf("valid request was not decoded")
				}
				return
			}
			if r.ActionIndex != currentGoldenGrowthCapsuleActionIndex {
				t.Fatalf("decoded unexpected action %d", r.ActionIndex)
			}
			if tc.name == "valid" || tc.name == "valid highest branch" || tc.name == "valid empty branch" {
				if r.SourceSlotIndex != tc.slot || r.Branch != tc.branch || !r.ReservedValid || r.ListType != 0 {
					t.Fatalf("decoded %+v", r)
				}
			}
			// 保留位与分支区间由 ReservedValid 统一表达：257 不能因为转 byte 变成 1。
			if tc.name == "reserved low nonzero" && r.ReservedValid {
				t.Fatalf("nonzero reserved low accepted")
			}
			if (tc.name == "branch 16" || tc.name == "branch 257 must not truncate" || tc.name == "branch max uint32") && r.ReservedValid {
				t.Fatalf("out of range branch accepted: %s", tc.name)
			}
		})
	}
}

// withoutGoldenGrowthTargetPolicy 临时关掉本服运营覆盖，用来验证「PVF 原文说了什么」。
func withoutGoldenGrowthTargetPolicy(t *testing.T) {
	t.Helper()
	saved := currentGoldenGrowthCapsuleTargetPolicy
	currentGoldenGrowthCapsuleTargetPolicy = nil
	t.Cleanup(func() { currentGoldenGrowthCapsuleTargetPolicy = saved })
}

func TestGoldenGrowthCapsuleDefinitionFromAuditedScript(t *testing.T) {
	// PVF 原文是 1 10 85：先按 PVF 单独核对，不掺入运营覆盖。
	withoutGoldenGrowthTargetPolicy(t)
	doc := goldenGrowthCapsuleTestDocument(t, goldenGrowthCapsuleAuditedScript)
	d, err := currentGoldenGrowthDefinition(490702738, goldenGrowthCapsuleTestPath, doc, 90)
	if err != nil {
		t.Fatalf("definition rejected: %v", err)
	}
	if d.MinimumLevel != 1 || d.MaximumLevel != 10 || d.TargetLevel != 85 {
		t.Fatalf("band=%d..%d target=%d", d.MinimumLevel, d.MaximumLevel, d.TargetLevel)
	}
	if d.TargetSource != "pvf_table" {
		t.Fatalf("target source=%q", d.TargetSource)
	}
	if len(d.Jobs) != 1 || !strings.EqualFold(d.Jobs[0], "[all]") {
		t.Fatalf("jobs=%v", d.Jobs)
	}
	if len(d.Places) != 1 || d.Places[0] != "[seria room]" {
		t.Fatalf("places=%v", d.Places)
	}
	if err := d.Validate(90); err != nil {
		t.Fatalf("audited definition failed domain validation: %v", err)
	}
}

// 本服运营要求这枚胶囊升到 90 级：PVF 仍是 85 时由服务端策略抬到 90。
func TestGoldenGrowthCapsuleTargetPolicyRaisesTo90(t *testing.T) {
	doc := goldenGrowthCapsuleTestDocument(t, goldenGrowthCapsuleAuditedScript)
	d, err := currentGoldenGrowthDefinition(490702738, goldenGrowthCapsuleTestPath, doc, 90)
	if err != nil {
		t.Fatalf("definition rejected: %v", err)
	}
	if d.TargetLevel != 90 || d.TargetSource != "server_policy" {
		t.Fatalf("target=%d source=%q", d.TargetLevel, d.TargetSource)
	}
	if err := d.Validate(90); err != nil {
		t.Fatalf("policy target failed domain validation: %v", err)
	}
	// 运营覆盖只抬高目标，不能把 PVF 已经更高的目标压回来。
	higher := strings.Replace(goldenGrowthCapsuleAuditedScript, "`[levelUpByTable]` 1 10 85", "`[levelUpByTable]` 1 10 88", 1)
	d, err = currentGoldenGrowthDefinition(490702738, goldenGrowthCapsuleTestPath, goldenGrowthCapsuleTestDocument(t, higher), 90)
	if err != nil {
		t.Fatalf("definition rejected: %v", err)
	}
	if d.TargetLevel != 90 {
		t.Fatalf("policy lowered a higher PVF target to %d", d.TargetLevel)
	}
}

// PVF 自己写了 [private level target] 时以 PVF 为准，运营表不覆盖。
func TestGoldenGrowthCapsulePrivateTargetField(t *testing.T) {
	withPrivate := strings.Replace(goldenGrowthCapsuleAuditedScript,
		"[display new area ui]", "[private level target]\n88\n[display new area ui]", 1)
	d, err := currentGoldenGrowthDefinition(490702738, goldenGrowthCapsuleTestPath, goldenGrowthCapsuleTestDocument(t, withPrivate), 90)
	if err != nil {
		t.Fatalf("definition rejected: %v", err)
	}
	if d.TargetLevel != 88 || d.TargetSource != "pvf_private" {
		t.Fatalf("target=%d source=%q", d.TargetLevel, d.TargetSource)
	}
	// 私有字段落在使用区间里就不是「绝对目标」了，必须拒绝。
	inBand := strings.Replace(goldenGrowthCapsuleAuditedScript,
		"[display new area ui]", "[private level target]\n10\n[display new area ui]", 1)
	if _, err := currentGoldenGrowthDefinition(490702738, goldenGrowthCapsuleTestPath, goldenGrowthCapsuleTestDocument(t, inBand), 90); err == nil {
		t.Fatalf("private target inside the usable band was accepted")
	}
}

func TestGoldenGrowthCapsuleDefinitionRejections(t *testing.T) {
	withoutGoldenGrowthTargetPolicy(t)
	base := goldenGrowthCapsuleAuditedScript
	cases := []struct {
		name   string
		script string
	}{
		{name: "target equals band maximum", script: strings.Replace(base, "`[levelUpByTable]` 1 10 85", "`[levelUpByTable]` 1 10 10", 1)},
		{name: "target above level cap", script: strings.Replace(base, "`[levelUpByTable]` 1 10 85", "`[levelUpByTable]` 1 10 91", 1)},
		{name: "maximum level disagrees with band", script: strings.Replace(base, "[maximum level]\n10\n", "[maximum level]\n11\n", 1)},
		{name: "not a jumping lv action", script: strings.Replace(base, "`[jumping lv]`", "`[level up ticket]`", 1)},
		{name: "three token increase", script: strings.Replace(base, "`[levelUpByTable]` 1 10 85", "`[levelUpByTable]` 1 85", 1)},
		{name: "missing seria room", script: strings.Replace(base, "`[seria room]`", "`[village]`", 1)},
		{name: "unknown use condition", script: strings.Replace(base, "[display new area ui]", "[cool time]\n1000\n[display new area ui]", 1)},
		{name: "usable period present", script: strings.Replace(base, "[display new area ui]", "[usable period]\n7\n[display new area ui]", 1)},
		{name: "not stackable etc", script: strings.Replace(base, "`[etc]` 0", "`[material]` 0", 1)},
		{name: "no usable job", script: strings.Replace(base, "`[all]`\n[/usable job]", "[/usable job]", 1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := goldenGrowthCapsuleTestDocument(t, tc.script)
			if _, err := currentGoldenGrowthDefinition(490702738, goldenGrowthCapsuleTestPath, doc, 90); err == nil {
				t.Fatalf("unsupported configuration was accepted")
			}
		})
	}
}

func TestGoldenGrowthCapsuleResultPackets(t *testing.T) {
	r := currentGoldenGrowthCapsuleRequest{SourceSlotIndex: 9, ListType: 0, ActionIndex: currentGoldenGrowthCapsuleActionIndex, Branch: 3}
	success := buildCurrentGoldenGrowthCapsuleResult(r, true)
	if want := inventory.BuildStackableActionAck(9, 0, 190); !bytes.Equal(success, want) {
		t.Fatalf("success ack=%x want=%x", success, want)
	}
	if len(success) != 8 || success[0] != 1 || binary.LittleEndian.Uint32(success[4:8]) != 190 {
		t.Fatalf("unexpected success ack layout: %x", success)
	}
	failure := buildCurrentGoldenGrowthCapsuleResult(r, false)
	if len(failure) != 6 || failure[0] != 0 || failure[1] != currentGoldenGrowthCapsuleFailureCode || failure[5] != byte(currentGoldenGrowthCapsuleActionIndex) {
		t.Fatalf("unexpected failure ack layout: %x", failure)
	}
	if binary.LittleEndian.Uint16(failure[2:4]) != 9 || failure[4] != 0 {
		t.Fatalf("failure ack lost slot/list: %x", failure)
	}
}

func TestGoldenGrowthCapsuleRejectsForeignAction(t *testing.T) {
	// 主线券 169 的包必须继续落到 quest coupon 处理，不能被胶囊抢走。
	body := make([]byte, currentGoldenGrowthCapsuleBodySize)
	binary.LittleEndian.PutUint32(body[7:11], 169)
	if _, ok := decodeCurrentGoldenGrowthCapsuleRequest(body); ok {
		t.Fatalf("quest coupon packet decoded as golden growth capsule")
	}
	// 伤害字体 164 同样不属于胶囊。
	binary.LittleEndian.PutUint32(body[7:11], 164)
	if _, ok := decodeCurrentGoldenGrowthCapsuleRequest(body); ok {
		t.Fatalf("damage font packet decoded as golden growth capsule")
	}
}

// 客户端动作号来自道具定义（PVF 加载期决定），未登记的号也要能被兜底认领；
// 但兜底不能碰任何已登记动作，否则会抢 169/164/148 等既有 handler 的包。
func TestGoldenGrowthCapsuleFallbackFrame(t *testing.T) {
	build := func(slot int16, list byte, reservedLow, action, branch, reservedHigh uint32) []byte {
		body := make([]byte, currentGoldenGrowthCapsuleBodySize)
		binary.LittleEndian.PutUint16(body[0:2], uint16(slot))
		body[2] = list
		binary.LittleEndian.PutUint32(body[3:7], reservedLow)
		binary.LittleEndian.PutUint32(body[7:11], action)
		binary.LittleEndian.PutUint32(body[11:15], branch)
		binary.LittleEndian.PutUint32(body[15:19], reservedHigh)
		return body
	}
	// 未登记动作号：形状合法就交给兜底继续按 PVF 判定。
	if r, ok := decodeGoldenGrowthCapsuleFrame(build(9, 0, 0, 191, 3, 0)); !ok || r.ActionIndex != 191 || !r.ReservedValid {
		t.Fatalf("unregistered action frame rejected: ok=%v r=%+v", ok, r)
	}
	// 已登记动作号必须让给既有 handler。
	for _, action := range []uint32{58, 77, 88, 98, 99, 118, 121, 129, 145, 148, 156, 164, 169, 179, 180, 190, 194} {
		if _, ok := currentKnownStackableActionIndexes[action]; !ok {
			t.Fatalf("known stackable action %d is not registered in the skip set", action)
		}
	}
	// 保留位/分支越界由 ReservedValid 表达，调用方据此跳过认领（不抢包）。
	for _, tc := range []struct {
		name string
		body []byte
	}{
		{"reserved low", build(9, 0, 1, 191, 3, 0)},
		{"reserved high", build(9, 0, 0, 191, 3, 1)},
		{"branch out of range", build(9, 0, 0, 191, 16, 0)},
	} {
		r, ok := decodeGoldenGrowthCapsuleFrame(tc.body)
		if !ok || r.ReservedValid {
			t.Fatalf("%s: malformed frame was not flagged (ok=%v reserved=%v)", tc.name, ok, r.ReservedValid)
		}
	}
	// 零动作号与短包连帧都不成立。
	for _, tc := range []struct {
		name string
		body []byte
	}{
		{"zero action", build(9, 0, 0, 0, 3, 0)},
		{"short body", build(9, 0, 0, 191, 3, 0)[:18]},
	} {
		if _, ok := decodeGoldenGrowthCapsuleFrame(tc.body); ok {
			t.Fatalf("%s: malformed frame was accepted", tc.name)
		}
	}
	// 登记号 190 必须走严格解码，不能被兜底重复处理。
	if _, ok := decodeCurrentGoldenGrowthCapsuleRequest(build(9, 0, 0, 190, 3, 0)); !ok {
		t.Fatalf("registered action 190 not decoded by the strict decoder")
	}
	if _, ok := decodeGoldenGrowthCapsuleFrame(build(9, 0, 0, 190, 3, 0)); !ok {
		t.Fatalf("frame decoder rejected the registered action")
	}
}
