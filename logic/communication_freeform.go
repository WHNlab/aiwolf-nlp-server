package logic

import (
	"context"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
)

type TalkSubmission struct {
	Agent      *model.Agent
	Text       string
	Note       string
	Expression string
	Err        error
	Time       time.Time
	// 切断も発言と同じチャネルで渡し、切断直前の発言が先に処理される順序を保つ
	Disconnected bool
}

func (s *CommunicationSession) runFreeform() {
	s.sendStart()

	talkChannel := make(chan *TalkSubmission, len(s.agents)*10)
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(*s.talkSetting.Duration)*time.Millisecond)
	defer cancel()

	var wg sync.WaitGroup
	var mu sync.Mutex

	// エージェントの可変フィールドでキーがずれないようポインタをキーにする
	turnMap := make(map[*model.Agent]int)
	for _, agent := range s.agents {
		turnMap[agent] = 0
	}

	for _, agent := range s.agents {
		wg.Add(1)
		go func(a *model.Agent) {
			defer wg.Done()
			// recoverはゴルーチンを跨がないため、ここでpanicを閉じ込める。
			// リスナーが死んでもctxのタイムアウトで消費側は必ず抜けられる。
			defer func() {
				if r := recover(); r != nil {
					slog.Error("発言リスナーでpanicが発生しました", "id", s.game.id, "agent", a.GameName, "panic", r, "stack", string(debug.Stack()))
				}
			}()
			s.listenForTalks(ctx, a, talkChannel)
		}(agent)
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		// 消費側がpanicしてもwg.Waitをハングさせないよう閉じ込め、
		// リスナーが停止するようctxをキャンセルしてフェーズを畳む。
		defer func() {
			if r := recover(); r != nil {
				slog.Error("発言の消費処理でpanicが発生したため、フェーズを中断します", "id", s.game.id, "panic", r, "stack", string(debug.Stack()))
				cancel()
			}
		}()
		for {
			// per_agent:0 や開始前の全員エラーでは最初の受信が来ないため、
			// 待ちに入る前にも全員終了を評価する
			if s.allAgentsDone() {
				slog.Info("全エージェントの発言が終了したため、早期終了します", "id", s.game.id)
				cancel()
				return
			}
			select {
			case submission := <-talkChannel:
				mu.Lock()
				// HasErrorを書くのはこの消費goroutineだけにし、*agent の読み取りとの競合を防ぐ。
				// 切断通知は発言と同じチャネルで届くため、直前の発言より先に処理されない。
				if submission.Disconnected || submission.Err != nil {
					if submission.Agent.TakeOver() {
						// 自由発言はこのフェーズで打ち切り、次の投票・役職行動から代打に渡す。
						s.remainCountMap[submission.Agent] = 0
					} else {
						submission.Agent.HasError = true
					}
				} else {
					// 発言が拒否されても所有者へのnoteは必ず届ける
					if submission.Note != "" {
						s.game.obs.OnOwnerMessage(s.game.id, s.game.currentDay, submission.Agent.View(), submission.Note)
					}
					// 空の応答は発言として扱わず、残り回数も消費しない
					if submission.Text != "" && !submission.Agent.HasError && s.validateSubmission(submission) {
						turn := turnMap[submission.Agent]
						turnMap[submission.Agent]++

						talk := s.buildTalk(submission.Agent, submission.Text, turn, submission.Time)
						talk.SetExpression(s.request, submission.Expression)
						s.appendTalk(talk)
						s.sendTalk(talk)
						s.logTalk(talk)
						s.game.obs.OnFreeformTalk(s.game.id, submission.Agent.View(), s.request, talk.View())
					}
				}
				mu.Unlock()
			case <-ctx.Done():
				return
			}
		}
	}()

	wg.Wait()
	slog.Info("グループチャット方式の通信を終了します", "id", s.game.id, "totalTalks", s.idx)

	// フェーズ終了後、チャネルに残った未処理メッセージを破棄。
	// ctx終了と同時の切断を取りこぼさないよう、ここで確実に HasError を立てる。
	for _, agent := range s.agents {
		select {
		case <-agent.Done():
			agent.HasError = !agent.TakeOver()
		default:
		}
		agent.DrainMessages()
	}

	s.sendEnd()
}

func (s *CommunicationSession) sendStart() {
	request := model.R_TALK_PHASE_START
	if s.request == model.R_WHISPER {
		request = model.R_WHISPER_PHASE_START
	}
	s.send(request, nil)
	s.game.obs.OnPhase(s.game.id, request)
}

func (s *CommunicationSession) sendEnd() {
	request := model.R_TALK_PHASE_END
	if s.request == model.R_WHISPER {
		request = model.R_WHISPER_PHASE_END
	}
	s.send(request, nil)
	s.game.obs.OnPhase(s.game.id, request)
}

func (s *CommunicationSession) sendTalk(talk model.Talk) {
	request := model.R_TALK_BROADCAST
	if s.request == model.R_WHISPER {
		request = model.R_WHISPER_BROADCAST
	}
	s.send(request, &talk)
}

func (s *CommunicationSession) send(request model.Request, talk *model.Talk) {
	for _, agent := range s.agents {
		info := s.game.buildInfo(agent)
		packet := model.Packet{
			Request: &request,
			Info:    &info,
		}
		if talk != nil {
			if request == model.R_TALK_BROADCAST {
				packet.NewTalk = talk
			} else {
				packet.NewWhisper = talk
			}
		}
		if _, err := agent.SendPacket(packet, s.game.ruleset.ActionTimeout(), s.game.ruleset.ResponseTimeout(), s.game.ruleset.AcceptableTimeout()); err != nil {
			slog.Error("パケットの送信に失敗しました", "id", s.game.id, "agent", agent.String(), "request", request.String(), "error", err)
		}
	}
}

func (s *CommunicationSession) validateSubmission(submission *TalkSubmission) bool {
	agent := submission.Agent
	text := submission.Text

	if text == model.T_OVER {
		return true
	}

	if !s.canAgentTalk(agent) {
		slog.Warn("残り発言回数または文字数が0のため拒否しました", "id", s.game.id, "agent", agent.String())
		return false
	}

	return true
}

func (s *CommunicationSession) listenForTalks(ctx context.Context, agent *model.Agent, talkChannel chan<- *TalkSubmission) error {
	// String() は値レシーバで HasError も読むため、配信goroutineと競合しないよう名前だけを使う
	name := agent.GameName
	for {
		select {
		case msg := <-agent.ReadChannel():
			if msg.Err != nil {
				slog.Warn("エージェントの接続でエラーが発生したためリスンを終了します", "id", s.game.id, "agent", name, "error", msg.Err)
				submission := &TalkSubmission{Agent: agent, Err: msg.Err, Time: time.Now()}
				select {
				case talkChannel <- submission:
				case <-ctx.Done():
				}
				return msg.Err
			}

			raw := strings.TrimSpace(string(msg.Data))
			if raw == "" {
				continue
			}

			// ターンベースと同じ解析で {"response","note"} 形式を分離する。
			// noteを本文へ混入させないため、ここで必ずパースを通す。
			text, note, expression := parseAgentResponse(raw)
			text = strings.TrimSpace(text)

			submission := &TalkSubmission{
				Agent:      agent,
				Text:       text,
				Note:       note,
				Expression: expression,
				Time:       time.Now(),
			}

			select {
			case talkChannel <- submission:
				slog.Info("トークを受信しました", "id", s.game.id, "agent", name, "text", text)
			case <-ctx.Done():
				return nil
			}

			// response内のOverも素のOverと同じくリスナーを終了させる
			if text == model.T_OVER {
				slog.Info("エージェントがOverを送信しました", "id", s.game.id, "agent", name)
				return nil
			}

		case <-agent.Done():
			// 切断前に届いていた発言を先に処理する
			if len(agent.ReadChannel()) > 0 {
				continue
			}
			slog.Warn("エージェントの接続が切断されたためリスンを終了します", "id", s.game.id, "agent", name, "error", agent.TerminalError())
			select {
			case talkChannel <- &TalkSubmission{Agent: agent, Disconnected: true, Time: time.Now()}:
			case <-ctx.Done():
			}
			return agent.TerminalError()

		case <-ctx.Done():
			return nil
		}
	}
}
