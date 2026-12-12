package guild

import "testing"

func TestBuiltInGuildLevelLadder(t *testing.T) {
	ladder := GuildLevelLadder()
	if len(ladder) != int(GuildMaxLevel) {
		t.Fatalf("ladder depth = %d, want %d", len(ladder), GuildMaxLevel)
	}
	if ladder[0] != 0 {
		t.Fatalf("level 1 threshold = %d, want 0", ladder[0])
	}
	if ladder[1] != guildExperienceStep {
		t.Fatalf("level 2 threshold = %d, want %d", ladder[1], guildExperienceStep)
	}
	if ladder[len(ladder)-1] != guildExperienceStep*uint32(GuildMaxLevel-1)*uint32(GuildMaxLevel-1) {
		t.Fatalf("top threshold = %d", ladder[len(ladder)-1])
	}
}

func TestLevelForExperienceBands(t *testing.T) {
	ladder := GuildLevelLadder()
	cases := []struct {
		experience uint32
		level      uint16
	}{
		{0, 1},
		{guildExperienceStep - 1, 1},
		{guildExperienceStep, 2},
		{guildExperienceStep * 4, 3},
		{^uint32(0), GuildMaxLevel},
	}
	for _, c := range cases {
		if got := LevelForExperience(c.experience, ladder); got != c.level {
			t.Fatalf("LevelForExperience(%d) = %d, want %d", c.experience, got, c.level)
		}
	}
}

func TestLevelFloorMatchesLadder(t *testing.T) {
	ladder := GuildLevelLadder()
	for level := uint16(1); level <= GuildMaxLevel; level++ {
		if got := LevelFloor(level, ladder); got != ladder[level-1] {
			t.Fatalf("LevelFloor(%d) = %d, want %d", level, got, ladder[level-1])
		}
		if got := LevelForExperience(LevelFloor(level, ladder), ladder); got != level {
			t.Fatalf("round trip level %d = %d", level, got)
		}
	}
}

func TestGuildLevelLadderOverride(t *testing.T) {
	t.Setenv(guildLevelLadderEnv, "0,1000,3000")
	ladder := GuildLevelLadder()
	if len(ladder) != 3 || ladder[2] != 3000 {
		t.Fatalf("override ladder = %v", ladder)
	}
	if got := LevelForExperience(2500, ladder); got != 2 {
		t.Fatalf("level at 2500 = %d, want 2", got)
	}
	t.Setenv(guildLevelLadderEnv, "1000,3000")
	if len(GuildLevelLadder()) != int(GuildMaxLevel) {
		t.Fatal("ladder that does not start at 0 must fall back to the built-in one")
	}
	t.Setenv(guildLevelLadderEnv, "0,3000,1000")
	if len(GuildLevelLadder()) != int(GuildMaxLevel) {
		t.Fatal("non increasing ladder must fall back to the built-in one")
	}
}
