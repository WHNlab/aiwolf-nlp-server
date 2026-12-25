package model

import (
	"errors"
	"fmt"
	"maps"
	"slices"
)

var knownActions = []string{"talk", "whisper", "execution", "divine", "guard", "attack"}

func defaultTalkConfig() TalkConfig {
	var t TalkConfig
	t.MaxLength.PerTalk = -1
	t.MaxLength.MentionLength = -1
	t.MaxLength.PerAgent = -1
	t.MaxLength.BaseLength = -1
	return t
}

// UnmarshalYAML は書き忘れた文字数制限が「上限0」にならないよう、無制限(-1)を初期値にする。
func (t *TalkConfig) UnmarshalYAML(unmarshal func(any) error) error {
	type alias TalkConfig
	a := alias(defaultTalkConfig())
	if err := unmarshal(&a); err != nil {
		return err
	}
	*t = TalkConfig(a)
	return nil
}

// Validate は不正な構成のままゲームが始まらないよう、起動時に問題をまとめて返す。
func (c Config) Validate() error {
	var errs []error
	fail := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf(format, args...))
	}

	if c.Game.AgentCount < 1 {
		fail("game.agent_count は1以上にしてください")
	}
	if _, ok := c.Logic.Roles[c.Game.AgentCount]; !ok {
		fail("logic.roles に %d 人の役職構成がありません", c.Game.AgentCount)
	}
	for _, count := range slices.Sorted(maps.Keys(c.Logic.Roles)) {
		total := 0
		for name, num := range c.Logic.Roles[count] {
			if RoleFromString(name) == R_NONE {
				fail("logic.roles.%d に不明な役職名があります: %s", count, name)
			}
			if num < 0 {
				fail("logic.roles.%d.%s は0以上にしてください", count, name)
			}
			total += num
		}
		if total != count {
			fail("logic.roles.%d の人数の合計(%d)がキーの人数と一致しません", count, total)
		}
	}

	if r := c.Server.MaxContinueErrorRatio; r < 0 || r > 1 {
		fail("server.max_continue_error_ratio は0以上1以下にしてください")
	}
	if c.Server.Timeout.Action <= 0 {
		fail("server.timeout.action は正の時間を指定してください")
	}
	if c.Server.Timeout.Response <= 0 {
		fail("server.timeout.response は正の時間を指定してください")
	}
	if c.Server.Timeout.Acceptable < 0 {
		fail("server.timeout.acceptable は0以上にしてください")
	}

	if c.Game.MaxDay < -1 {
		fail("game.max_day は-1以上にしてください")
	}
	if c.Game.Vote.MaxCount < 1 {
		fail("game.vote.max_count は1以上にしてください")
	}
	if c.Game.AttackVote.MaxCount < 1 {
		fail("game.attack_vote.max_count は1以上にしてください")
	}
	for _, talk := range []struct {
		key    string
		config TalkConfig
	}{{"talk", c.Game.Talk}, {"whisper", c.Game.Whisper}} {
		key, t := talk.key, talk.config
		if t.Duration != nil && *t.Duration <= 0 {
			fail("game.%s.duration は正の時間を指定してください", key)
		}
		if t.MaxCount.PerAgent < 0 || t.MaxCount.PerDay < 0 || t.MaxSkip < 0 {
			fail("game.%s の max_count と max_skip は0以上にしてください", key)
		}
		l := t.MaxLength
		if l.PerTalk < -1 || l.MentionLength < -1 || l.PerAgent < -1 || l.BaseLength < -1 {
			fail("game.%s.max_length の値は-1(無制限・無効)以上にしてください", key)
		}
		if l.CountInWord && l.CountSpaces {
			fail("game.%s.max_length の count_in_word と count_spaces は両方有効にできません", key)
		}
	}

	for _, phase := range slices.Concat(c.Logic.DayPhases, c.Logic.NightPhases) {
		for _, action := range phase.Actions {
			if !slices.Contains(knownActions, action) {
				fail("フェーズ %s に不明なアクションがあります: %s", phase.Name, action)
			}
		}
	}

	if c.CustomProfile.Enable {
		if len(c.CustomProfile.Profiles) < c.Game.AgentCount {
			fail("カスタムプロフィールの人数がエージェント数より少ないです")
		}
		names := make(map[string]bool)
		for _, p := range c.CustomProfile.Profiles {
			if names[p.Name] {
				fail("custom_profile.profiles の名前が重複しています: %s", p.Name)
			}
			names[p.Name] = true
		}
	}

	return errors.Join(errs...)
}
