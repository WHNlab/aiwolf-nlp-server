"""本番設定と公開ルートを確認する。設定の書き換えやサービスの起動は行わない。"""

import argparse
import json
import pathlib
import re
import subprocess
import sys
import tempfile
import urllib.request

ROOT = pathlib.Path(__file__).resolve().parents[1]
WEB = "https://zinro.nyaolab.com"
WS = "https://zinro-ws.nyaolab.com"
# Cloudflare が既定の Python-urllib を拒否する場合も、検査元を明示してアクセスする。
USER_AGENT = "AIWolf-Healthcheck/1.0"


def run(*args):
    # Compose の展開結果には秘密が含まれ得るため、全体を画面やログに出さない。
    return subprocess.run(args, cwd=ROOT, text=True, stdout=subprocess.PIPE,
                          check=True).stdout


def origins(ports):
    bindings = {}
    for p in ports:
        port = str(p.get("published", ""))
        if (p.get("host_ip") != "127.0.0.1" or p.get("protocol", "tcp") != "tcp"
                or not re.fullmatch(r"[1-9][0-9]{0,4}", port) or int(port) > 65535
                or port in {"6666", "6667"}):
            raise ValueError("本番用のポートが不正です")
        bindings[p["target"]] = f"http://127.0.0.1:{port}"
    if len(ports) != 2 or set(bindings) != {8080, 8081} or bindings[8080] == bindings[8081]:
        raise ValueError("Web と WebSocket の転送先を別々に指定してください")
    return bindings


def check_ingress(bindings):
    # サンプルを上書きせず、ホスト上で実際に使うポートでパスの振り分けを検証する。
    template = (ROOT / "deploy/cloudflare/ingress.yml").read_text(encoding="utf-8")
    config = re.sub(r"(?m)service: http://127\.0\.0\.1:(808[01])$",
                    lambda m: "service: " + bindings[int(m[1])], template)
    web, ws = bindings[8080], bindings[8081]
    with tempfile.TemporaryDirectory() as tmp:
        path = pathlib.Path(tmp) / "ingress.yml"
        path.write_text(config, encoding="utf-8")
        tunnel = ("cloudflared", "tunnel", "--config", str(path), "ingress")
        run(*tunnel, "validate")
        for url, service in [(WEB + "/", web), (WEB + "/mcp", web),
                             (WEB + "/agent/v1/wait", web), (WS + "/ws?room_id=TEST", ws),
                             (WS + "/api/v1/healthz", ws), (WS + "/api/v1/readyz", ws),
                             (WS + "/api/v1/games", "http_status:404")]:
            output = run(*tunnel, "rule", url)
            if f"service: {service}" not in (line.strip() for line in output.splitlines()):
                raise ValueError(f"転送先が一致しません {url}")
    print("OK  cloudflared ingress")


def configuration():
    cfg = json.loads(run("docker", "compose", "-f", "docker-compose.yml",
                         "-f", "docker-compose.production.yml", "config", "--format", "json"))
    service = cfg["services"]["server"]
    bindings = origins(service["ports"])
    env = service["environment"]
    expected = {"PORT": "8081", "WEB_PORT": "8080", "PUBLIC_WEB_URL": WEB,
                "PUBLIC_WS_URL": "wss://zinro-ws.nyaolab.com/ws", "AIWOLF_DATA_DIR": "/data"}
    for key, value in expected.items():
        if env.get(key) != value:
            raise ValueError(f"本番設定が一致しません {key}")
    if not any(v["target"] == "/data" and v["type"] == "volume" for v in service["volumes"]):
        raise ValueError("永続ボリュームがありません")
    print(f"OK  Compose  Web {bindings[8080]}  WS {bindings[8081]}")
    check_ingress(bindings)
    return bindings[8080], bindings[8081]


def health(web, ws):
    failed = False
    for origin, path, status in [(web, "healthz", "ok"), (ws, "healthz", "ok"), (ws, "readyz", "ready")]:
        url = f"{origin}/api/v1/{path}"
        try:
            req = urllib.request.Request(url, headers={"User-Agent": USER_AGENT})
            with urllib.request.urlopen(req, timeout=10) as response:
                result = json.load(response)
                if response.status != 200 or not isinstance(result, dict) or result.get("status") != status:
                    raise ValueError("応答が不正です")
            print(f"OK  {url}")
        except (OSError, ValueError) as exc:
            print(f"NG  {url}  {exc}", file=sys.stderr)
            failed = True
    # ルームやセッションを作らずに、Host の転送と MCP の経路を確認する。
    url = web + "/mcp"
    req = urllib.request.Request(url, data=b'{"jsonrpc":"2.0","method":"tools/list","id":1}', headers={
        "Content-Type": "application/json", "Accept": "application/json, text/event-stream",
        "Origin": WEB, "Host": WEB.removeprefix("https://"), "User-Agent": USER_AGENT,
    })
    try:
        with urllib.request.urlopen(req, timeout=10) as response:
            names = {tool["name"] for tool in json.load(response)["result"]["tools"]}
            if not {"join_game", "get_state", "wait_for_action", "act", "get_stats"} <= names:
                raise ValueError("必要なツールがありません")
        print(f"OK  {url}")
    except (OSError, ValueError, TypeError, KeyError) as exc:
        print(f"NG  {url}  {exc}", file=sys.stderr)
        failed = True
    return not failed


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--local", action="store_true", help="起動中の転送先を確認する")
    parser.add_argument("--public", action="store_true", help="公開 HTTPS の応答も確認する")
    args = parser.parse_args()
    local_web, local_ws = configuration()
    ok = True
    if args.local:
        ok = health(local_web, local_ws)
    if args.public:
        ok = health(WEB, WS) and ok
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main())
