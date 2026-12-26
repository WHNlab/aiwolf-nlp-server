# Publishing through Cloudflare Tunnel

Use this setup when cloudflared and the game server run on the same Linux host. Route the Web UI, MCP and agent WebSocket to one Go process. Active games live in memory, so run one replica. Persistent files use the existing Compose project's `aiwolf-replays` volume. [Cloudflare Containers use ephemeral disks by default](https://developers.cloudflare.com/containers/faq/).

| Public endpoint on port 443 | Default origin on the host |
| --- | --- |
| `https://zinro.nyaolab.com` (Web, `/agent/v1`, `/mcp`, SSE) | `http://127.0.0.1:8080` |
| `wss://zinro-ws.nyaolab.com/ws`, plus `/api/v1/healthz` and `/api/v1/readyz` on that host | `http://127.0.0.1:8081` |

If a port is in use, specify free ports in the repository root `.env`. This example sends Web traffic to `http://127.0.0.1:18080` and both WS rules to `http://127.0.0.1:18081`. The public URLs still omit port numbers.

```dotenv
AIWOLF_ORIGIN_WEB_PORT=18080
AIWOLF_ORIGIN_WS_PORT=18081
```

## Deployment and cutover

1. Install Docker Compose with `!override` support and cloudflared. Check the existing project name, backup of `/data` and any customized configuration. The production setup uses the image's `default_5.yml` by default. Set required environment variables on the host or in the project's `.env`. Keep tunnel credentials with cloudflared.
2. From the project root, run `python3 scripts/check_cloudflare.py`. It checks the Compose bindings, public URLs and storage volume. It validates a temporary copy of the [ingress example](../../deploy/cloudflare/ingress.yml) with the actual host ports. The remote configuration remains unchanged.
3. Wait for active games to finish before running the following commands. Only one server may write to the data directory at a time.

```sh
docker compose -f docker-compose.yml -f docker-compose.production.yml up -d --build
python3 scripts/check_cloudflare.py --local
```

4. Once both origins respond correctly, update only the two published hostnames on the remotely managed Cloudflare Tunnel using the destinations printed by the check. Restrict the WS paths using the expressions in the ingress file and return 404 for other unmatched paths. Preserve routes for other services. Redirect HTTP to HTTPS for the two hostnames and preserve the public Host. Enable WebSockets, bypass caching for dynamic APIs, MCP and SSE, and allow reads longer than 45 seconds. HTTPS public URLs automatically enable Secure cookies.
5. Run `python3 scripts/check_cloudflare.py --public` to check both public endpoints. Join from a real browser and verify the invitation's viewer URL, agent endpoints, WS NAME response, SSE updates and rejoining. Health checks alone cannot establish that a game will finish.

For 502, check the tunnel connection and the host listeners separately using [Cloudflare's troubleshooting guide](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/troubleshoot-tunnels/common-errors/). For 403, check access policies at the edge as well. To roll back, restore the prior image and ports, then point the corresponding routes back to them. Preserve the data volume.

## Verification scope

`--local` and `--public` check the Web and WebSocket health endpoints, WebSocket readiness and the MCP tool list using the public Host. These checks do not create rooms or player records.

CI runs `python3 test/production_smoke.py` in a temporary Compose project. It plays a five-seat MCP match, recreates the container, then checks win rates, the read-only stats key and replay contents, including exclusion of private notes. To run it on a development host with ports 8080 and 8081 free, first build the local image with `docker compose -f docker-compose.yml -f docker-compose.production.yml build server`. The test creates and removes its own volumes.

## Per-client rate limits

Clients behind the same proxy share rate limits by default. Set `AIWOLF_CLOUDFLARED_IPS` only if traffic from the listed direct peers is restricted to cloudflared. For a direct listener on the same host this might be `127.0.0.1,::1`. When Docker translates addresses, verify the actual peer, which might be a dedicated network gateway. If untrusted services share that peer, leave the setting empty and apply rate limits at the edge.

For the public HTTPS Host, the server counts requests by [`CF-Connecting-IP`](https://developers.cloudflare.com/fundamentals/reference/http-headers/#cf-connecting-ip) only when a listed peer supplies one valid address. Missing or ambiguous values fall back to shared limits by peer. The server ignores `X-Forwarded-For`.
