"""本番設定と公開ルートを確認する。設定の書き換えやサービスの起動は行わない。"""

import argparse
import json
import pathlib
import subprocess
import sys
import urllib.error
import urllib.request

ROOT = pathlib.Path(__file__).resolve().parents[1]
WEB = "https://zinro.nyaolab.com"
WS = "https://zinro-ws.nyaolab.com"
LOCAL_WEB = "http://127.0.0.1:8080"
LOCAL_WS = "http://127.0.0.1:8081"


def run(*args):
    # Compose の展開結果には秘密が含まれ得るため、全体を画面やログに出さない。
    return subprocess.run(args, cwd=ROOT, text=True, stdout=subprocess.PIPE,
                          check=True).stdout


def configuration():
    cfg = json.loads(run("docker", "compose", "-f", "docker-compose.yml",
                         "-f", "docker-compose.production.yml", "config", "--format", "json"))
    service = cfg["services"]["server"]
    ports = [(p.get("host_ip"), str(p["published"]), p["target"]) for p in service["ports"]]
    if sorted(ports) != [("127.0.0.1", "8080", 8080), ("127.0.0.1", "8081", 8081)]:
        raise ValueError("本番用のポートが一致しません")
    env = service["environment"]
    expected = {"PORT": "8081", "WEB_PORT": "8080", "PUBLIC_WEB_URL": WEB,
                "PUBLIC_WS_URL": "wss://zinro-ws.nyaolab.com/ws", "AIWOLF_DATA_DIR": "/data"}
    for key, value in expected.items():
        if env.get(key) != value:
            raise ValueError(f"本番設定が一致しません {key}")
    if not any(v["target"] == "/data" and v["type"] == "volume" for v in service["volumes"]):
        raise ValueError("永続ボリュームがありません")
    print("OK  Compose")
    tunnel = ("cloudflared", "tunnel", "--config", "deploy/cloudflare/ingress.yml", "ingress")
    run(*tunnel, "validate")
    for url, service in [(WEB + "/", LOCAL_WEB), (WEB + "/mcp", LOCAL_WEB),
                         (WEB + "/agent/v1/wait", LOCAL_WEB), (WS + "/ws?room_id=TEST", LOCAL_WS),
                         (WS + "/api/v1/healthz", LOCAL_WS), (WS + "/api/v1/games", "http_status:404")]:
        if f"service: {service}" not in run(*tunnel, "rule", url):
            raise ValueError(f"転送先が一致しません {url}")
    print("OK  cloudflared ingress")


def health(web, ws):
    failed = False
    for origin in (web, ws):
        try:
            with urllib.request.urlopen(origin + "/api/v1/healthz", timeout=10) as response:
                if response.status != 200 or json.load(response).get("status") != "ok":
                    raise ValueError("応答が不正です")
            print(f"OK  {origin}")
        except (OSError, ValueError) as exc:
            print(f"NG  {origin}  {exc}", file=sys.stderr)
            failed = True
    return not failed


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--local", action="store_true", help="起動中の転送先を確認する")
    parser.add_argument("--public", action="store_true", help="公開 HTTPS の応答も確認する")
    args = parser.parse_args()
    configuration()
    ok = True
    if args.local:
        ok = health(LOCAL_WEB, LOCAL_WS)
    if args.public:
        ok = health(WEB, WS) and ok
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main())
