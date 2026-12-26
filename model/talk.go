package model

import (
	"encoding/json"
	"slices"
	"time"
)

type Talk struct {
	Idx        int       `json:"idx"`
	Day        int       `json:"day"`
	Turn       int       `json:"turn"`
	Agent      Agent     `json:"agent"`
	Text       string    `json:"text"`
	Expression string    `json:"expression,omitempty"`
	Time       time.Time `json:"-"`
}

func (t Talk) MarshalJSON() ([]byte, error) {
	type Alias Talk
	return json.Marshal(&struct {
		*Alias
		Skip bool  `json:"skip"`
		Over bool  `json:"over"`
		Time int64 `json:"time"`
	}{
		Alias: (*Alias)(&t),
		Skip:  t.Text == T_SKIP || t.Text == T_FORCE_SKIP,
		Over:  t.Text == T_OVER,
		Time:  t.Time.UnixMilli(),
	})
}

const (
	T_OVER       = "Over"
	T_SKIP       = "Skip"
	T_FORCE_SKIP = "ForceSkip"
)

// 表情は公開発言の表示用。自由な文字列や外部画像URLは受け付けない。
func Expressions() []string {
	return []string{"neutral", "smile", "think", "surprise", "doubt", "worry"}
}

func ValidExpression(value string) bool { return slices.Contains(Expressions(), value) }

func (t *Talk) SetExpression(request Request, value string) {
	// 囁きのタイミングや発言終了を表情の変化から推測させない。
	if request == R_TALK && t.Text != T_OVER && ValidExpression(value) {
		t.Expression = value
	}
}
