import io
import json
import unittest
import urllib.error
from contextlib import redirect_stdout
from unittest.mock import patch

from scripts import check_cloudflare as check


class CloudflareTest(unittest.TestCase):
    def setUp(self):
        self.web = dict(host_ip="127.0.0.1", target=8080, published="18080", protocol="tcp")
        self.ws = dict(host_ip="127.0.0.1", target=8081, published="18081", protocol="tcp")

    def test_bindings_follow_container_targets(self):
        result = check.origins([self.ws, self.web])
        self.assertEqual(result, {8080: "http://127.0.0.1:18080", 8081: "http://127.0.0.1:18081"})

    def test_reject_unsafe_or_ambiguous_bindings(self):
        for change in (dict(host_ip="0.0.0.0"), dict(protocol="udp"), dict(target=8081),
                       dict(published="18081"), dict(published="6666"), dict(published="6667"),
                       dict(published="0"), dict(published="65536"), dict(published="8000-8001")):
            with self.subTest(change=change), self.assertRaises(ValueError):
                check.origins([dict(self.web, **change), self.ws])
        with self.assertRaises(ValueError):
            check.origins([self.web, self.ws, self.web])

    def test_probes_identify_themselves(self):
        requests = []

        def respond(req, timeout):
            if req.get_header("User-agent") != "AIWolf-Healthcheck/1.0":
                raise urllib.error.HTTPError(req.full_url, 403, "Forbidden", {}, None)
            requests.append((req.get_method(), req.full_url))
            if req.full_url.endswith("/mcp"):
                self.assertEqual(json.loads(req.data)["method"], "tools/list")
                self.assertEqual(req.get_header("Origin"), check.WEB)
                tools = ("join_game", "get_state", "wait_for_action", "act", "get_stats")
                payload = {"result": {"tools": [{"name": name} for name in tools]}}
            else:
                payload = {"status": "ready" if req.full_url.endswith("/readyz") else "ok"}
            response = io.BytesIO(json.dumps(payload).encode())
            response.status = 200
            return response

        with patch("urllib.request.urlopen", side_effect=respond), redirect_stdout(io.StringIO()):
            self.assertTrue(check.health(check.WEB, check.WS))
        self.assertEqual(requests, [("GET", check.WEB + "/api/v1/healthz"),
                                    ("GET", check.WS + "/api/v1/healthz"),
                                    ("GET", check.WS + "/api/v1/readyz"),
                                    ("POST", check.WEB + "/mcp")])
