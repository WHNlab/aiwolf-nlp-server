package matchmaking

import (
	"errors"
	"log/slog"
	"math/rand/v2"
	"sync"

	"github.com/aiwolfdial/aiwolf-nlp-server/model"
)

type WaitingRoom struct {
	agentCount  int
	selfMatch   bool
	mu          sync.Mutex
	connections sync.Map
}

func NewWaitingRoom(config model.Config) *WaitingRoom {
	return &WaitingRoom{
		agentCount: config.Game.AgentCount,
		selfMatch:  config.Matching.SelfMatch,
	}
}

func (wr *WaitingRoom) AddConnection(team string, connection model.Connection) {
	// チーム毎の値はスライスで、追加は読み書きを伴う。同一チームの同時接続（自己対戦など）で
	// 背後の配列を競合させたり要素を取りこぼさないよう直列化する。
	wr.mu.Lock()
	value, _ := wr.connections.LoadOrStore(team, []model.Connection{})
	connections := value.([]model.Connection)

	updatedConnections := append(connections, connection)
	wr.connections.Store(team, updatedConnections)
	wr.mu.Unlock()

	slog.Info("新しいクライアントが待機部屋に追加されました", "team", team, "remote_addr", connection.Conn.RemoteAddr().String())

	// 待機中に切断された接続はマッチの成立計算を腐らせるため、切断を監視して部屋から除く。
	// 監視の開始はStoreの後にし、追加前に切断済みの接続も確実に拾う。
	wr.watchDone(team, connection)
}

func (wr *WaitingRoom) watchDone(team string, connection model.Connection) {
	done := connection.Done()
	if done == nil {
		// テスト等で手組みされた接続には読み取りgoroutineがなく、doneも閉じない
		return
	}
	go func() {
		<-done
		wr.mu.Lock()
		defer wr.mu.Unlock()
		value, exists := wr.connections.Load(team)
		if !exists {
			return
		}
		connections := value.([]model.Connection)
		remaining := make([]model.Connection, 0, len(connections))
		found := false
		for _, c := range connections {
			if c.Conn == connection.Conn {
				found = true
				continue
			}
			remaining = append(remaining, c)
		}
		// 取り出し済みの接続はゲーム側が閉じるため触らない
		if !found {
			return
		}
		connection.Conn.Close()
		if len(remaining) > 0 {
			wr.connections.Store(team, remaining)
		} else {
			wr.connections.Delete(team)
		}
		slog.Info("切断された接続を待機部屋から削除しました", "team", team)
	}()
}

// aliveConnections は切断済みの接続を部屋から取り除いた待機リストを返す。
// 呼び出し元はwr.muを保持していること。取り出し時に腐った接続を渡さないための掃除。
func (wr *WaitingRoom) aliveConnections(team string) []model.Connection {
	value, exists := wr.connections.Load(team)
	if !exists {
		return nil
	}
	connections := value.([]model.Connection)
	alive := make([]model.Connection, 0, len(connections))
	for _, c := range connections {
		done := c.Done()
		if done == nil {
			alive = append(alive, c)
			continue
		}
		select {
		case <-done:
			c.Conn.Close()
		default:
			alive = append(alive, c)
		}
	}
	if len(alive) != len(connections) {
		if len(alive) > 0 {
			wr.connections.Store(team, alive)
		} else {
			wr.connections.Delete(team)
		}
	}
	return alive
}

// 待機中のチーム名を返す。マッチオプティマイザへのチーム登録に使う。
func (wr *WaitingRoom) Teams() []string {
	var teams []string
	wr.connections.Range(func(key, _ any) bool {
		teams = append(teams, key.(string))
		return true
	})
	return teams
}

// TakeConnectionsIfReady はマッチに必要な接続をまとめて取り出す。
// 同一チームが複数枠に出る場合もあるため、マッチ全体でチーム毎の必要数を数え、
// 生存接続が足りてから取り出す。検証途中で失敗しても接続を失わない。
func (wr *WaitingRoom) TakeConnectionsIfReady(match map[model.Role][]string) (map[model.Role][]model.Connection, bool) {
	wr.mu.Lock()
	defer wr.mu.Unlock()

	needed := make(map[string]int)
	for _, teams := range match {
		for _, team := range teams {
			if team == "" {
				// 未登録チームはマッチを成立させない
				return nil, false
			}
			needed[team]++
		}
	}

	alive := make(map[string][]model.Connection, len(needed))
	for team, count := range needed {
		conns := wr.aliveConnections(team)
		if len(conns) < count {
			return nil, false
		}
		alive[team] = conns
	}

	roleMapConns := make(map[model.Role][]model.Connection)
	cursors := make(map[string]int, len(needed))
	for role, teams := range match {
		for _, team := range teams {
			i := cursors[team]
			cursors[team] = i + 1
			roleMapConns[role] = append(roleMapConns[role], alive[team][i])
		}
	}
	for team, taken := range cursors {
		rest := alive[team][taken:]
		if len(rest) > 0 {
			wr.connections.Store(team, rest)
		} else {
			wr.connections.Delete(team)
		}
	}
	slog.Info("スケジュールされたマッチの接続を取得しました")
	return roleMapConns, true
}

func (wr *WaitingRoom) GetConnections() ([]model.Connection, error) {
	wr.mu.Lock()
	defer wr.mu.Unlock()
	connections := []model.Connection{}
	ready := false

	if wr.selfMatch {
		wr.connections.Range(func(key, _ any) bool {
			team := key.(string)
			conns := wr.aliveConnections(team)

			if len(conns) >= wr.agentCount {
				connections = append(connections, conns[:wr.agentCount]...)

				if len(conns) > wr.agentCount {
					wr.connections.Store(team, conns[wr.agentCount:])
				} else {
					wr.connections.Delete(team)
				}
				ready = true
				return false
			}
			return true
		})
	} else {
		// 途中で切断されても取り出し済みの接続を失わないよう、生存確認は選定前の一度だけにする
		alive := make(map[string][]model.Connection)
		var teams []string
		wr.connections.Range(func(key, _ any) bool {
			team := key.(string)
			conns := wr.aliveConnections(team)
			if len(conns) > 0 {
				alive[team] = conns
				teams = append(teams, team)
			}
			return true
		})

		if len(teams) >= wr.agentCount {
			rand.Shuffle(len(teams), func(i, j int) {
				teams[i], teams[j] = teams[j], teams[i]
			})

			for _, team := range teams[:wr.agentCount] {
				conns := alive[team]
				connections = append(connections, conns[0])

				if len(conns) > 1 {
					wr.connections.Store(team, conns[1:])
				} else {
					wr.connections.Delete(team)
				}
			}
			ready = true
		}
	}

	if !ready {
		return nil, errors.New("待機部屋内の接続が不足しています")
	}
	slog.Info("マッチの接続を取得しました")
	return connections, nil
}
