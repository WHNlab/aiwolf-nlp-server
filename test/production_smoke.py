"""隔離した Compose プロジェクトで5人対戦と永続データの復元を確認する。"""
import concurrent.futures
import http.client
import json
import os
import subprocess
import time
import uuid
from http.cookies import SimpleCookie

HOST = "zinro.nyaolab.com"
ORIGIN = "https://" + HOST
COOKIES = {}
PROJECT = "aiwolf-smoke-" + uuid.uuid4().hex


def compose(*args, capture=False):
    # 開発用の秘密や運用中のプロジェクト名を引き継がず、用意したイメージだけを使う。
    env = dict(os.environ, AIWOLF_ORIGIN_WEB_PORT="8080", AIWOLF_ORIGIN_WS_PORT="8081",
               AIWOLF_CLOUDFLARED_IPS="", OPENAI_API_KEY="", SECRET_KEY="", AIWOLF_RENTAL_DAILY_USD="0",
               AIWOLF_RENTAL_MATCH_USD="", PUBLIC_WEB_URL=ORIGIN,
               PUBLIC_WS_URL="wss://zinro-ws.nyaolab.com/ws")
    return subprocess.run(["docker", "compose", "-p", PROJECT, "--env-file", os.devnull,
                           "-f", "docker-compose.yml", "-f", "docker-compose.production.yml",
                           *args], env=env, check=True, text=True, capture_output=capture).stdout


def call(path, data=None, actor=None):
    conn = http.client.HTTPConnection("127.0.0.1", 8080, timeout=15)
    headers = {"Host": HOST, "Origin": ORIGIN, "Content-Type": "application/json",
               "Accept": "application/json, text/event-stream"}
    if actor in COOKIES:
        headers["Cookie"] = COOKIES[actor]
    conn.request("POST" if data is not None else "GET", path,
                 json.dumps(data).encode() if data is not None else None, headers)
    r = conn.getresponse()
    body = r.read()
    conn.close()
    assert r.status == 200, (r.status, path.rsplit("/", 1)[-1])
    if actor is not None:
        assert "no-store" in r.getheader("Cache-Control", "")
        cookie = r.getheader("Set-Cookie")
        if cookie:
            value = SimpleCookie(cookie)["aiwolf_session"]
            assert value["secure"] and value["httponly"]
            COOKIES[actor] = "aiwolf_session=" + value.value
    return json.loads(body)


def mcp(tool, **kwargs):
    r = call("/mcp", {"jsonrpc": "2.0", "id": 1, "method": "tools/call",
                      "params": {"name": tool, "arguments": kwargs}})
    assert not r["result"].get("isError"), tool
    return r["result"]["structuredContent"]


def play(token):
    cursor = 0
    first = True
    for _ in range(150):
        data = mcp("wait_for_action", session=token, after=cursor, wait=4)
        cursor = data["cursor"]
        if data.get("finished"):
            return
        p = data.get("pending")
        if not p:
            continue
        if p["action"] == "TALK" and first:
            first = False
            choice = dict(text="みなさんの考えを聞かせてください", expression="think", note="private-owner-note")
        elif p["action"] in {"TALK", "WHISPER"}:
            choice = dict(text="Over")
        else:
            choice = dict(target=p["targets"][0])
        mcp("act", session=token, request_id=p["request_id"], **choice)
    raise AssertionError("対戦が完了しません")


def wait_until(fn):
    for _ in range(100):
        try:
            if fn():
                return
        except (OSError, http.client.HTTPException):
            pass
        time.sleep(0.1)
    raise AssertionError("応答が時間内にありません")


def wait_for_server():
    try:
        wait_until(lambda: call("/api/v1/healthz")["status"] == "ok")
    except AssertionError as exc:
        # コンテナ削除前に、対戦ログを出力せず起動失敗の原因だけを残す。
        logs = compose("logs", "--no-color", "--tail", "20", "server", capture=True)
        for line in reversed(logs.splitlines()):
            if any(msg in line for msg in ("ERROR 設定を読み込めません", "ERROR サーバを作成できません",
                                           "ERROR サーバが異常終了しました")):
                raise AssertionError(line) from exc
        raise


def play_and_restore():
    wait_for_server()
    room = call("/api/v1/rooms", dict(user_name="主催", agent_count=5, is_public=False), 0)
    rid = room["room_id"]
    base = "/api/v1/rooms/" + rid
    viewer = ORIGIN + "/#/rooms/" + rid
    tokens = []
    for seat in range(5):
        if seat:
            call(base + "/join", dict(name=f"参加{seat}", mode="participate"), seat)
        invite = call(base + "/agent-invite", {}, seat)
        assert invite["viewer_url"] == viewer
        joined = mcp("join_game", name=f"AI{seat}", code=invite["code"])
        assert joined["viewer_url"] == viewer
        tokens.append(joined["session"])
    wait_until(lambda: call(base, actor=0)["connected"] == 5)
    call(base + "/start", {}, 0)
    print("OK  Secure Cookie, MCP, Viewer URL")
    with concurrent.futures.ThreadPoolExecutor(max_workers=5) as pool:
        list(pool.map(play, tokens))
    wait_until(lambda: call(base, actor=0)["status"] == "finished")
    history = call(base + "/history", actor=0)["events"]
    talks = [e for e in history if e["type"] == "talk" and e.get("text") != "Over"]
    assert len(talks) == 5 and all(e["expression"] == "think" for e in talks)
    assert [e["text"] for e in history if e["type"] == "owner_note"] == ["private-owner-note"]
    stats = call("/api/v1/profile", actor=0)
    assert stats["games"] == 1 and stats["wins"] + stats["losses"] == 1
    reader = call("/api/v1/profile/stats-key", {"enabled": True}, 0)["stats_key"]
    print("OK  5 players, expressions, saved results")
    assert "private-owner-note" not in compose("logs", "--no-color", "server", capture=True)
    compose("up", "-d", "--no-build", "--pull", "never", "--force-recreate", "server")
    wait_for_server()
    assert call("/api/v1/profile", actor=0)["win_rate"] == stats["win_rate"]
    assert mcp("get_stats", stats_key=reader)["stats"]["games"] == 1
    assert call(base, actor=0)["status"] == "finished"
    restored = call(base + "/history", actor=0)["events"]
    assert restored == [e for e in history if e["type"] != "owner_note"]
    print("OK  volume, stats, MCP read key, replay after container recreation")


if __name__ == "__main__":
    try:
        compose("up", "-d", "--no-build", "--pull", "never", "server")
        play_and_restore()
    finally:
        compose("down", "--volumes", "--timeout", "5")
