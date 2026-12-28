"""Offline tests for colab_yoga_server.py (run: python -m unittest server/test_server.py)."""
import asyncio
import functools
import gzip
import hashlib
import contextlib
import http.server
import importlib.util
import io
import json
import os
import re
import socket
import struct
import subprocess
import sys
import tempfile
import threading
import time
import types
import unittest
import urllib.request
from datetime import datetime, timezone
from unittest import mock

import httpx
from fastapi.testclient import TestClient

HERE = os.path.dirname(os.path.abspath(__file__))
spec = importlib.util.spec_from_file_location("colab_yoga_server", os.path.join(HERE, "colab_yoga_server.py"))
srv = importlib.util.module_from_spec(spec)
spec.loader.exec_module(srv)

if os.name == "nt":  # the boot scripts here are real processes; none may show a window
    subprocess.Popen = functools.partial(subprocess.Popen, creationflags=subprocess.CREATE_NO_WINDOW)

CONTRACT_STATUS_FIELDS = {
    "server_version", "runners_sha", "gpu_name", "vram_used_gb", "vram_total_gb", "ram_used_gb", "ram_total_gb",
    "disk_used_gb", "disk_total_gb", "uptime_seconds", "session_cu_used", "cu_burn_rate_per_hour",
    "idle_timeout_minutes", "idle_remaining_seconds", "loaded_model_ids", "is_downloading",
    "is_loading_vram", "task_progress", "task_message", "console_lines", "context_length", "llm_server",
    "use",
}
CONTRACT_LLM_FIELDS = {
    "state", "online", "alias", "model_id", "slots_total", "slots_busy", "n_ctx_per_slot", "tokens_seen",
    "last_active_age_s", "mcp_bridge",
}
CONTRACT_MCP_FIELDS = {"listening", "owner", "reachable", "error", "configured", "checked_age_s"}

HUIHUI_ALIAS = "Huihui-Qwen3.8-Flash-Next-abliterated-v2-UD-Q4_K_XL"
TEST_TOKEN = "test-token-0123456789"
# the models of a typical runners file: slug -> the alias llama-server reports
SHIPPED_ALIASES = {
    "qwen38-huihui-v2": HUIHUI_ALIAS,
    "gemma4-31b": "Gemma-4-31B-it-ARA-Heretic-Q8_0",
    "qwen38-27b-rvn": "Qwen3.8-27B-RVN-Heretic-BF16",
    "glm53-flash": "GLM-5.3-Flash-Uncensored-GSQ-RCO-Q4",
}
ALIAS_TO_SLUG = {alias: slug for slug, alias in SHIPPED_ALIASES.items()}
HARDWARE = {
    "gpu_name": "NVIDIA RTX PRO 6000 Blackwell", "vram_used_gb": 1.5, "vram_total_gb": 95.6,
    "cu_burn_rate_per_hour": 10.05, "ram_used_gb": 10.0, "ram_total_gb": 176.0,
    "disk_used_gb": 20.0, "disk_total_gb": 200.0,
}


class FakeResponse(io.BytesIO):
    status = 200

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return False


class FakeOpener:
    """Stands in for the :8081 opener: maps URL suffix -> JSON body, or an exception."""

    def __init__(self, routes):
        self.routes = routes

    def open(self, url, timeout=None):
        for suffix, body in self.routes.items():
            if url.endswith(suffix):
                if isinstance(body, Exception):
                    raise body
                return FakeResponse(json.dumps(body).encode())
        raise OSError("no route " + url)


def reset_slot_state():
    srv._LLM_8081_FINGERPRINT = None
    srv._SILENT_SINCE = None
    srv.LLM_8081_STATE.update(state=srv.LlmState.OFF, alias="", model_id="", slots_total=0, slots_busy=0, n_ctx_per_slot=0,
                              tokens_seen=0, last_active_ts=0.0, checked_ts=0.0)


class SlotFingerprintTest(unittest.TestCase):
    def setUp(self):
        reset_slot_state()

    def sample(self, slots):
        with mock.patch.object(srv, "_local_opener", return_value=FakeOpener({"/slots": slots})):
            return srv._sample_llama_8081_slots()

    def idle_slot(self, **extra):
        return {"id": 0, "n_ctx": 262144, "is_processing": False, "n_past": 100, **extra}

    def test_first_answer_counts_then_unchanged_does_not(self):
        self.assertTrue(self.sample([self.idle_slot()]))
        self.assertFalse(self.sample([self.idle_slot()]))
        self.assertEqual(srv.LLM_8081_STATE["n_ctx_per_slot"], 262144)
        self.assertEqual(srv.LLM_8081_STATE["tokens_seen"], 100)

    def test_busy_slot_counts(self):
        self.sample([self.idle_slot()])
        self.assertTrue(self.sample([self.idle_slot(is_processing=True)]))
        self.assertEqual(srv.LLM_8081_STATE["slots_busy"], 1)

    def test_moved_token_counter_counts(self):
        self.sample([self.idle_slot()])
        self.assertTrue(self.sample([self.idle_slot(n_past=250)]))

    def test_n_decoded_used_when_n_past_missing(self):
        slot = {"id": 0, "is_processing": False, "n_decoded": 5}
        self.sample([slot])
        self.assertTrue(self.sample([{**slot, "n_decoded": 9}]))

    def test_id_task_change_counts_for_identical_short_requests(self):
        self.sample([self.idle_slot(id_task=7)])
        self.assertFalse(self.sample([self.idle_slot(id_task=7)]))
        self.assertTrue(self.sample([self.idle_slot(id_task=8)]))

    def test_slots_as_dict_wrapper(self):
        self.assertTrue(self.sample({"slots": [self.idle_slot()]}))
        self.assertEqual(srv.LLM_8081_STATE["slots_total"], 1)

    def test_flapping_server_does_not_count_as_activity_on_recovery(self):
        self.assertTrue(self.sample([self.idle_slot(id_task=3)]))
        with mock.patch.object(srv, "_local_opener", return_value=FakeOpener({"/slots": OSError("down")})):
            self.assertFalse(srv._sample_llama_8081_slots())
        self.assertEqual(srv.LLM_8081_STATE["slots_total"], 0)
        self.assertFalse(self.sample([self.idle_slot(id_task=3)]))
        self.assertEqual(srv.LLM_8081_STATE["slots_total"], 1)

    def test_strata_slots_and_v1_status_track_identical_requests_and_health_loaded(self):
        strata_slot = [{"id": 0, "n_ctx": 262144, "is_processing": False, "n_prompt_tokens": 50}]
        st1 = {"service": "strata", "loaded": True, "activity": {"requests": 2, "in_flight": 0, "last_request_at": 1000}}
        st2 = {"service": "strata", "loaded": True, "activity": {"requests": 3, "in_flight": 0, "last_request_at": 1005}}
        with mock.patch.object(srv, "_local_opener", return_value=FakeOpener({"/slots": strata_slot, "/v1/status": st1})):
            self.assertTrue(srv._sample_llama_8081_slots())
            self.assertFalse(srv._sample_llama_8081_slots())
        with mock.patch.object(srv, "_local_opener", return_value=FakeOpener({"/slots": strata_slot, "/v1/status": st2})):
            self.assertTrue(srv._sample_llama_8081_slots())

        srv.reset_status_caches()
        with mock.patch.object(srv, "_local_opener", return_value=FakeOpener({
            "/health": {"status": "ok", "loaded": True, "service": "strata"},
            "/v1/models": {"data": [{"id": HUIHUI_ALIAS}]},
        })), mock.patch.object(srv, "runner_alias_to_id", return_value=ALIAS_TO_SLUG):
            probed = srv._probe_kernel_llama_8081()
            self.assertEqual(probed, (srv.Answer.READY, HUIHUI_ALIAS, "qwen38-huihui-v2"))

    def test_kill_8081_stops_pgid_file_and_all_supported_engines(self):
        with tempfile.TemporaryDirectory() as tmp:
            pgid_path = os.path.join(tmp, ".llm_8081.pgid")
            with open(pgid_path, "w", encoding="utf-8") as f:
                f.write("42424")
            calls = []
            with mock.patch.object(srv, "LLM_PGID_FILE", pgid_path), \
                 mock.patch.object(srv.subprocess, "run", side_effect=lambda cmd, **kw: calls.append(cmd)), \
                 mock.patch.object(srv.os, "killpg", create=True) as mock_killpg, \
                 mock.patch.object(srv, "PROC_DIR", os.path.join(tmp, "proc")), \
                 mock.patch.object(srv.os, "getpgrp", return_value=11111, create=True):
                srv._kill_llama_8081()
            mock_killpg.assert_called_once_with(42424, srv.signal.SIGTERM)
            self.assertFalse(os.path.exists(pgid_path))
            patterns = [c[-1] for c in calls]
            self.assertEqual(patterns, ["llama-server.*8081", "serve/server.py.*8081", "strata.*--pack"])


class UptimeTest(unittest.TestCase):
    def setUp(self):
        self._saved = srv._RUNTIME_ASSIGNED_TS
        srv._RUNTIME_ASSIGNED_TS = None
        self.tmp = tempfile.TemporaryDirectory()
        self.log = os.path.join(self.tmp.name, "app.log")

    def tearDown(self):
        srv._RUNTIME_ASSIGNED_TS = self._saved
        self.tmp.cleanup()

    def write_log(self, lines):
        with open(self.log, "w", encoding="utf-8", newline="\n") as f:
            f.write("\n".join(lines) + "\n")

    def test_first_kernel_started_line_wins(self):
        self.write_log([
            json.dumps({"time": "2025-01-01T00:00:00Z", "msg": "Jupyter booting"}),
            json.dumps({"time": "2025-01-01T10:00:00.123456789Z", "msg": "Kernel started: abc"}),
            json.dumps({"time": "2025-01-01T11:00:00Z", "msg": "Kernel started: def"}),
        ])
        expected = datetime(2025, 1, 1, 10, 0, 0, 123456, tzinfo=timezone.utc).timestamp()
        self.assertAlmostEqual(srv._runtime_assigned_ts(self.log), expected, places=3)

    def test_uptime_is_seconds_since_assignment_not_server_start(self):
        assigned = time.time() - 3600
        stamp = datetime.fromtimestamp(assigned, timezone.utc).isoformat()
        self.write_log([json.dumps({"time": stamp, "msg": "Kernel started"})])
        with mock.patch.object(srv, "BOOT_TIME", time.time() - 60):
            up = srv._runtime_uptime_seconds(self.log)
        self.assertAlmostEqual(up, 3600, delta=3)

    def test_missing_log_falls_back_to_server_boot(self):
        with mock.patch.object(srv, "BOOT_TIME", time.time() - 120):
            up = srv._runtime_uptime_seconds(os.path.join(self.tmp.name, "absent.log"))
        self.assertAlmostEqual(up, 120, delta=3)

    def test_log_without_kernel_started_falls_back(self):
        self.write_log([json.dumps({"time": "2025-01-01T00:00:00Z", "msg": "other"}), "not json"])
        self.assertIsNone(srv._runtime_assigned_ts(self.log))


class CuBurnTest(unittest.TestCase):
    def test_table(self):
        for name, rate in [("NVIDIA H100 80GB", 11.78), ("NVIDIA RTX PRO 6000 Blackwell", 10.05),
                           ("A100-SXM4-40GB", 5.37), ("NVIDIA L4", 1.71), ("Tesla T4", 1.17),
                           ("Tesla V100", 3.80), ("unknown", 1.50)]:
            self.assertEqual(srv.estimate_cu_burn_rate(name), rate, name)


class IdleSettingTest(unittest.TestCase):
    def test_a_server_started_anew_keeps_to_what_it_was_set_to(self):
        with tempfile.TemporaryDirectory() as tmp, mock.patch.object(srv, "IDLE_FILE", os.path.join(tmp, "idle")), \
                mock.patch.object(srv, "IDLE_TIMEOUT_MINUTES", 0):
            srv.save_idle_setting()
            srv.IDLE_TIMEOUT_MINUTES = 30
            srv.load_idle_setting()
            self.assertEqual(srv.IDLE_TIMEOUT_MINUTES, 0)
            with open(srv.IDLE_FILE, "w", encoding="utf-8") as f:
                f.write("x")
            srv.IDLE_TIMEOUT_MINUTES = 30
            srv.load_idle_setting()
            self.assertEqual(srv.IDLE_TIMEOUT_MINUTES, 30)


class RunnersShaTest(unittest.TestCase):
    def test_names_the_list_by_content_and_follows_a_new_one(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = os.path.join(tmp, "runners.json")
            with mock.patch.object(srv, "RUNNERS_FILE", path):
                self.assertEqual(srv.runners_sha(), "")
                for body in (b"{}", b'{"m": {}}'):
                    with open(path, "wb") as f:
                        f.write(body)
                    self.assertEqual(srv.runners_sha(), hashlib.sha256(body).hexdigest()[:16])


class McpTargetTest(unittest.TestCase):
    CODE = (
        "x = 1\n"
        "sock.sendall(bytes([5, 1, 0, 1]) + socket.inet_aton(\"100.64.0.1\") + struct.pack('>H', 3426))\n"
        "cmd = ['tailscaled', '--socks5-server=localhost:1056', '--state=x']\n"
    )

    def target_from(self, runners):
        with tempfile.TemporaryDirectory() as tmp:
            path = os.path.join(tmp, "runners.json")
            with open(path, "w", encoding="utf-8", newline="\n") as f:
                json.dump(runners, f)
            with mock.patch.object(srv, "RUNNERS_FILE", path):
                return srv._kernel_mcp_target()

    def test_ip_port_and_socks_port(self):
        runners = {"a": {"code": "print(1)"}, "b": {"code": self.CODE}}
        self.assertEqual(self.target_from(runners), ("100.64.0.1", 3426, 1056))

    def test_socks_port_defaults_to_1055(self):
        code = "socket.inet_aton(\"10.0.0.2\") + struct.pack('>H', 3500)"
        self.assertEqual(self.target_from({"a": {"code": code}}), ("10.0.0.2", 3500, 1055))

    def test_no_target_or_no_file(self):
        self.assertIsNone(self.target_from({"a": {"code": "print(1)"}}))
        with mock.patch.object(srv, "RUNNERS_FILE", os.path.join(tempfile.gettempdir(), "no-such-runners.json")):
            self.assertIsNone(srv._kernel_mcp_target())

    def test_real_colab_kernel_exported_variable_form_and_configured_flag(self):
        real_code = (
            'LOCAL_MCP_IP = "100.64.0.22"  # Tailscale IP of the PC\n'
            "up.sendall(bytes([5, 1, 0, 1]) + socket.inet_aton(LOCAL_MCP_IP) + struct.pack('>H', 3426))\n"
            "cmd = ['tailscaled', '--socks5-server=localhost:1055']\n"
        )
        empty_code = real_code.replace('"100.64.0.22"', '""')
        placeholder_code = real_code.replace('"100.64.0.22"', '"<YOUR_LOCAL_TAILSCALE_IP>"')
        with tempfile.TemporaryDirectory() as tmp:
            path = os.path.join(tmp, "runners.json")
            with mock.patch.object(srv, "RUNNERS_FILE", path):
                with open(path, "w", encoding="utf-8", newline="\n") as f:
                    json.dump({"qwen": {"code": real_code}}, f)
                self.assertEqual(srv._kernel_mcp_target(), ("100.64.0.22", 3426, 1055))
                self.assertTrue(srv.get_mcp_bridge_status()["configured"])
                for unset_code in (empty_code, placeholder_code):
                    srv._MCP_TARGET_MEMO.update(sig=None, target=None)
                    with open(path, "w", encoding="utf-8", newline="\n") as f:
                        json.dump({"qwen": {"code": unset_code}}, f)
                    self.assertIsNone(srv._kernel_mcp_target())
                    self.assertFalse(srv.get_mcp_bridge_status()["configured"])


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


class FakeSocks5Server:
    """Accepts one SOCKS5 CONNECT, records the target, then echoes bytes (or refuses)."""

    def __init__(self, reply_code=0):
        self.reply_code = reply_code
        self.target = None
        self.listener = socket.socket()
        self.listener.bind(("127.0.0.1", 0))
        self.listener.listen(4)
        self.port = self.listener.getsockname()[1]
        threading.Thread(target=self.run, daemon=True).start()

    def run(self):
        while True:
            try:
                conn, _ = self.listener.accept()
            except OSError:
                return
            threading.Thread(target=self.serve, args=(conn,), daemon=True).start()

    def serve(self, conn):
        with conn:
            assert conn.recv(3) == bytes([5, 1, 0])
            conn.sendall(bytes([5, 0]))
            head = self.recv_exact(conn, 4)
            ip = socket.inet_ntoa(self.recv_exact(conn, 4))
            port = struct.unpack(">H", self.recv_exact(conn, 2))[0]
            self.target = (head, ip, port)
            conn.sendall(bytes([5, self.reply_code, 0, 1]) + bytes(6))
            if self.reply_code:
                return
            with contextlib.suppress(OSError):  # the client hangs up when the test ends
                while True:
                    data = conn.recv(4096)
                    if not data:
                        return
                    conn.sendall(data)

    @staticmethod
    def recv_exact(conn, n):
        buf = b""
        while len(buf) < n:
            chunk = conn.recv(n - len(buf))
            if not chunk:
                raise OSError("closed")
            buf += chunk
        return buf

    def close(self):
        self.listener.close()


class McpForwarderTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.TemporaryDirectory()
        path = os.path.join(cls.tmp.name, "forwarder.py")
        with open(path, "w", encoding="utf-8", newline="\n") as f:
            f.write(srv.MCP_BRIDGE_SCRIPT)
        fspec = importlib.util.spec_from_file_location("forwarder", path)
        cls.fwd = importlib.util.module_from_spec(fspec)
        fspec.loader.exec_module(cls.fwd)

    @classmethod
    def tearDownClass(cls):
        cls.tmp.cleanup()

    def test_socks5_handshake_sends_connect_to_pc_ip_and_port(self):
        fake = FakeSocks5Server()
        self.addCleanup(fake.close)
        up = self.fwd.socks5_connect("100.64.0.1", 3426, fake.port, timeout=3)
        self.addCleanup(up.close)
        up.sendall(b"ping")
        self.assertEqual(up.recv(4), b"ping")
        self.assertEqual(fake.target, (bytes([5, 1, 0, 1]), "100.64.0.1", 3426))

    def test_socks5_refusal_raises(self):
        fake = FakeSocks5Server(reply_code=5)
        self.addCleanup(fake.close)
        with self.assertRaises(OSError) as ctx:
            self.fwd.socks5_connect("100.64.0.1", 3426, fake.port, timeout=3)
        self.assertIn("code 5", str(ctx.exception))

    def test_forwarder_pipes_a_client_through_socks(self):
        fake = FakeSocks5Server()
        self.addCleanup(fake.close)
        listen = socket.socket()
        listen.bind(("127.0.0.1", 0))
        listen.listen(1)
        self.addCleanup(listen.close)
        def serve_until_closed():
            with contextlib.suppress(OSError):  # the listener is closed at cleanup
                self.fwd.serve(listen, "100.1.2.3", 3426, fake.port)

        threading.Thread(target=serve_until_closed, daemon=True).start()
        with socket.create_connection(listen.getsockname(), timeout=3) as cli:
            cli.sendall(b"hello")
            self.assertEqual(cli.recv(5), b"hello")
        self.assertEqual(fake.target[1:], ("100.1.2.3", 3426))


class BoundStatusTestCase(unittest.TestCase):
    """Starts each test from idle defaults with telemetry, probes and side effects stubbed."""

    served = None  # alias :8081 reports in the probe stub, or None for offline

    def setUp(self):
        reset_slot_state()
        srv.reset_status_caches()
        runners_dir = tempfile.TemporaryDirectory()
        self.addCleanup(runners_dir.cleanup)
        self.models_path = os.path.join(runners_dir.name, "colab_kernel_runners.json")
        self.write_models(SHIPPED_ALIASES)
        p = mock.patch.object(srv, "RUNNERS_FILE", self.models_path)
        p.start()
        self.addCleanup(p.stop)
        for name, file in (("USE_FILE", "use.json"), ("MODELS_FILE", "models.json"), ("LOAD_FILE", "load"),
                           ("LLM_PGID_FILE", "pgid"), ("PROC_DIR", "proc")):
            p = mock.patch.object(srv, name, os.path.join(runners_dir.name, file))
            p.start()
            self.addCleanup(p.stop)
        p = mock.patch.object(srv, "_USE", srv.UseMeter())
        p.start()
        self.addCleanup(p.stop)
        srv.LOADED_MODEL_IDS.clear()
        srv.TASK_STATE.update(is_downloading=False, is_loading_vram=False, progress=0.0, message="")
        srv.IDLE_TIMEOUT_MINUTES = 30
        srv.LAST_ACTIVE_TIME = time.time()
        srv.CONTEXT_LENGTH = 262144
        self.probe_alias = self.served
        patches = [
            mock.patch.object(srv, "get_hardware_snapshot", return_value=dict(HARDWARE)),
            mock.patch.object(srv, "_runtime_uptime_seconds", return_value=1800),
            mock.patch.object(srv, "_ping_local_colab_jupyter"),
            mock.patch.object(srv, "_kernel_mcp_target", return_value=None),
            mock.patch.object(srv, "_probe_kernel_llama_8081", side_effect=self.fake_probe),
        ]
        for p in patches:
            p.start()
            self.addCleanup(p.stop)
        srv.API_TOKEN = TEST_TOKEN
        self.addCleanup(setattr, srv, "API_TOKEN", "")
        self.client = TestClient(srv.create_app(), headers={"Authorization": "Bearer " + TEST_TOKEN})

    def write_models(self, aliases, names=None):
        """The runners file with one runner per slug -> alias (no scripts worth running);
        `names` gives some of them a display name."""
        runners = {slug: {"slug": slug, "alias": alias, "root_dir": "/tmp/" + slug, "code": "pass"}
                   for slug, alias in aliases.items()}
        for slug, name in (names or {}).items():
            runners[slug]["name"] = name
        with open(self.models_path, "w", encoding="utf-8", newline="\n") as f:
            json.dump(runners, f)
        srv.reset_status_caches()

    def fake_probe(self):
        if self.probe_alias is None:
            return srv.Probe(srv.Answer.NONE)
        return srv.Probe(srv.Answer.READY, self.probe_alias, ALIAS_TO_SLUG.get(self.probe_alias, ""))

    def fresh_status(self):
        """The status once a probe has come back; a status call by itself shows the last one."""
        srv._sync_kernel_8081_to_loaded_runtimes()
        return self.client.get("/api/status").json()


class HttpApiTest(BoundStatusTestCase):
    def test_status_fields_equal_contract(self):
        body = self.client.get("/api/status").json()
        self.assertEqual(set(body), CONTRACT_STATUS_FIELDS)
        self.assertEqual(set(body["llm_server"]), CONTRACT_LLM_FIELDS)
        self.assertEqual(set(body["llm_server"]["mcp_bridge"]), CONTRACT_MCP_FIELDS)
        self.assertEqual(body["server_version"], srv.SERVER_VERSION)
        self.assertEqual(body["gpu_name"], HARDWARE["gpu_name"])
        self.assertAlmostEqual(body["session_cu_used"], round(1800 / 3600 * 10.05, 3))
        self.assertEqual(body["loaded_model_ids"], [])
        self.assertFalse(body["llm_server"]["online"])
        self.assertEqual(body["llm_server"]["last_active_age_s"], -1)

    def test_status_reports_served_model(self):
        self.probe_alias = HUIHUI_ALIAS
        body = self.fresh_status()
        self.assertEqual(body["loaded_model_ids"], ["qwen38-huihui-v2"])
        self.assertTrue(body["llm_server"]["online"])
        self.assertEqual(body["llm_server"]["state"], "ready")
        self.assertEqual(body["llm_server"]["alias"], HUIHUI_ALIAS)
        self.assertEqual(body["llm_server"]["model_id"], "qwen38-huihui-v2")

    def test_touch_resets_idle_countdown(self):
        srv.LAST_ACTIVE_TIME = time.time() - 25 * 60
        before = self.client.get("/api/status").json()["idle_remaining_seconds"]
        self.assertLess(before, 6 * 60)
        after = self.client.post("/api/touch", json={}).json()["idle_remaining_seconds"]
        self.assertGreater(after, 29 * 60)

    def test_config_idle_sets_minutes_and_zero_turns_off(self):
        body = self.client.post("/api/config_idle", json={"idle_timeout_minutes": 10}).json()
        self.assertEqual(body["idle_timeout_minutes"], 10)
        self.assertLessEqual(body["idle_remaining_seconds"], 600)
        self.assertGreater(body["idle_remaining_seconds"], 590)
        body = self.client.post("/api/config_idle", json={"idle_timeout_minutes": 0}).json()
        self.assertEqual(body["idle_timeout_minutes"], 0)
        self.assertEqual(body["idle_remaining_seconds"], -1)

    def test_load_model_starts_runner_with_token_and_context(self):
        started = threading.Event()
        release = threading.Event()
        calls = []

        def fake_boot(target_id, hf_token="", *, runners=None):
            calls.append((target_id, hf_token, runners[target_id]["alias"]))
            started.set()
            release.wait(5)
            return True, "done"

        self.write_models({"gemma4-31b": "original"})
        with mock.patch.object(srv, "_run_kernel_llm_boot", side_effect=fake_boot):
            body = self.client.post("/api/load_model", json={
                "model_id": "gemma4-31b", "context_length": 65536, "hf_token": "hf_x",
                "runners_sha": srv.runners_sha()}).json()
            self.assertTrue(started.wait(5))
            self.assertTrue(body["is_loading_vram"])
            self.assertEqual(body["context_length"], 65536)
            # A second load while one runs does not start another boot.
            repeated = self.client.post("/api/load_model", json={"model_id": "gemma4-31b", "context_length": 8192})
            conflict = self.client.post("/api/load_model", json={"model_id": "qwen38-27b-rvn", "context_length": 8192})
            during = self.client.get("/api/status").json()
            release.set()
            for _ in range(50):
                if not srv.TASK_STATE["is_loading_vram"]:
                    break
                time.sleep(0.05)
        self.assertEqual(calls, [("gemma4-31b", "hf_x", "original")])
        self.assertFalse(srv.TASK_STATE["is_loading_vram"])
        self.assertEqual(srv.TASK_STATE["message"], "done")
        self.assertEqual((repeated.status_code, repeated.json()["loading_model_id"]), (200, "gemma4-31b"))
        self.assertEqual((conflict.status_code, conflict.json()["ok"], during["context_length"]), (409, False, 65536))
        self.assertEqual(body["loading_model_id"], "gemma4-31b")
        self.assertEqual(during["loading_model_id"], "gemma4-31b")
        self.assertFalse(self.client.get("/api/status").json().get("loading_model_id"))

    def test_other_computers_catalog_cannot_replace_the_requested_model(self):
        previous = srv.runners_sha()
        for data in (b'{"gemma4-31b":{"alias":"changed"}}', b'{}', b'["gemma4-31b"]', b'{'):
            with self.subTest(data=data), mock.patch.object(srv, "_run_kernel_llm_boot", return_value=(False, "wrong runner")) as boot:
                with open(self.models_path, "wb") as f:
                    f.write(data)
                sha = previous if b"changed" in data else hashlib.sha256(data).hexdigest()[:16]
                result = self.client.post("/api/load_model", json={"model_id": "gemma4-31b", "runners_sha": sha})
                self.assertEqual((result.status_code, result.json()["ok"]), (409, False))
                self.assertIn("清单", result.json()["message"])
                boot.assert_not_called()
                self.assertFalse(srv.is_loading_model())

    def test_context_length_is_clamped(self):
        with mock.patch.object(srv, "begin_model_load", return_value=srv.LoadStart.STARTED):
            body = self.client.post("/api/load_model", json={"model_id": "gemma4-31b", "context_length": 100}).json()
        self.assertEqual(body["context_length"], 4096)

    def test_unload_stops_8081_and_status_goes_offline(self):
        self.probe_alias = HUIHUI_ALIAS

        def fake_pkill():
            self.probe_alias = None

        with mock.patch.object(srv, "_kill_llama_8081", side_effect=fake_pkill) as kill:
            body = self.client.post("/api/unload_model", json={"model_id": "qwen38-huihui-v2"}).json()
        kill.assert_called_once()
        self.assertEqual(body["loaded_model_ids"], [])
        self.assertFalse(body["llm_server"]["online"])
        self.assertIn("已停止", body["task_message"])

    def test_unload_of_a_model_that_is_not_served_is_a_noop(self):
        self.probe_alias = HUIHUI_ALIAS
        with mock.patch.object(srv, "_kill_llama_8081") as kill:
            body = self.client.post("/api/unload_model", json={"model_id": "gemma4-31b"}).json()
        kill.assert_not_called()
        self.assertEqual(body["loaded_model_ids"], ["qwen38-huihui-v2"])

    def test_disconnect_reports_result(self):
        with mock.patch.object(srv, "disconnect_colab_runtime", return_value=(True, "bye")):
            self.assertEqual(self.client.post("/api/disconnect", json={}).json(), {"ok": True, "message": "bye"})


class RunnerBootTest(BoundStatusTestCase):
    """_run_kernel_llm_boot against a fake runners file; the runner code is a tiny script."""

    def setUp(self):
        super().setUp()
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.runners_path = os.path.join(self.tmp.name, "runners.json")
        self.roots = {slug: os.path.join(self.tmp.name, slug) for slug in ("qwen38-huihui-v2", "gemma4-31b")}
        self.set_runners(code="print('hello')")
        p = mock.patch.object(srv, "RUNNERS_FILE", self.runners_path)
        p.start()
        self.addCleanup(p.stop)
        for name in ("_ensure_mcp_bridge", "_kill_llama_8081"):
            q = mock.patch.object(srv, name)
            q.start()
            self.addCleanup(q.stop)

    def set_runners(self, code):
        runners = {slug: {"root_dir": root, "code": code} for slug, root in self.roots.items()}
        with open(self.runners_path, "w", encoding="utf-8", newline="\n") as f:
            json.dump(runners, f)

    def test_missing_runner_file_or_id(self):
        os.remove(self.runners_path)
        ok, msg = srv._run_kernel_llm_boot("gemma4-31b")
        self.assertFalse(ok)
        self.assertIn("runners.json", msg)
        self.set_runners("pass")
        ok, msg = srv._run_kernel_llm_boot("nope")
        self.assertFalse(ok)
        self.assertIn("nope", msg)

    def test_parses_progress_and_passes_hf_token(self):
        code = (
            "import os\n"
            "print('HF=' + os.environ.get('HF_TOKEN', ''))\n"
            "print('  并发下载进度: 50% (1 / 2 GB)')\n"
            "print('总启动耗时： 1.0s')\n"
        )
        self.set_runners(code)
        seen = []
        real_print = print

        def fake_sync():
            self.probe_alias = HUIHUI_ALIAS
            return self.fake_probe()

        def spy(*args, **kwargs):
            seen.append((" ".join(map(str, args)), srv.TASK_STATE["progress"]))
            real_print(*args, **kwargs)

        with mock.patch.object(srv, "_sync_kernel_8081_to_loaded_runtimes", side_effect=fake_sync), \
                mock.patch("builtins.print", side_effect=spy):
            ok, msg = srv._run_kernel_llm_boot("qwen38-huihui-v2", hf_token=" hf_secret ")
        self.assertTrue(ok, msg)
        self.assertIn("HF=hf_secret", [t for t, _ in seen])
        # progress as it stood when the line after the 50% line was printed: 0.10 + 0.65 * 0.5, rounded
        self.assertEqual([p for t, p in seen if t.startswith("总启动耗时")][0], 0.43)
        self.assertEqual(srv.TASK_STATE["progress"], 1.0)
        self.assertIn("已装载", msg)

    def test_runner_failure_and_not_ready(self):
        self.set_runners("import sys; sys.exit(3)")
        ok, msg = srv._run_kernel_llm_boot("gemma4-31b")
        self.assertFalse(ok)
        self.assertIn("exit=3", msg)
        self.set_runners("print('ok')")
        ok, msg = srv._run_kernel_llm_boot("gemma4-31b")
        self.assertFalse(ok)
        self.assertIn(":8081 未就绪", msg)

    def test_already_running_target_skips_the_runner(self):
        self.probe_alias = HUIHUI_ALIAS
        self.set_runners("raise SystemExit(9)")
        ok, msg = srv._run_kernel_llm_boot("qwen38-huihui-v2")
        self.assertTrue(ok)
        self.assertIn("已在 :8081 运行", msg)


class DisconnectTest(unittest.TestCase):
    def test_fallback_posts_unassign_when_google_colab_import_fails(self):
        hits = []

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_POST(self):
                hits.append(self.path)
                self.send_response(200)
                self.send_header("Content-Length", "0")
                self.end_headers()

            def log_message(self, *args):
                pass

        httpd = http.server.HTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=httpd.serve_forever, daemon=True).start()
        self.addCleanup(httpd.server_close)
        self.addCleanup(httpd.shutdown)
        env = {"TBE_RUNTIME_ADDR": "127.0.0.1:%d" % httpd.server_address[1]}
        with mock.patch.dict(sys.modules, {"google.colab": None, "google": None}), mock.patch.dict(os.environ, env):
            ok, msg = srv.disconnect_colab_runtime()
        self.assertTrue(ok, msg)
        self.assertEqual(hits, ["/unassign"])

    def test_no_runtime_manager_reports_failure(self):
        env = {k: v for k, v in os.environ.items() if k != "TBE_RUNTIME_ADDR"}
        with mock.patch.dict(sys.modules, {"google.colab": None, "google": None}), \
                mock.patch.dict(os.environ, env, clear=True):
            ok, msg = srv.disconnect_colab_runtime()
        self.assertFalse(ok)
        self.assertIn("释放运行时失败", msg)


class ConsoleMirrorTest(unittest.TestCase):
    def test_keeps_finished_lines_and_last_carriage_return_state(self):
        from collections import deque
        lines = deque(maxlen=5)
        sink = io.StringIO()
        mirror = srv.ConsoleMirror(sink, lines, threading.Lock())
        mirror.write("hello")
        mirror.write("\n")
        mirror.write("10%\r50%\r\x1b[0m100%\n")
        mirror.write("unfinished")
        texts = [ln.split("] ", 1)[1] for ln in lines]
        self.assertEqual(texts, ["hello", "100%"])
        self.assertIn("unfinished", sink.getvalue())


class VmBootTest(unittest.TestCase):
    def test_is_valid_python_and_prints_the_wake_markers(self):
        import ast
        with open(os.path.join(HERE, "vm_boot.py"), encoding="utf-8") as f:
            src = f.read()
        ast.parse(src)
        self.assertIn("WAKE_URL:", src)
        self.assertIn("WAKE_ERROR:", src)
        # Wake may kill the old server and its orphaned tunnel, never the model or MCP.
        killed = re.findall(r'\["pkill", "-f", "([^"]+)"\]', src)
        self.assertIn("python.*/content/colab_yoga_server.py", killed)
        self.assertIn("python.*/content/app.py", killed)
        for pattern in killed:
            self.assertNotIn("llama", pattern)
            self.assertNotIn("mcp", pattern.lower())


_REAL_SLEEP = time.sleep  # the watchdog tests replace it for the whole process
_REAL_PROBE = srv._probe_kernel_llama_8081  # BoundStatusTestCase stubs the module attribute


class FakeClock:
    """Replaces srv._mono so cache ages can be stepped without sleeping."""

    def __init__(self, start=1000.0):
        self.now = start

    def __call__(self):
        return self.now


class TTLCellTest(unittest.TestCase):
    def setUp(self):
        self.clock = FakeClock()
        p = mock.patch.object(srv, "_mono", self.clock)
        p.start()
        self.addCleanup(p.stop)

    def test_hit_inside_ttl_and_recompute_after(self):
        cell, calls = srv._TTLCell(2.0), []
        compute = lambda: calls.append(1) or len(calls)
        self.assertEqual(cell.get(compute), 1)
        self.clock.now += 1.9
        self.assertEqual(cell.get(compute), 1)
        self.clock.now += 0.2
        self.assertEqual(cell.get(compute), 2)
        self.assertEqual(len(calls), 2)

    def test_force_recomputes_inside_ttl_and_invalidate_forgets(self):
        cell, calls = srv._TTLCell(2.0), []
        compute = lambda: calls.append(1) or len(calls)
        cell.get(compute)
        self.assertEqual(cell.get(compute, force=True), 2)
        cell.invalidate()
        self.assertEqual(cell.get(compute), 3)

    def test_exception_is_not_cached(self):
        cell = srv._TTLCell(2.0)
        with self.assertRaises(RuntimeError):
            cell.get(mock.Mock(side_effect=RuntimeError("boom")))
        self.assertEqual(cell.get(lambda: "ok"), "ok")

    def test_none_is_a_cacheable_value(self):
        cell, calls = srv._TTLCell(2.0), []
        self.assertIsNone(cell.get(lambda: calls.append(1)))
        self.assertIsNone(cell.get(lambda: calls.append(1)))
        self.assertEqual(len(calls), 1)

    def test_concurrent_callers_share_one_computation(self):
        cell, calls = srv._TTLCell(2.0), []
        gate = threading.Event()

        def slow():
            calls.append(1)
            gate.wait(5)
            return "v"

        results = []
        threads = [threading.Thread(target=lambda: results.append(cell.get(slow))) for _ in range(12)]
        for t in threads:
            t.start()
        time.sleep(0.2)  # everyone is queued behind the one running computation
        gate.set()
        for t in threads:
            t.join(5)
        self.assertEqual(results, ["v"] * 12)
        self.assertEqual(len(calls), 1)

    def test_forced_callers_arriving_during_a_run_share_one_more_run(self):
        cell, calls = srv._TTLCell(2.0), []
        gate = threading.Event()

        def slow():
            calls.append(1)
            gate.wait(5)
            self.clock.now += 0.01
            return len(calls)

        first = threading.Thread(target=lambda: cell.get(slow, force=True))
        first.start()
        time.sleep(0.1)
        self.clock.now += 0.5  # the rest arrive after the first run began
        rest = [threading.Thread(target=lambda: cell.get(slow, force=True)) for _ in range(8)]
        for t in rest:
            t.start()
        time.sleep(0.2)
        gate.set()
        for t in [first] + rest:
            t.join(5)
        self.assertEqual(len(calls), 2)  # not one run per caller


class HardwareSnapshotCacheTest(unittest.TestCase):
    def setUp(self):
        self.clock = FakeClock()
        for p in (mock.patch.object(srv, "_mono", self.clock),
                  mock.patch.object(srv, "_read_ram_gb", return_value=(176.0, 10.0)),
                  mock.patch.object(srv, "_read_disk_gb", return_value=(200.0, 20.0))):
            p.start()
            self.addCleanup(p.stop)
        srv.reset_status_caches()
        self.addCleanup(srv.reset_status_caches)

    def test_gpu_is_read_once_per_ttl_window(self):
        with mock.patch.object(srv, "_read_gpu", return_value=("NVIDIA L4", 1.0, 24.0)) as gpu:
            for _ in range(100):
                snap = srv.get_hardware_snapshot()
            self.assertEqual(gpu.call_count, 1)
            self.assertEqual(snap["gpu_name"], "NVIDIA L4")
            self.assertEqual(snap["cu_burn_rate_per_hour"], 1.71)
            self.clock.now += 2.5
            srv.get_hardware_snapshot()
            self.assertEqual(gpu.call_count, 2)

    def test_callers_get_copies(self):
        with mock.patch.object(srv, "_read_gpu", return_value=None):
            first = srv.get_hardware_snapshot()
            first["gpu_name"] = "mutated"
            self.assertEqual(srv.get_hardware_snapshot()["gpu_name"], srv.NO_GPU_NAME)

    def test_concurrent_polls_run_one_gpu_query(self):
        gate = threading.Event()

        def slow_gpu():
            gate.wait(5)
            return ("NVIDIA L4", 1.0, 24.0)

        with mock.patch.object(srv, "_read_gpu", side_effect=slow_gpu) as gpu:
            threads = [threading.Thread(target=srv.get_hardware_snapshot) for _ in range(10)]
            for t in threads:
                t.start()
            time.sleep(0.2)
            gate.set()
            for t in threads:
                t.join(5)
        self.assertEqual(gpu.call_count, 1)


class FakeNvml:
    """Just enough of libnvidia-ml for _NvmlReader; ctypes byref objects expose ._obj."""

    def __init__(self, name=b"NVIDIA RTX PRO 6000", used=2 * 1024 ** 3, total=96 * 1024 ** 3, v2=True):
        self.name, self.used, self.total = name, used, total
        self.reads = 0
        self.fail_reads = 0
        self.nvmlInit_v2 = self._Fn(lambda: 0)
        self.nvmlDeviceGetHandleByIndex_v2 = self._Fn(self._handle)
        self.nvmlDeviceGetName = self._Fn(self._get_name)
        if v2:
            self.nvmlDeviceGetMemoryInfo_v2 = self._Fn(self._mem)

    class _Fn:
        def __init__(self, fn):
            self.fn = fn
            self.argtypes = None
            self.restype = None

        def __call__(self, *a):
            return self.fn(*a)

    def _handle(self, index, ref):
        ref._obj.value = 1
        return 0

    def _get_name(self, handle, buf, n):
        buf.value = self.name
        return 0

    def _mem(self, handle, ref):
        self.reads += 1
        if self.fail_reads:
            self.fail_reads -= 1
            return 999
        m = ref._obj
        m.total, m.used, m.free, m.reserved = self.total, self.used, self.total - self.used, 0
        return 0


class NvmlReaderTest(unittest.TestCase):
    def setUp(self):
        self.clock = FakeClock()
        p = mock.patch.object(srv, "_mono", self.clock)
        p.start()
        self.addCleanup(p.stop)

    def smi(self, name="NVIDIA RTX PRO 6000", used=2.0, total=96.0):
        return mock.patch.object(srv, "_query_nvidia_smi", return_value=(name, used, total))

    def test_reads_without_nvidia_smi_after_the_one_time_self_check(self):
        fake = FakeNvml()
        reader = srv._NvmlReader(loader=lambda: fake)
        with self.smi() as smi:
            for _ in range(50):
                name, used, total = reader.query()
            self.assertEqual(smi.call_count, 1)
        self.assertEqual((name, round(used, 2), round(total, 2)), ("NVIDIA RTX PRO 6000", 2.0, 96.0))

    def test_disagreeing_with_nvidia_smi_turns_it_off_for_good(self):
        loads = []
        reader = srv._NvmlReader(loader=lambda: loads.append(1) or FakeNvml(used=5 * 1024 ** 3))
        with self.smi(used=2.0):
            self.assertIsNone(reader.query())
        self.clock.now += 3600
        with self.smi(used=2.0) as smi:
            self.assertIsNone(reader.query())
            smi.assert_not_called()
        self.assertEqual(len(loads), 1)

    def test_missing_library_or_symbol_is_permanent(self):
        def missing():
            raise OSError("no lib")

        reader = srv._NvmlReader(loader=missing)
        self.assertIsNone(reader.query())
        self.assertIsNone(reader.query())
        old = srv._NvmlReader(loader=lambda: FakeNvml(v2=False))
        self.assertIsNone(old.query())
        self.clock.now += 3600
        self.assertIsNone(old.query())

    def test_runtime_error_backs_off_then_reopens(self):
        fake = FakeNvml()
        reader = srv._NvmlReader(loader=lambda: fake)
        with self.smi():
            self.assertIsNotNone(reader.query())
            fake.fail_reads = 1
            self.assertIsNone(reader.query())      # error: caller falls back to nvidia-smi
            reads = fake.reads
            self.assertIsNone(reader.query())      # inside the back-off window: not even tried
            self.assertEqual(fake.reads, reads)
            self.clock.now += srv._NvmlReader.RETRY_S + 1
            self.assertIsNotNone(reader.query())

    def test_read_gpu_falls_back_to_nvidia_smi(self):
        with mock.patch.object(srv, "_NVML", mock.Mock(query=mock.Mock(return_value=None))), \
                mock.patch.object(srv, "_query_nvidia_smi", return_value=("g", 1.0, 2.0)) as smi:
            self.assertEqual(srv._read_gpu(), ("g", 1.0, 2.0))
            smi.assert_called_once()
        with mock.patch.object(srv, "_NVML", mock.Mock(query=mock.Mock(return_value=("n", 1.0, 2.0)))), \
                mock.patch.object(srv, "_query_nvidia_smi") as smi:
            self.assertEqual(srv._read_gpu(), ("n", 1.0, 2.0))
            smi.assert_not_called()


class CountingOpener:
    def __init__(self, routes):
        self.inner = FakeOpener(routes)
        self.urls = []

    def open(self, url, timeout=None):
        self.urls.append(url)
        return self.inner.open(url, timeout=timeout)

    def count(self, suffix):
        return sum(u.endswith(suffix) for u in self.urls)


class ProbeAndStatusCacheTest(BoundStatusTestCase):
    served = HUIHUI_ALIAS

    def test_probe_rereads_the_alias_only_every_few_seconds(self):
        clock = FakeClock()
        opener = CountingOpener({"/health": {}, "/v1/models": {"data": [{"id": HUIHUI_ALIAS}]}})
        with mock.patch.object(srv, "_mono", clock), mock.patch.object(srv, "_local_opener", return_value=opener):
            for _ in range(5):
                self.assertEqual(_REAL_PROBE().served_alias, HUIHUI_ALIAS)
            self.assertEqual(opener.count("/v1/models"), 1)
            self.assertEqual(opener.count("/health"), 5)
            clock.now += srv._ALIAS_RECHECK_S + 1
            _REAL_PROBE()
            self.assertEqual(opener.count("/v1/models"), 2)

    def test_health_failure_forgets_the_alias_so_a_swapped_model_is_seen(self):
        gemma = "Gemma-4-31B-it-ARA-Heretic-Q8_0"
        up_huihui = CountingOpener({"/health": {}, "/v1/models": {"data": [{"id": HUIHUI_ALIAS}]}})
        down = CountingOpener({"/health": OSError("down")})
        up_gemma = CountingOpener({"/health": {}, "/v1/models": {"data": [{"id": gemma}]}})
        with mock.patch.object(srv, "_local_opener", return_value=up_huihui):
            self.assertEqual(_REAL_PROBE().model_id, "qwen38-huihui-v2")
        with mock.patch.object(srv, "_local_opener", return_value=down):
            self.assertIs(_REAL_PROBE().answer, srv.Answer.NONE)
        with mock.patch.object(srv, "_local_opener", return_value=up_gemma):
            self.assertEqual(_REAL_PROBE().model_id, "gemma4-31b")

    def test_a_failed_models_call_is_not_remembered(self):
        broken = CountingOpener({"/health": {}, "/v1/models": OSError("busy")})
        with mock.patch.object(srv, "_local_opener", return_value=broken):
            _REAL_PROBE()
            _REAL_PROBE()
        self.assertEqual(broken.count("/v1/models"), 2)

    def refreshed(self):
        """Wait for the probe that a status call left running in the background."""
        deadline = time.monotonic() + 5
        while srv._PROBE_CELL._refreshing and time.monotonic() < deadline:
            time.sleep(0.005)
        return self.client.get("/api/status").json()

    def test_a_hundred_status_polls_probe_8081_once(self):
        # Keep the burst within one two-second cache window even on a busy host.
        clock = FakeClock()
        with mock.patch.object(srv, "_mono", clock):
            for _ in range(100):
                self.assertEqual(self.client.get("/api/status").status_code, 200)
                clock.now += 0.015
            body = self.refreshed()
        self.assertEqual(srv._probe_kernel_llama_8081.call_count, 1)
        self.assertEqual(body["loaded_model_ids"], ["qwen38-huihui-v2"])

    def test_a_stale_probe_is_shown_once_more_and_renewed_behind_it(self):
        clock = FakeClock()
        with mock.patch.object(srv, "_mono", clock):
            self.client.get("/api/status")
            self.assertTrue(self.refreshed()["llm_server"]["online"])
            clock.now += 2.1
            self.probe_alias = None
            self.client.get("/api/status")
            body = self.refreshed()
        self.assertEqual(body["loaded_model_ids"], [])
        self.assertEqual(body["llm_server"]["state"], "off")

    def test_load_and_unload_decisions_bypass_the_cache(self):
        self.client.get("/api/status")
        self.probe_alias = None
        self.assertIsNone(srv._sync_kernel_8081_to_loaded_runtimes())
        self.assertEqual(self.client.get("/api/status").json()["loaded_model_ids"], [])

    def test_status_does_not_wait_for_a_probe_that_hangs(self):
        srv._sync_kernel_8081_to_loaded_runtimes()
        srv.reset_status_caches()
        gate = threading.Event()
        self.addCleanup(gate.set)
        srv._probe_kernel_llama_8081.reset_mock()
        srv._probe_kernel_llama_8081.side_effect = lambda: gate.wait(20) and self.fake_probe()
        for _ in range(40):  # the first one would hang here if it waited
            self.assertTrue(self.client.get("/api/status").json()["llm_server"]["online"])
        self.assertFalse(gate.is_set())
        self.assertEqual(srv._probe_kernel_llama_8081.call_count, 1)

    def test_health_answers_while_every_thread_is_taken(self):
        gate = threading.Event()
        self.addCleanup(gate.set)

        taken = []

        def slow_hardware():
            taken.append(1)
            gate.wait(20)
            return dict(HARDWARE)

        async def ask():
            transport = httpx.ASGITransport(app=srv.create_app())
            async with httpx.AsyncClient(transport=transport, base_url="http://vm",
                                         headers={"Authorization": "Bearer " + TEST_TOKEN}) as client:
                waiting = [asyncio.create_task(client.get("/api/status")) for _ in range(60)]
                try:
                    while len(taken) < 40:  # the size of the thread pool
                        await asyncio.sleep(0.01)
                    health = await asyncio.wait_for(client.get("/health"), 10)
                    still_waiting = not any(t.done() for t in waiting)
                finally:
                    gate.set()
                await asyncio.gather(*waiting)
                return health.status_code, still_waiting

        with mock.patch.object(srv, "get_hardware_snapshot", side_effect=slow_hardware):
            self.assertEqual(asyncio.run(ask()), (200, True))

    def test_idle_countdown_and_progress_stay_live_while_inputs_are_cached(self):
        self.fresh_status()
        srv.LAST_ACTIVE_TIME -= 120
        srv.TASK_STATE.update(progress=0.5, message="halfway")
        body = self.client.get("/api/status").json()
        self.assertLessEqual(body["idle_remaining_seconds"], 30 * 60 - 119)
        self.assertEqual((body["task_progress"], body["task_message"]), (0.5, "halfway"))
        self.assertEqual(srv._probe_kernel_llama_8081.call_count, 1)

    def test_loaded_model_ids_is_never_seen_empty_while_refreshing(self):
        stop = threading.Event()
        seen_empty = []

        def refresher():
            while not stop.is_set():
                srv._sync_kernel_8081_to_loaded_runtimes()

        srv._sync_kernel_8081_to_loaded_runtimes()
        t = threading.Thread(target=refresher)
        t.start()
        for _ in range(3000):
            if not srv.LOADED_MODEL_IDS:
                seen_empty.append(1)
        stop.set()
        t.join(5)
        self.assertEqual(seen_empty, [])


class UptimeIncrementalTest(unittest.TestCase):
    def setUp(self):
        self.clock = FakeClock()
        self._saved = (srv._RUNTIME_ASSIGNED_TS, dict(srv._UPTIME_SCAN))
        srv._RUNTIME_ASSIGNED_TS = None
        srv._UPTIME_SCAN.update(path=None, offset=0, next_try=0.0)
        p = mock.patch.object(srv, "_mono", self.clock)
        p.start()
        self.addCleanup(p.stop)
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.log = os.path.join(self.tmp.name, "app.log")

    def tearDown(self):
        srv._RUNTIME_ASSIGNED_TS = self._saved[0]
        srv._UPTIME_SCAN.update(self._saved[1])

    def append(self, text):
        with open(self.log, "a", encoding="utf-8", newline="\n") as f:
            f.write(text)

    def test_follows_the_log_instead_of_rereading_it(self):
        self.append(json.dumps({"time": "2025-01-01T00:00:00Z", "msg": "boot"}) + "\n")
        self.append('{"msg": "Kernel started", broken\n')   # parsed once, then never again
        self.assertIsNone(srv._runtime_assigned_ts(self.log))
        self.assertEqual(srv._UPTIME_SCAN["offset"], os.path.getsize(self.log))
        self.append(json.dumps({"time": "2025-01-01T10:00:00Z", "msg": "Kernel started: a"}) + "\n")
        self.clock.now += srv._UPTIME_RETRY_S + 0.1
        real_loads = json.loads
        with mock.patch.object(srv.json, "loads", side_effect=real_loads) as loads:
            ts = srv._runtime_assigned_ts(self.log)
        self.assertEqual(loads.call_count, 1)
        self.assertEqual(ts, datetime(2025, 1, 1, 10, tzinfo=timezone.utc).timestamp())

    def test_unfinished_last_line_is_left_for_next_time(self):
        full = json.dumps({"time": "2025-01-01T10:00:00Z", "msg": "Kernel started"})
        self.append(full[:20])
        self.assertIsNone(srv._runtime_assigned_ts(self.log))
        self.assertEqual(srv._UPTIME_SCAN["offset"], 0)
        self.append(full[20:] + "\n")
        self.clock.now += srv._UPTIME_RETRY_S + 0.1
        self.assertIsNotNone(srv._runtime_assigned_ts(self.log))

    def test_misses_are_not_retried_inside_the_retry_window(self):
        with mock.patch.object(srv, "_scan_app_log_for_kernel_start", wraps=srv._scan_app_log_for_kernel_start) as scan:
            for _ in range(50):
                self.assertIsNone(srv._runtime_assigned_ts(self.log))  # the log does not exist yet
            self.assertEqual(scan.call_count, 1)
            self.clock.now += srv._UPTIME_RETRY_S + 0.1
            srv._runtime_assigned_ts(self.log)
            self.assertEqual(scan.call_count, 2)

    def test_log_that_has_not_grown_is_not_opened_again(self):
        self.append(json.dumps({"time": "2025-01-01T00:00:00Z", "msg": "boot"}) + "\n")
        self.assertIsNone(srv._runtime_assigned_ts(self.log))
        self.clock.now += srv._UPTIME_RETRY_S + 0.1
        with mock.patch("builtins.open", side_effect=AssertionError("opened an unchanged log")):
            self.assertIsNone(srv._runtime_assigned_ts(self.log))

    def test_truncated_log_is_scanned_from_the_top(self):
        self.append("x" * 500 + "\n")
        srv._runtime_assigned_ts(self.log)
        with open(self.log, "w", encoding="utf-8", newline="\n") as f:
            f.write(json.dumps({"time": "2025-01-01T10:00:00Z", "msg": "Kernel started"}) + "\n")
        self.clock.now += srv._UPTIME_RETRY_S + 0.1
        self.assertIsNotNone(srv._runtime_assigned_ts(self.log))

    def test_found_value_is_final(self):
        self.append(json.dumps({"time": "2025-01-01T10:00:00Z", "msg": "Kernel started"}) + "\n")
        first = srv._runtime_assigned_ts(self.log)
        with mock.patch("builtins.open", side_effect=AssertionError("log must not be opened again")):
            self.assertEqual(srv._runtime_assigned_ts(self.log), first)


class McpTargetMemoTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.path = os.path.join(self.tmp.name, "runners.json")
        p = mock.patch.object(srv, "RUNNERS_FILE", self.path)
        p.start()
        self.addCleanup(p.stop)
        srv._MCP_TARGET_MEMO.update(sig=None, target=None)
        self.addCleanup(lambda: srv._MCP_TARGET_MEMO.update(sig=None, target=None))

    def write(self, ip):
        code = "socket.inet_aton(\"%s\") + struct.pack('>H', 3426)" % ip
        with open(self.path, "w", encoding="utf-8", newline="\n") as f:
            json.dump({"a": {"code": code}}, f)

    def test_parsed_once_until_the_file_changes(self):
        self.write("100.64.0.1")
        with mock.patch.object(srv, "_parse_mcp_target", wraps=srv._parse_mcp_target) as parse:
            for _ in range(20):
                self.assertEqual(srv._kernel_mcp_target(), ("100.64.0.1", 3426, 1055))
            self.assertEqual(parse.call_count, 1)
            self.write("100.64.0.22")  # different size, so a changed signature even within one mtime tick
            self.assertEqual(srv._kernel_mcp_target(), ("100.64.0.22", 3426, 1055))
            self.assertEqual(parse.call_count, 2)

    def test_file_removed_after_being_cached(self):
        self.write("100.64.0.1")
        self.assertIsNotNone(srv._kernel_mcp_target())
        os.remove(self.path)
        self.assertIsNone(srv._kernel_mcp_target())


class HeartbeatRaceTest(unittest.TestCase):
    def test_racing_callers_start_one_ping(self):
        opened = []

        class Opener:
            def open(self, req, timeout=None):
                opened.append(1)
                return FakeResponse(b"{}")

        saved = srv._LAST_JUPYTER_HEARTBEAT_TS
        srv._LAST_JUPYTER_HEARTBEAT_TS = 0.0
        self.addCleanup(lambda: setattr(srv, "_LAST_JUPYTER_HEARTBEAT_TS", saved))
        with mock.patch.object(srv, "_local_opener", return_value=Opener()):
            threads = [threading.Thread(target=srv._ping_local_colab_jupyter) for _ in range(16)]
            for t in threads:
                t.start()
            for t in threads:
                t.join(5)
            for _ in range(50):
                if len(opened) >= 2:
                    break
                time.sleep(0.02)
            time.sleep(0.1)
        self.assertEqual(len(opened), 2)  # one ping = /api/kernels + /api/status


class ForwarderLifecycleTest(unittest.TestCase):
    """Half-close, socket options, thread count and shutdown of the embedded forwarder."""

    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.TemporaryDirectory()
        path = os.path.join(cls.tmp.name, "forwarder.py")
        with open(path, "w", encoding="utf-8", newline="\n") as f:
            f.write(srv.MCP_BRIDGE_SCRIPT)
        fspec = importlib.util.spec_from_file_location("forwarder_lifecycle", path)
        cls.fwd = importlib.util.module_from_spec(fspec)
        fspec.loader.exec_module(cls.fwd)

    @classmethod
    def tearDownClass(cls):
        cls.tmp.cleanup()

    def start_forwarder(self, fake):
        listen = socket.socket()
        listen.bind(("127.0.0.1", 0))
        listen.listen(8)
        self.addCleanup(listen.close)

        def run():
            with contextlib.suppress(OSError):
                self.fwd.serve(listen, "100.1.2.3", 3426, fake.port)

        t = threading.Thread(target=run, daemon=True)
        t.start()
        return listen, t

    @staticmethod
    def mcp_threads():
        return [t for t in threading.enumerate() if t.name in ("mcp-conn", "mcp-pipe")]

    def test_half_close_still_delivers_the_answer(self):
        fake = FakeSocks5Server()
        self.addCleanup(fake.close)
        listen, _ = self.start_forwarder(fake)
        with socket.create_connection(listen.getsockname(), timeout=3) as cli:
            cli.sendall(b"request-body")
            cli.shutdown(socket.SHUT_WR)
            data = b""
            while True:
                chunk = cli.recv(4096)
                if not chunk:
                    break
                data += chunk
        self.assertEqual(data, b"request-body")

    def test_large_payload_round_trips_intact(self):
        fake = FakeSocks5Server()
        self.addCleanup(fake.close)
        listen, _ = self.start_forwarder(fake)
        payload = os.urandom(1_500_000)
        with socket.create_connection(listen.getsockname(), timeout=10) as cli:
            sender = threading.Thread(target=lambda: (cli.sendall(payload), cli.shutdown(socket.SHUT_WR)))
            sender.start()
            got = bytearray()
            while True:
                chunk = cli.recv(65536)
                if not chunk:
                    break
                got += chunk
            sender.join(10)
        self.assertEqual(bytes(got), payload)

    def test_sockets_are_tuned_for_small_messages_and_dead_peers(self):
        fake = FakeSocks5Server()
        self.addCleanup(fake.close)
        up = self.fwd.socks5_connect("100.64.0.1", 3426, fake.port, timeout=3)
        self.addCleanup(up.close)
        self.assertTrue(up.getsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY))
        self.assertTrue(up.getsockopt(socket.SOL_SOCKET, socket.SO_KEEPALIVE))

    def test_two_threads_per_connection_and_none_left_after_close(self):
        fake = FakeSocks5Server()
        self.addCleanup(fake.close)
        listen, _ = self.start_forwarder(fake)
        clients = [socket.create_connection(listen.getsockname(), timeout=3) for _ in range(5)]
        for c in clients:
            c.sendall(b"x")
            self.assertEqual(c.recv(1), b"x")
        self.assertEqual(len(self.mcp_threads()), 10)
        for c in clients:
            c.close()
        for _ in range(100):
            if not self.mcp_threads():
                break
            time.sleep(0.05)
        self.assertEqual(self.mcp_threads(), [])

    def test_serve_returns_when_the_listener_is_closed(self):
        fake = FakeSocks5Server()
        self.addCleanup(fake.close)
        listen, t = self.start_forwarder(fake)
        listen.close()
        t.join(3)
        self.assertFalse(t.is_alive())

    def test_failed_socks_connect_closes_the_client(self):
        fake = FakeSocks5Server(reply_code=5)
        self.addCleanup(fake.close)
        listen, _ = self.start_forwarder(fake)
        with socket.create_connection(listen.getsockname(), timeout=3) as cli:
            cli.settimeout(3)
            self.assertEqual(cli.recv(10), b"")


class VmBootWaitTest(unittest.TestCase):
    """wait_for_url follows the server log from an offset; main() is not run (it kills processes)."""

    def setUp(self):
        with open(os.path.join(HERE, "vm_boot.py"), encoding="utf-8") as f:
            src = f.read().rstrip()
        self.assertTrue(src.endswith("\nmain()"))
        ns = {"__name__": "vm_boot_under_test"}
        exec(compile(src[: -len("main()")], "vm_boot.py", "exec"), ns)
        self.boot = ns
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.log = os.path.join(self.tmp.name, "server.log")
        ns["LOG"] = self.log

    def run_wait(self, proc, **kw):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.boot["wait_for_url"](proc, poll_s=0.01, **kw)
        return out.getvalue()

    def test_url_split_across_writes_is_found_once_complete(self):
        proc = mock.Mock(poll=mock.Mock(return_value=None))

        def writer():
            for part in ("starting\n", "COLAB_YOGA_URL=https://abc", ".gradio.live\n"):
                time.sleep(0.05)
                with open(self.log, "a", encoding="utf-8", newline="\n") as f:
                    f.write(part)

        t = threading.Thread(target=writer)
        t.start()
        out = self.run_wait(proc, wait_seconds=5)
        t.join(5)
        self.assertEqual(out.strip(), "WAKE_URL:https://abc.gradio.live")

    def test_exit_and_timeout_report_errors_with_the_log_tail(self):
        with open(self.log, "w", encoding="utf-8", newline="\n") as f:
            f.write("Traceback boom\n")
        out = self.run_wait(mock.Mock(poll=mock.Mock(return_value=3), returncode=3), wait_seconds=5)
        self.assertIn("WAKE_ERROR: 服务进程已退出 (exit=3)", out)
        self.assertIn("boom", out)
        out = self.run_wait(mock.Mock(poll=mock.Mock(return_value=None)), wait_seconds=0.1)
        self.assertIn("WAKE_ERROR: 启动超时", out)

    def test_each_poll_reads_only_new_bytes(self):
        with open(self.log, "w", encoding="utf-8", newline="\n") as f:
            f.write("x" * 1000 + "\n")
        sizes = []
        real_open = open

        class Spy:
            def __init__(self, fh):
                self.fh = fh

            def __enter__(self):
                self.fh.__enter__()
                return self

            def __exit__(self, *exc):
                return self.fh.__exit__(*exc)

            def seek(self, pos):
                return self.fh.seek(pos)

            def read(self):
                data = self.fh.read()
                sizes.append(len(data))
                return data

        def spy_open(path, mode="r", *a, **k):
            fh = real_open(path, mode, *a, **k)
            return Spy(fh) if path == self.log and "b" in mode else fh

        proc = mock.Mock(poll=mock.Mock(side_effect=[None, None, None, 1]), returncode=1)
        self.boot["open"] = spy_open
        out = self.run_wait(proc, wait_seconds=5)
        self.assertIn("WAKE_ERROR", out)
        self.assertEqual(sizes[:4], [1001, 0, 0, 0])


class ApiTokenTest(BoundStatusTestCase):
    """The public health response is minimal; status and control APIs need a token."""

    MUTATING = (
        ("post", "/api/touch", {}),
        ("post", "/api/config_idle", {"idle_timeout_minutes": 0}),
        ("post", "/api/load_model", {"model_id": "gemma4-31b"}),
        ("post", "/api/unload_model", {"model_id": ""}),
        ("post", "/api/disconnect", {}),
    )

    def bare(self):
        return TestClient(srv.create_app())  # no Authorization header

    def test_full_status_and_logs_require_the_control_token(self):
        marker = 'private-runner-log-sentinel'
        with mock.patch.object(srv, 'get_console_lines', return_value=[marker]):
            for path in ('/api/status', '/api/status?model_id=x'):
                response = self.bare().get(path)
                self.assertEqual(response.status_code, 401)
                self.assertNotIn(marker, response.text)
            response = self.client.get('/api/status')
            self.assertEqual(response.status_code, 200)
            self.assertIn(marker, response.json()['console_lines'])

    def test_public_health_has_only_keeper_fields_and_does_not_reset_idle(self):
        before = srv.LAST_ACTIVE_TIME
        marker = 'private-runner-log-sentinel'
        with mock.patch.object(srv, 'get_console_lines', return_value=[marker]), \
                mock.patch.object(srv, 'get_hardware_snapshot', side_effect=AssertionError('private telemetry')):
            response = self.bare().get('/health')
        self.assertEqual(response.status_code, 200)
        self.assertEqual(set(response.json()), {'ok', 'idle_seconds', 'idle_remaining_seconds',
                                               'idle_timeout_minutes', 'is_downloading', 'is_loading_vram', 'llm_online'})
        self.assertTrue(response.json()['ok'])
        self.assertNotIn(marker, response.text)
        self.assertNotIn(TEST_TOKEN, response.text)
        self.assertEqual(srv.LAST_ACTIVE_TIME, before)
        self.assertEqual(self.bare().post('/health').status_code, 401)

    def test_health_is_open_and_everything_else_is_closed_without_a_token(self):
        c = self.bare()
        self.assertEqual(c.get("/health").status_code, 200)
        self.assertEqual(c.get("/api/status").status_code, 401)
        self.assertEqual(c.get("/api/status?model_id=x").status_code, 401)
        with mock.patch.object(srv, "begin_model_load") as load, \
                mock.patch.object(srv, "disconnect_colab_runtime") as disc, \
                mock.patch.object(srv, "unload_model") as unload:
            for method, path, body in self.MUTATING:
                r = getattr(c, method)(path, json=body)
                self.assertEqual(r.status_code, 401, path)
                self.assertEqual(r.headers.get("www-authenticate"), "Bearer")
            load.assert_not_called()
            disc.assert_not_called()
            unload.assert_not_called()
        self.assertEqual(srv.IDLE_TIMEOUT_MINUTES, 30)  # config_idle 0 did not take effect
        self.assertEqual(c.get("/api/nothing").status_code, 401)
        self.assertEqual(c.post("/api/status", json={}).status_code, 401)

    def test_wrong_malformed_or_stale_tokens_are_refused(self):
        c = self.bare()
        for header in ("Bearer nope", "Bearer", "Basic " + TEST_TOKEN, TEST_TOKEN, "Bearer " + TEST_TOKEN + "x",
                       "bearer  "):
            r = c.post("/api/touch", json={}, headers={"Authorization": header})
            self.assertEqual(r.status_code, 401, header)

    def test_the_token_opens_every_call(self):
        c = self.bare()
        h = {"Authorization": "Bearer " + TEST_TOKEN}
        self.assertEqual(c.post("/api/touch", json={}, headers=h).status_code, 200)
        self.assertEqual(c.post("/api/config_idle", json={"idle_timeout_minutes": 45}, headers=h).json()
                         ["idle_timeout_minutes"], 45)
        with mock.patch.object(srv, "disconnect_colab_runtime", return_value=(True, "bye")):
            self.assertEqual(c.post("/api/disconnect", json={}, headers=h).json(), {"ok": True, "message": "bye"})
        # the scheme name is case-insensitive
        self.assertEqual(c.post("/api/touch", json={}, headers={"Authorization": "bearer " + TEST_TOKEN}).status_code, 200)

    def test_no_token_configured_means_closed_not_open(self):
        srv.API_TOKEN = ""
        c = self.bare()
        self.assertEqual(c.get("/health").status_code, 200)
        self.assertEqual(c.get("/api/status").status_code, 401)
        self.assertEqual(c.post("/api/touch", json={}, headers={"Authorization": "Bearer "}).status_code, 401)
        self.assertEqual(c.post("/api/touch", json={}).status_code, 401)

    def test_a_loopback_source_is_not_trusted(self):
        # The tunnel's forwarder connects from 127.0.0.1, so the source address proves nothing.
        c = TestClient(srv.create_app(), client=("127.0.0.1", 50000))
        self.assertEqual(c.post("/api/disconnect", json={}).status_code, 401)

    def test_the_token_never_reaches_status_or_the_console_buffer(self):
        body = json.dumps(self.client.get("/api/status").json())
        self.assertNotIn(TEST_TOKEN, body)
        self.client.post("/api/touch", json={})
        self.assertFalse(any(TEST_TOKEN in line for line in srv.get_console_lines()))


class LoadApiTokenTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.path = os.path.join(self.tmp.name, "colab_yoga_token")
        for p in (mock.patch.object(srv, "API_TOKEN_FILE", self.path),
                  mock.patch.dict(os.environ, {}, clear=False)):
            p.start()
            self.addCleanup(p.stop)
        os.environ.pop("COLAB_YOGA_TOKEN", None)
        self.addCleanup(setattr, srv, "API_TOKEN", "")

    def test_reads_the_file_the_wake_uploaded(self):
        with open(self.path, "w", encoding="utf-8", newline="") as f:
            f.write("from-wake\n")
        self.assertEqual(srv.load_api_token(), "from-wake")
        self.assertEqual(srv.API_TOKEN, "from-wake")

    def test_environment_wins_over_the_file(self):
        with open(self.path, "w", encoding="utf-8", newline="") as f:
            f.write("from-file")
        with mock.patch.dict(os.environ, {"COLAB_YOGA_TOKEN": " from-env "}):
            self.assertEqual(srv.load_api_token(), "from-env")

    def test_makes_and_stores_one_when_none_was_given(self):
        token = srv.load_api_token()
        self.assertGreaterEqual(len(token), 32)
        with open(self.path, encoding="utf-8") as f:
            self.assertEqual(f.read(), token)  # discover_url finds it here
        self.assertEqual(srv.load_api_token(), token)  # and a restart keeps it

    def test_main_loads_the_token_before_serving(self):
        order = []
        with mock.patch.object(srv, "load_api_token", side_effect=lambda: order.append("token")), \
                mock.patch.object(srv, "install_console_mirror"), \
                mock.patch.object(srv, "_USE", mock.Mock(start=lambda uptime: order.append("use"))), \
                mock.patch.object(srv, "load_what_the_wake_asked_for", lambda: order.append("load")), \
                mock.patch.object(srv.threading, "Thread"), \
                mock.patch.dict(sys.modules, {"uvicorn": mock.Mock(run=lambda *a, **k: order.append("serve"))}):
            srv.main()
        self.assertEqual(order, ["token", "use", "load", "serve"])


class RunnerRegistryTest(BoundStatusTestCase):
    """The model list is the runners file; an unknown alias is never guessed into a model."""

    def probe(self, alias):
        opener = FakeOpener({"/health": {}, "/v1/models": {"data": [{"id": alias}]}})
        with mock.patch.object(srv, "_local_opener", return_value=opener):
            return _REAL_PROBE()

    def test_aliases_come_from_the_file(self):
        self.assertEqual(srv.runner_alias_to_id(), ALIAS_TO_SLUG)
        for slug, alias in SHIPPED_ALIASES.items():
            self.assertEqual(self.probe(alias).model_id, slug)
            srv.reset_status_caches()

    def test_a_model_the_user_added_is_found_by_its_alias(self):
        self.write_models({**SHIPPED_ALIASES, "my-70b": "My-70B-Q5"}, names={"gemma4-31b": "Gemma-4-31B (Q8_0)"})
        got = self.probe("My-70B-Q5")
        self.assertEqual((got.model_id, got.served_alias), ("my-70b", "My-70B-Q5"))
        self.assertEqual(srv.model_display_name("my-70b"), "My-70B-Q5")  # the entry has no name: alias
        self.assertEqual(srv.model_display_name("gemma4-31b"), "Gemma-4-31B (Q8_0)")  # the entry's own name

    def test_an_unknown_alias_is_not_guessed_and_not_taken_for_running(self):
        got = self.probe("Totally-Other-Model")
        self.assertEqual((got.model_id, got.served_alias), ("", "Totally-Other-Model"))
        self.assertIn("Totally-Other-Model", got.mode_label)

    def test_unknown_alias_in_status_shows_the_alias_and_no_known_model(self):
        self.probe_alias = "Totally-Other-Model"
        body = self.fresh_status()
        self.assertEqual(body["llm_server"]["model_id"], "")
        self.assertEqual(body["llm_server"]["alias"], "Totally-Other-Model")
        self.assertEqual(body["loaded_model_ids"], ["Totally-Other-Model"])
        for slug in SHIPPED_ALIASES:
            self.assertNotIn(slug, body["loaded_model_ids"])

    def test_loading_a_known_model_is_not_skipped_because_an_unknown_one_runs(self):
        self.probe_alias = "Totally-Other-Model"
        with mock.patch.object(srv, "_ensure_mcp_bridge"), mock.patch.object(srv, "_kill_llama_8081") as kill, \
                mock.patch.object(srv.time, "sleep"), \
                mock.patch.object(srv, "_sync_kernel_8081_to_loaded_runtimes", return_value=None):
            ok, msg = srv._run_kernel_llm_boot("qwen38-huihui-v2")
        self.assertNotIn("已在 :8081 运行", msg)
        kill.assert_called_once()  # the unknown model was replaced, not mistaken for the target

    def test_no_runners_file_means_no_known_models(self):
        os.remove(self.models_path)
        srv.reset_status_caches()
        self.assertEqual(srv.runner_alias_to_id(), {})
        self.assertEqual(self.probe(HUIHUI_ALIAS).model_id, "")

    def test_unreadable_or_odd_runners_files_do_not_raise(self):
        cases = (("not json", {}), ("[]", {}), ('{"a": 1, "b": {"alias": 7}, "c": {"alias": ""}}', {"7": "b"}))
        for text, want in cases:
            with open(self.models_path, "w", encoding="utf-8", newline="") as f:
                f.write(text)
            srv.reset_status_caches()
            self.assertEqual(srv.runner_alias_to_id(), want, text)

    def test_the_file_is_read_again_only_when_it_changes(self):
        with mock.patch.object(srv.json, "load", wraps=srv.json.load) as load:
            for _ in range(5):
                srv.runner_alias_to_id()
            self.assertEqual(load.call_count, 1)
            self.write_models({"only": "Only-One"})
            self.assertEqual(srv.runner_alias_to_id(), {"Only-One": "only"})
            self.assertEqual(load.call_count, 2)

    def test_load_model_needs_a_model_id(self):
        with mock.patch.object(srv, "begin_model_load") as load:
            r = self.client.post("/api/load_model", json={"model_id": "  "})
            self.assertEqual(r.status_code, 400)
            load.assert_not_called()


class IdleWatchdogCadenceTest(unittest.TestCase):
    """A chat must reset the idle countdown within one 5 s tick; the MCP bridge checks keep
    their old 15 s / 60 s pace."""

    def test_samples_every_tick_and_checks_the_bridge_less_often(self):
        sleeps, touches, ensure, selftest = [], [], [], []
        ticks = iter([False, True] + [False] * 10)

        def sleep(sec):
            sleeps.append(sec)
            if len(sleeps) > 12:
                raise StopIteration

        with mock.patch.object(srv.time, "sleep", sleep), \
                mock.patch.object(srv, "_sample_llama_8081_slots", lambda: next(ticks)), \
                mock.patch.object(srv, "touch_activity", lambda: touches.append(len(sleeps))), \
                mock.patch.object(srv, "_ensure_mcp_bridge", lambda: ensure.append(len(sleeps))), \
                mock.patch.object(srv, "_mcp_bridge_selftest", lambda: selftest.append(len(sleeps))), \
                mock.patch.object(srv, "_ping_local_colab_jupyter", lambda force=False: None), \
                mock.patch.object(srv, "IDLE_TIMEOUT_MINUTES", 30), \
                mock.patch.object(srv, "LAST_ACTIVE_TIME", time.time()), \
                mock.patch.object(srv, "_probe_kernel_llama_8081", lambda: srv.Probe(srv.Answer.READY, "m")), \
                mock.patch.object(srv, "_USE", mock.Mock()), \
                mock.patch.dict(srv.TASK_STATE, {"is_downloading": False, "is_loading_vram": False}):
            with self.assertRaises(StopIteration):
                srv._idle_watchdog_loop()
        self.assertEqual(set(sleeps), {srv.WATCHDOG_TICK_S})
        self.assertEqual(srv.WATCHDOG_TICK_S, 5)
        self.assertEqual(touches, [2])  # the tick that saw inference
        self.assertEqual(ensure, [3, 6, 9, 12])
        self.assertEqual(selftest, [12])


class McpBridgeConfiguredTests(unittest.TestCase):
    """mcp_bridge.configured says whether the runners name a local_tailscale_ip to forward to,
    the same target _ensure_mcp_bridge uses; the older fields stay."""

    def test_configured_follows_the_kernel_mcp_target(self) -> None:
        with mock.patch.object(srv, "_kernel_mcp_target", return_value=None):
            st = srv.get_mcp_bridge_status()
        self.assertIs(st["configured"], False)
        for key in ("listening", "owner", "reachable", "error", "checked_age_s"):
            self.assertIn(key, st)
        with mock.patch.object(srv, "_kernel_mcp_target", return_value=("100.64.0.1", 3426, 1055)):
            self.assertIs(srv.get_mcp_bridge_status()["configured"], True)


class FakeLlama:
    """A real HTTP server in the place of :8081. `mode` is how it behaves; `asked` is every request."""

    def __init__(self, mode="ready", alias=HUIHUI_ALIAS):
        self.mode, self.alias, self.asked = mode, alias, []
        self.slots = [{"id": 0, "n_ctx": 262144, "is_processing": False, "id_task": 1, "n_past": 10}]
        self.hung = threading.Event()
        fake = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                if self.path.startswith("/_serve/"):  # what a boot script does here instead of starting a model
                    fake.alias, fake.mode = self.path.rsplit("/", 1)[1], "ready"
                    return self.answer(200, {})
                fake.asked.append((self.command, self.path))
                if fake.mode == "hang":
                    fake.hung.wait(20)
                elif fake.mode == "loading":
                    self.answer(503, {"error": {"message": "Loading model"}})
                elif fake.mode != "down":  # down: the connection just ends
                    self.answer(200, {"/health": {"status": "ok", "loaded": fake.mode != "unloaded"},
                                      "/v1/models": {"data": [{"id": fake.alias}]},
                                      "/slots": fake.slots}.get(self.path, {}))

            do_POST = do_GET

            def answer(self, code, body):
                raw = json.dumps(body).encode()
                self.send_response(code)
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

            def log_message(self, *args):
                pass

        self.httpd = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.httpd.daemon_threads = True
        self.port = self.httpd.server_address[1]
        self.direct = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        threading.Thread(target=self.httpd.serve_forever, kwargs={"poll_interval": 0.02}, daemon=True).start()

    def open(self, url, timeout=None):  # as the server's opener for :8081
        return self.direct.open(url.replace(":8081/", ":%d/" % self.port), timeout=timeout)

    def close(self):
        self.hung.set()
        self.httpd.shutdown()
        self.httpd.server_close()


class LiveLlmTestCase(BoundStatusTestCase):
    """The real probe against a real HTTP server; processes are entries of a made-up /proc."""

    def setUp(self):
        super().setUp()
        srv._probe_kernel_llama_8081.side_effect = _REAL_PROBE
        self.llama = FakeLlama()
        self.addCleanup(self.llama.close)
        for name, value in (("_local_opener", lambda: self.llama), ("HEALTH_TIMEOUT_S", 0.15), ("SLOTS_TIMEOUT_S", 0.15)):
            self.patch(srv, name, value)

    def patch(self, target, name, value, **kw):
        p = mock.patch.object(target, name, value, **kw)
        p.start()
        self.addCleanup(p.stop)

    def add_process(self, pid, *argv, group=1, state="S"):
        folder = os.path.join(srv.PROC_DIR, str(pid))
        os.makedirs(folder)
        with open(os.path.join(folder, "stat"), "w", newline="\n") as f:
            f.write(f"{pid} (a (b) c) {state} 1 {group} {group} 0 -1\n")
        with open(os.path.join(folder, "cmdline"), "wb") as f:
            f.write("\0".join(argv).encode() + b"\0")

    def remove_process(self, pid):
        folder = os.path.join(srv.PROC_DIR, str(pid))
        for name in os.listdir(folder):
            os.remove(os.path.join(folder, name))
        os.rmdir(folder)

    def llm(self):
        return self.fresh_status()["llm_server"]

    def until(self, what, seconds=10):
        deadline = time.monotonic() + seconds
        while not what():
            self.assertLess(time.monotonic(), deadline, "waited in vain")
            _REAL_SLEEP(0.01)


class LlmStateTest(LiveLlmTestCase):
    def test_each_answer_of_8081_is_one_state(self):
        for mode, state in (("ready", "ready"), ("loading", "starting"), ("unloaded", "off"), ("down", "off"), ("ready", "ready")):
            self.llama.mode = mode
            llm = self.llm()
            self.assertEqual((llm["state"], llm["online"]), (state, state == "ready"), mode)
            self.assertEqual(self.client.get("/health").json()["llm_online"], state == "ready")
            self.assertEqual(llm["model_id"], "qwen38-huihui-v2" if state == "ready" else "")
        self.assertEqual(json.loads(json.dumps(llm))["state"], "ready")

    def test_nobody_listening_is_off(self):
        self.llama.port = free_port()
        self.assertEqual(self.llm()["state"], "off")

    def test_a_load_is_starting_whatever_8081_says(self):
        for mode in ("ready", "unloaded", "down"):
            self.llama.mode = mode
            with mock.patch.dict(srv.TASK_STATE, {"is_loading_vram": True}):
                llm = self.llm()
            self.assertEqual((llm["state"], llm["online"]), ("starting", False), mode)

    def test_silent_for_30_seconds_with_its_processes_there_is_stuck(self):
        clock = FakeClock()
        self.patch(srv, "_mono", clock)
        self.add_process(500, "/x/llama-server", "--port", "8081")
        self.assertEqual(self.llm()["state"], "ready")
        self.llama.mode = "hang"
        for later, state in ((0, "ready"), (29, "ready"), (1, "stuck")):
            clock.now += later
            body = self.fresh_status()
            self.assertEqual((body["llm_server"]["state"], body["llm_server"]["online"]), (state, state == "ready"))
            self.assertEqual(body["llm_server"]["model_id"], "qwen38-huihui-v2")  # which one hangs
            self.assertEqual(body["loaded_model_ids"], ["qwen38-huihui-v2"])
        self.llama.mode = "ready"
        self.assertEqual(self.llm()["state"], "ready")

    def test_one_answer_in_between_starts_the_30_seconds_anew(self):
        clock = FakeClock()
        self.patch(srv, "_mono", clock)
        self.add_process(500, "/x/llama-server", "--port", "8081")
        for mode, later, state in (("hang", 0, "starting"), ("loading", 20, "starting"), ("hang", 5, "starting"),
                                   ("hang", 29, "starting"), ("hang", 1, "stuck")):
            self.llama.mode = mode
            clock.now += later
            self.assertEqual(self.llm()["state"], state)

    def test_silence_without_a_process_is_off(self):
        self.llama.mode = "hang"
        self.add_process(500, "/x/llama-server", "--port", "8081", state="Z")
        self.add_process(501, "python", "-u", "/content/colab_yoga_server.py")
        self.assertEqual(self.llm()["state"], "off")

    def test_the_recorded_process_group_counts_whatever_its_name(self):
        self.patch(os, "getpgrp", lambda: 7, create=True)
        with open(srv.LLM_PGID_FILE, "w") as f:
            f.write("600")
        self.add_process(601, "some-engine", group=600)
        self.add_process(602, "other", group=602)
        self.add_process(603, "/s/strata", "--pack", "/p")
        self.add_process(604, "python3", "/s/serve/server.py", "--port", "8081")
        self.add_process(605, "/x/llama-server", "--port", "9000")
        self.assertEqual(sorted(srv._llm_8081_pids()), [601, 603, 604])

    def test_stuck_is_no_use_of_the_machine_and_nothing_ever_asks_for_inference(self):
        clock, ticks = FakeClock(), []
        self.patch(srv, "_mono", clock)
        self.add_process(500, "/x/llama-server", "--port", "8081")
        self.fresh_status()
        srv._sample_llama_8081_slots()
        self.llama.mode = "hang"
        srv._USE.start(0)
        srv.LAST_ACTIVE_TIME = began = time.time() - 60

        def tick(seconds):
            clock.now += seconds
            ticks.append(srv.llm_state().value)
            if len(ticks) > 9:
                raise StopIteration

        with mock.patch.object(srv.time, "sleep", tick), self.assertRaises(StopIteration):
            srv._idle_watchdog_loop()
        self.assertNotIn("starting", ticks)
        self.assertEqual((ticks[0], ticks[-1]), ("ready", "stuck"))  # noticed with no console asking
        self.assertEqual(srv.LAST_ACTIVE_TIME, began)
        self.assertEqual(srv._USE.snapshot(), {"busy_s": 0, "loading_s": 0, "idle_s": 45})
        self.assertLessEqual(set(self.llama.asked), {("GET", p) for p in ("/health", "/v1/models", "/slots", "/v1/status")})


class WatchdogTest(LiveLlmTestCase):
    def test_two_silences_far_apart_are_no_long_one(self):
        # A console's status call meets each; in between only the watchdog looks, and all is well.
        clock, states = FakeClock(), []
        self.patch(srv, "_mono", clock)
        self.add_process(500, "/x/llama-server", "--port", "8081")
        self.fresh_status()

        def tick(seconds):
            clock.now += seconds
            if len(states) in (1, 20):  # 95 s apart
                self.llama.mode = "hang"
                self.client.get("/api/status")
                self.until(lambda: not srv._PROBE_CELL._refreshing)
                self.llama.mode = "ready"
            states.append(srv.llm_state().value)
            if len(states) > 22:
                raise StopIteration

        with mock.patch.object(srv.time, "sleep", tick), self.assertRaises(StopIteration):
            srv._idle_watchdog_loop()
        self.assertEqual(set(states), {"ready"})

    def run_loop(self, *samples, seconds=5):
        """The loop over these samples (an exception is raised); then the machine is idle and released."""
        clock, left, out = FakeClock(), list(samples), io.StringIO()

        def sample():
            got = left.pop(0)
            if isinstance(got, Exception):
                raise got
            return got

        def sleep(_):
            clock.now += seconds
            if not left:
                srv.LAST_ACTIVE_TIME = 0.0
                left.append(False)

        disconnect = mock.Mock(return_value=(True, "bye"))
        with mock.patch.object(srv, "_mono", clock), mock.patch.object(srv.time, "sleep", sleep), \
                mock.patch.object(srv, "_sample_llama_8081_slots", sample), \
                mock.patch.object(srv, "disconnect_colab_runtime", disconnect), contextlib.redirect_stdout(out):
            srv._USE.start(0)
            srv._idle_watchdog_loop()  # returns: a release ends it
        self.assertEqual(disconnect.call_count, 1)
        return out.getvalue()

    def test_an_error_costs_one_round_and_is_logged_once(self):
        said = self.run_loop(*[RuntimeError("no luck")] * 4, True, False)
        self.assertEqual(said.count("Traceback"), 1)
        self.assertIn("RuntimeError: no luck", said)
        self.assertEqual(srv._USE.snapshot()["busy_s"], 25)  # the round after the errors counted

    def test_the_same_error_is_logged_again_after_a_while_and_another_at_once(self):
        said = self.run_loop(*[RuntimeError("no luck")] * 5, seconds=300)
        self.assertEqual(said.count("Traceback"), 3)  # at 5, 15 and 25 min
        said = self.run_loop(RuntimeError("a"), KeyError("b"), RuntimeError("a"))
        self.assertEqual(said.count("Traceback"), 2)

    def test_a_chat_counts_although_no_thread_can_start_for_the_heartbeat(self):
        srv.LAST_ACTIVE_TIME = 0.0
        touched = []
        srv._ping_local_colab_jupyter.side_effect = lambda force: touched.append(srv.LAST_ACTIVE_TIME) or (_ for _ in ()).throw(
            RuntimeError("can't start new thread"))
        self.run_loop(True, True)
        self.assertGreater(min(touched[:2]), 0)


class UseMeterTest(BoundStatusTestCase):
    def setUp(self):
        super().setUp()
        self.clock = FakeClock()
        p = mock.patch.object(srv, "_mono", self.clock)
        p.start()
        self.addCleanup(p.stop)

    def on_file(self):
        with open(srv.USE_FILE, encoding="utf-8") as f:
            return json.load(f)

    def test_the_time_before_the_first_count_is_loading(self):
        srv._USE.start(400)
        self.assertEqual(self.on_file(), {"busy_s": 0, "loading_s": 400, "idle_s": 0})
        self.assertEqual(self.client.get("/api/status").json()["use"], self.on_file())
        self.assertNotIn("use", self.client.get("/health").json())

    def test_real_intervals_count_and_a_late_one_for_30_seconds_at_most(self):
        srv._USE.start(0)
        for key, seconds in (("busy_s", 5.5), ("busy_s", 7.5), ("idle_s", 6), ("loading_s", 300), ("idle_s", 30)):
            self.clock.now += seconds
            srv._USE.count(key)
        self.assertEqual(srv._USE.snapshot(), {"busy_s": 13, "loading_s": 30, "idle_s": 36})

    def test_written_when_the_kind_changes_and_else_every_30_seconds(self):
        srv._USE.start(0)
        with mock.patch.object(srv, "write_json", wraps=srv.write_json) as write:
            for _ in range(13):
                self.clock.now += 5
                srv._USE.count("idle_s")
            self.assertEqual(write.call_count, 3)  # after 5, 35 and 65 s
            self.clock.now += 5
            srv._USE.count("busy_s")
            self.assertEqual(write.call_count, 4)
        self.assertEqual(self.on_file(), {"busy_s": 5, "loading_s": 0, "idle_s": 65})
        self.assertEqual([n for n in os.listdir(os.path.dirname(srv.USE_FILE)) if n.endswith(".tmp")], [])

    def test_a_server_started_anew_goes_on_and_adds_no_uptime(self):
        srv.write_json(srv.USE_FILE, {"busy_s": 10, "loading_s": 20, "idle_s": 30})
        srv._USE.start(9999)
        self.clock.now += 5
        srv._USE.count("busy_s")
        self.assertEqual(self.on_file(), {"busy_s": 15, "loading_s": 20, "idle_s": 30})

    def test_a_broken_file_starts_over_and_says_so_once(self):
        for text in ("", "{", "[]", '{"busy_s": 1}', '{"busy_s": -1, "loading_s": 0, "idle_s": 0}',
                     '{"busy_s": 1.5, "loading_s": 0, "idle_s": 0}', '{"busy_s": true, "loading_s": 0, "idle_s": 0}'):
            with open(srv.USE_FILE, "w", encoding="utf-8") as f:
                f.write(text)
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                srv._USE.start(60)
            self.assertEqual(len(out.getvalue().splitlines()), 1, text)
            self.assertEqual(self.on_file(), {"busy_s": 0, "loading_s": 60, "idle_s": 0}, text)

    def test_loading_comes_before_inference_before_idle(self):
        kinds = iter(((True, True), (True, False), (False, True), (False, False)))  # loading, inference

        def sample():
            loading, active = next(kinds)
            srv.TASK_STATE["is_loading_vram"] = loading
            return active

        left = [5]

        def tick(seconds):
            left[0] -= 1
            if not left[0]:
                raise StopIteration
            self.clock.now += seconds

        srv._USE.start(0)
        with mock.patch.object(srv.time, "sleep", tick), mock.patch.object(srv, "_sample_llama_8081_slots", sample), \
                self.assertRaises(StopIteration):
            srv._idle_watchdog_loop()
        self.assertEqual(srv._USE.snapshot(), {"busy_s": 5, "loading_s": 10, "idle_s": 5})


class StopServerTest(LiveLlmTestCase):
    """_kill_llama_8081 returns when the processes are gone, not after a fixed time."""

    def setUp(self):
        super().setUp()
        self.killed = []
        self.patch(subprocess, "run", lambda cmd, **kw: self.killed.append(cmd))
        self.patch(srv.signal, "SIGKILL", 9, create=True)
        self.add_process(500, "/x/llama-server", "--port", "8081")

    def test_waits_until_the_process_has_ended(self):
        threading.Timer(0.3, self.remove_process, (500,)).start()
        with mock.patch.object(os, "kill") as kill:
            srv._kill_llama_8081()
        self.assertEqual(srv._llm_8081_pids(), [])
        kill.assert_not_called()
        self.assertEqual([cmd[0] for cmd in self.killed], ["pkill"] * 3)

    def test_kills_what_does_not_end_by_itself(self):
        self.patch(srv, "LLM_STOP_WAIT_S", 0.1)
        with mock.patch.object(os, "kill", side_effect=lambda pid, sig: self.remove_process(pid)) as kill:
            srv._kill_llama_8081()
        self.assertEqual(kill.call_args_list, [mock.call(500, 9)])

    def test_unload_stops_one_that_does_not_answer(self):
        self.llama.mode = "hang"
        self.patch(srv, "_kill_llama_8081", mock.Mock(side_effect=lambda: self.remove_process(500)))
        body = self.client.post("/api/unload_model", json={}).json()
        self.assertIn("已停止", body["task_message"])
        self.assertEqual((body["llm_server"]["state"], srv._llm_8081_pids()), ("off", []))


class BootTestCase(LiveLlmTestCase):
    """Loads with real boot scripts, as processes of their own."""

    A, B = "qwen38-huihui-v2", "gemma4-31b"
    SERVE = "import os, sys, time, urllib.request as u\nu.build_opener(u.ProxyHandler({})).open('http://127.0.0.1:%d/_serve/%s')\n"
    BANNER = "print('总启动耗时： 1.0s')\n"

    def setUp(self):
        super().setUp()
        self.llama.mode = "down"
        self.disk = tempfile.TemporaryDirectory()
        self.addCleanup(self.disk.cleanup)
        self.runners = {slug: {"slug": slug, "alias": alias, "root_dir": self.path(slug), "code": self.SERVE % (self.llama.port, alias) + self.BANNER,
                               "files": [{"name": "Q4/" + slug + ".gguf", "local_subdir": "Q4", "size": 1000}]}
                        for slug, alias in SHIPPED_ALIASES.items()}
        self.save_runners()
        self.killed = 0
        self.patch(srv, "_kill_llama_8081", self.stop_server)
        self.patch(srv, "RAM_DISKS", (self.path("shm"), self.path("colab")))
        # Waiting for the child alone leaves its output reader free to call
        # the next test's MCP callback. Keep this fixture until both finish.
        self.readers = []
        follow = srv._follow_finishing_script

        def read_to_end(proc, name):
            self.readers.append(threading.current_thread())
            follow(proc, name)

        self.patch(srv, "_follow_finishing_script", read_to_end)
        self.addCleanup(self.stop_all)

    def stop_all(self):
        srv._cancel_load()
        srv._stop_finishing_script()
        self.until(lambda: not srv._LOAD_LOCK.locked())
        for reader in self.readers:
            reader.join(5)
            self.assertFalse(reader.is_alive())

    def stop_server(self):
        self.killed += 1
        self.llama.mode = "down"

    def path(self, *parts):
        return os.path.join(self.disk.name, *parts)

    def save_runners(self):
        with open(self.models_path, "w", encoding="utf-8", newline="\n") as f:
            json.dump(self.runners, f)

    def load(self, slug):
        return self.client.post("/api/load_model", json={"model_id": slug}).json()

    def loaded(self, slug):
        self.load(slug)
        self.until(lambda: not srv.TASK_STATE["is_loading_vram"])
        self.assertEqual(self.client.get("/api/status").json()["loaded_model_ids"], [slug], srv.TASK_STATE["message"])


class DeadScriptTest(BootTestCase):
    """The boot script dies while a child of its group, as the download pool is, holds its output."""

    def setUp(self):
        super().setUp()
        self.note = self.path("child.pid")
        child = f"import os, time; open({self.note!r}, 'w').write(str(os.getpid())); print('pool', flush=True); time.sleep(60)"
        self.runners[self.A]["code"] = f"import subprocess, sys\nsubprocess.Popen([sys.executable, '-c', {child!r}], stdout=sys.stdout)\nsys.exit(1)"
        self.save_runners()
        if os.name == "nt":  # no process groups: the one member left is found by its note
            self.patch(os, "killpg", lambda pgid, sig: self.end_child(), create=True)
        self.addCleanup(self.end_child)
        self.load(self.A)
        self.until(lambda: srv.TASK_STATE["message"] == "pool" and srv._RUNNER["proc"].poll() is not None)
        self.assertTrue(srv.TASK_STATE["is_loading_vram"])

    def end_child(self):
        with contextlib.suppress(OSError):
            with open(self.note) as f:
                os.kill(int(f.read()), srv.signal.SIGTERM)

    def test_a_cancel_reaches_what_it_left(self):
        with mock.patch.object(srv, "LOAD_STOP_WAIT_S", 3, create=True):
            body = self.client.post("/api/unload_model", json={}).json()
        self.assertFalse(body["is_loading_vram"])
        self.loaded(self.B)

    def test_nobody_has_to_cancel_for_the_load_to_end(self):
        with mock.patch.object(srv.time, "sleep", mock.Mock(side_effect=[None, StopIteration])), \
                self.assertRaises(StopIteration):
            srv._idle_watchdog_loop()
        self.until(lambda: not srv.TASK_STATE["is_loading_vram"], seconds=3)
        self.assertIn("exit=1", srv.TASK_STATE["message"])


class FinishingScriptTest(BootTestCase):
    """A boot script may go on for a while after its banner: warm-up, giving back the RAM disk."""

    def finishing(self, slug, after=""):
        """The script of slug, going on after its banner until the gate file is there."""
        gate = self.path(slug + ".gate")
        self.runners[slug]["code"] += f"\nwhile not os.path.exists({gate!r}): time.sleep(0.01)\nprint('收尾完了')\n{after}"
        self.save_runners()
        return gate

    def said(self, out, text):
        return lambda: text in out.getvalue()

    def test_loaded_at_the_banner_and_read_on_to_the_end(self):
        gate, out = self.finishing(self.A), io.StringIO()
        ensured = []
        self.patch(srv, "_ensure_mcp_bridge", lambda: ensured.append(srv._RUNNER["finishing"]))
        with contextlib.redirect_stdout(out):
            self.loaded(self.A)
            script = srv._RUNNER["finishing"]
            self.assertIsNone(script.poll())
            self.assertIn("已装载", srv.TASK_STATE["message"])
            self.assertEqual(srv.TASK_STATE["progress"], 1.0)
            self.until(lambda: len(ensured) == 1)
            self.assertIs(ensured[0], script)
            open(gate, "w").close()
            self.until(self.said(out, "收尾完了"))
            self.until(lambda: len(ensured) == 2)  # again once the script's own forwarder is gone
        self.assertEqual(script.poll(), 0)
        self.assertIsNone(ensured[1])
        self.assertIn("已装载", srv.TASK_STATE["message"])

    def test_an_error_while_finishing_is_logged_and_fails_nothing(self):
        gate, out = self.finishing(self.A, after="sys.exit(3)"), io.StringIO()
        with contextlib.redirect_stdout(out):
            self.loaded(self.A)
            open(gate, "w").close()
            self.until(self.said(out, "exit=3"))
        self.assertIn("已装载", srv.TASK_STATE["message"])
        self.assertEqual(self.llm()["state"], "ready")

    def test_a_banner_without_a_server_waits_for_it_or_fails(self):
        self.runners[self.A]["code"] = self.BANNER + self.SERVE % (self.llama.port, HUIHUI_ALIAS) + "sys.exit(4)"
        self.runners[self.B]["code"] = self.BANNER + "import sys; sys.exit(5)"
        self.save_runners()
        self.loaded(self.A)
        self.assertIn("已装载", srv.TASK_STATE["message"])
        ok, msg = srv._run_kernel_llm_boot(self.B)
        self.assertFalse(ok)
        self.assertIn("exit=5", msg)

    def test_a_switch_ends_the_finishing_script_before_the_old_server(self):
        self.finishing(self.A)
        out, order = io.StringIO(), []
        with contextlib.redirect_stdout(out):
            self.loaded(self.A)
            script = srv._RUNNER["finishing"]
            self.patch(srv, "_kill_llama_8081", lambda: (order.append(script.poll()), self.stop_server()))
            self.loaded(self.B)
        self.assertEqual(len(order), 1)
        self.assertIsNotNone(order[0])  # it had ended when the server was stopped
        self.assertNotIn("收尾时出错", out.getvalue())

    def test_loading_the_same_model_again_leaves_it_finishing(self):
        self.finishing(self.A)
        self.loaded(self.A)
        script = srv._RUNNER["finishing"]
        self.loaded(self.A)
        self.assertIs(srv._RUNNER["finishing"], script)
        self.assertIsNone(script.poll())
        self.assertEqual(self.killed, 0)

    def test_unload_ends_it_but_not_for_another_model(self):
        self.finishing(self.A)
        self.loaded(self.A)
        script = srv._RUNNER["finishing"]
        self.client.post("/api/unload_model", json={"model_id": self.B})
        self.assertIsNone(script.poll())
        body = self.client.post("/api/unload_model", json={"model_id": self.A}).json()
        self.assertIsNotNone(script.poll())
        self.assertEqual((body["llm_server"]["state"], body["loaded_model_ids"]), ("off", []))


class CancelLoadTest(BootTestCase):
    def test_a_cancelled_load_leaves_the_lock_free_for_the_next(self):
        self.runners[self.A]["code"] = "import time\nprint('下载中', flush=True)\ntime.sleep(60)"
        self.save_runners()
        self.load(self.A)
        self.until(lambda: srv.TASK_STATE["message"] == "下载中")
        body = self.client.post("/api/unload_model", json={"model_id": self.A}).json()
        self.assertFalse(body["is_loading_vram"])
        self.assertIn("已停止", body["task_message"])
        self.loaded(self.B)  # at once, and not cancelled with it

    def test_a_cancel_before_the_script_has_started_counts(self):
        reached, gate = threading.Event(), threading.Event()
        self.addCleanup(gate.set)
        self.patch(srv, "_make_room_for", lambda *a: (reached.set(), gate.wait(10)))
        self.load(self.A)
        self.assertTrue(reached.wait(5))
        unload = threading.Thread(target=srv.unload_model)
        unload.start()
        self.until(lambda: srv._RUNNER["cancelled"])
        gate.set()
        unload.join(10)
        self.assertNotIn(("GET", "/v1/models"), self.llama.asked)  # the script would have made it serve
        self.assertEqual(self.llama.mode, "down")
        self.assertFalse(srv._RUNNER["cancelled"])

    def test_an_unload_does_not_call_stopped_what_still_goes_on(self):
        reached, gate = threading.Event(), threading.Event()
        self.addCleanup(gate.set)
        real = srv._make_room_for
        self.patch(srv, "_make_room_for", lambda *a: (reached.set(), gate.wait(20), real(*a)))
        self.patch(srv, "LOAD_STOP_WAIT_S", 0.1, create=True)
        self.load(self.A)
        self.assertTrue(reached.wait(5))
        body = self.client.post("/api/unload_model", json={}).json()
        self.assertTrue(body["is_loading_vram"])
        self.assertIn("正在停止", body["task_message"])
        self.assertNotIn("已停止", body["task_message"])
        refused = self.client.post("/api/load_model", json={"model_id": self.B})  # never dropped without a word
        self.assertEqual((refused.status_code, refused.json()["ok"]), (409, False))
        gate.set()
        self.until(lambda: not srv.TASK_STATE["is_loading_vram"])
        self.assertIn("已取消", srv.TASK_STATE["message"])
        self.loaded(self.B)

    def test_a_cancel_stops_the_clearing_of_the_disk_between_two_files(self):
        folder = self.path("gone")  # a model that left the list
        os.makedirs(folder)
        for i in range(5):
            open(os.path.join(folder, str(i)), "w").close()
        srv.write_json(srv.MODELS_FILE, {"gone": {"root": folder, "used": 1}})
        self.addCleanup(srv._RUNNER.update, cancelled=False)
        for name in ("remove", "unlink"):  # one delete, then the cancel
            real = getattr(os, name)
            self.patch(os, name, lambda path, *a, real=real, **kw: (real(path, *a, **kw), srv._RUNNER.update(cancelled=True))[0])
        ok, msg = srv._run_kernel_llm_boot(self.B)
        self.assertFalse(ok)
        self.assertIn("已取消", msg)
        self.assertEqual(len(os.listdir(folder)) if os.path.isdir(folder) else 0, 4)
        self.assertIn("gone", srv._read_models_on_disk())  # and the next load finds the rest

    def test_a_load_after_an_unload_is_not_killed_by_it(self):
        self.loaded(self.A)
        reached, gate = threading.Event(), threading.Event()
        self.addCleanup(gate.set)

        def slow_stop():
            if not reached.is_set():  # the unload; a load stops the old model at once
                reached.set()
                gate.wait(20)
            self.stop_server()

        self.patch(srv, "_kill_llama_8081", slow_stop)
        unload = threading.Thread(target=srv.unload_model)
        unload.start()
        self.assertTrue(reached.wait(5))
        load = threading.Thread(target=self.load, args=(self.B,))
        load.start()
        deadline = time.monotonic() + 1  # long enough for B to serve, if nothing held it back
        while time.monotonic() < deadline and self.llama.alias != SHIPPED_ALIASES[self.B]:
            time.sleep(0.01)
        gate.set()
        unload.join(10)
        load.join(10)
        self.until(lambda: not srv.TASK_STATE["is_loading_vram"])
        self.assertEqual((self.llama.mode, self.llama.alias), ("ready", SHIPPED_ALIASES[self.B]))
        self.assertIn("已装载", srv.TASK_STATE["message"])

    def test_an_unload_that_lasts_holds_up_a_load_for_a_while_and_nothing_else(self):
        self.patch(srv, "CONTROL_WAIT_S", 0.05)
        began = srv.LAST_ACTIVE_TIME
        with srv._CONTROL_LOCK:
            refused = self.client.post("/api/load_model", json={"model_id": self.B})
            self.assertEqual((refused.status_code, refused.json()["ok"]), (409, False))
            self.assertEqual(self.client.get("/health").status_code, 200)
            self.assertEqual(self.client.get("/api/status").status_code, 200)
            srv.TASK_STATE["is_downloading"] = True
            self.assertFalse(srv._watchdog_tick(1))
            srv.TASK_STATE["is_downloading"] = False
        self.assertGreater(srv.LAST_ACTIVE_TIME, began)
        self.assertFalse(srv._LOAD_LOCK.locked())
        self.loaded(self.B)

    def test_a_thread_that_cannot_start_leaves_nothing_locked(self):
        cell = srv._TTLCell(1.0)
        with mock.patch.object(threading.Thread, "start", side_effect=RuntimeError("can't start new thread")):
            with self.assertRaisesRegex(RuntimeError, "new thread"):
                srv.begin_model_load(self.A, "")
            with self.assertRaisesRegex(RuntimeError, "new thread"):
                cell.refresh_soon(lambda: 1)
        self.assertFalse(srv.TASK_STATE["is_downloading"] or srv.TASK_STATE["is_loading_vram"])
        self.assertFalse(srv._LOAD_LOCK.locked())
        self.assertFalse(cell._refreshing)
        self.loaded(self.A)

    def test_a_script_that_ignores_the_signal_is_killed_with_its_children(self):
        if os.name == "nt":
            self.skipTest("process groups are POSIX")
        child = "import signal, time; signal.signal(signal.SIGTERM, signal.SIG_IGN); print('on', flush=True); time.sleep(60)"
        proc = subprocess.Popen([sys.executable, "-c", "import subprocess, sys\nsubprocess.run([sys.executable, '-c', %r])" % child],
                                stdout=subprocess.PIPE, start_new_session=True)
        self.addCleanup(proc.stdout.close)
        self.assertEqual(proc.stdout.readline(), b"on\n")
        srv._stop_script(proc)
        self.assertEqual(proc.stdout.read(), b"")  # its end: nobody holds the pipe any more


class KeptWeightsTest(BootTestCase):
    """Other models' files stay while 30 GB remain beside what the target still downloads."""

    C = "qwen38-27b-rvn"

    def setUp(self):
        super().setUp()
        self.capacity = 10_000
        self.unfinished = set()
        self.patch(srv, "KEEP_FREE_BYTES", 3000)
        self.patch(srv.shutil, "disk_usage", lambda path: types.SimpleNamespace(free=self.capacity - self.used()))
        self.patch(srv, "_read_disk_gb", lambda: (0.0, 0.0))
        if os.name == "nt":  # no st_blocks: a file made full-size but not written is told apart by hand
            real = srv._bytes_on_disk
            self.patch(srv, "_bytes_on_disk", lambda path: 0 if path in self.unfinished and os.path.exists(path) else real(path))

    def used(self):
        return sum(os.path.getsize(os.path.join(d, n)) for slug in SHIPPED_ALIASES
                   for d, _, names in os.walk(self.path(slug)) for n in names if os.path.join(d, n) not in self.unfinished)

    def shard(self, slug):
        return self.path(slug, "Q4", slug + ".gguf")

    def download(self, slug, size=1000):
        os.makedirs(os.path.dirname(self.shard(slug)), exist_ok=True)
        with open(self.shard(slug), "wb") as f:
            f.write(b"x" * size)
            f.flush()
            os.fsync(f.fileno())  # some file systems give a file its blocks only then

    def cancelled_download(self, slug, size):
        self.runners[slug]["files"][0]["size"] = size
        self.save_runners()
        os.makedirs(os.path.dirname(self.shard(slug)), exist_ok=True)
        with open(self.shard(slug), "wb") as f:
            f.truncate(size)
        self.unfinished.add(self.shard(slug))

    def kept(self):
        return {slug for slug in SHIPPED_ALIASES if os.path.exists(self.shard(slug))}

    def test_with_room_the_other_model_stays_on_disk_but_not_on_the_ram_disks(self):
        self.loaded(self.A)
        self.download(self.A)
        os.makedirs(self.path(self.A, "llama-dist"))
        for base in ("shm", "colab"):
            for slug in (self.A, self.B):
                os.makedirs(self.path(base, slug))
        self.loaded(self.B)
        self.assertEqual(self.kept(), {self.A})
        self.assertEqual((os.listdir(self.path("shm")), os.listdir(self.path("colab"))), ([self.B], [self.B]))
        self.assertTrue(os.path.isdir(self.path(self.B, "llama-dist")))  # the engine moves on
        self.assertFalse(os.path.exists(self.path(self.A, "llama-dist")))

    def test_the_least_recently_used_go_first_and_only_as_many_as_needed(self):
        for slug in (self.A, self.B, self.C):
            self.loaded(slug)
            self.download(slug)
        self.loaded(self.A)  # B is now the oldest
        for capacity, kept in ((7000, {self.A, self.B, self.C}), (6000, {self.A, self.C}), (4000, set())):
            self.capacity = capacity
            srv._make_room_for("glm53-flash", self.runners, self.A)  # 1000 of its own to come
            self.assertEqual(self.kept(), kept, capacity)

    def test_the_model_that_served_until_now_was_used_last(self):
        for slug in (self.A, self.B):
            self.download(slug)
        srv.write_json(srv.MODELS_FILE, {self.A: {"root": self.path(self.A), "used": 1}, self.B: {"root": self.path(self.B), "used": 2}})
        self.capacity = 5000
        srv._make_room_for(self.C, self.runners, self.A)
        self.assertEqual(self.kept(), {self.A})

    def test_what_the_target_has_already_needs_no_room(self):
        for slug in (self.A, self.B):
            self.download(slug)
        self.capacity = 5000  # 3000 free
        self.loaded(self.B)
        self.assertEqual(self.kept(), {self.A, self.B})
        os.remove(self.shard(self.B))
        self.capacity = 4999  # 3999 free, 1000 to come
        srv._make_room_for(self.B, self.runners, "")
        self.assertEqual(self.kept(), set())

    def test_the_file_of_a_cancelled_download_is_no_file(self):
        # It has its full size from the start, by which alone the boot script tells it is there.
        self.cancelled_download(self.B, size=1 << 20)
        self.download(self.A)
        self.capacity = 1000 + (1 << 20) + 2999
        srv._make_room_for(self.B, self.runners, "")
        self.assertEqual(self.kept(), set())

    def test_another_model_keeps_no_unfinished_file(self):
        self.cancelled_download(self.B, size=1 << 20)
        self.download(self.A)
        self.loaded(self.A)
        self.assertEqual(self.kept(), {self.A})

    def test_files_on_the_ram_disk_count_through_their_link(self):
        copy = self.path("shm", self.B, self.B + ".gguf")
        for slug in (self.A, self.B):
            os.makedirs(self.path("shm", slug))
        with open(copy, "wb") as f:
            f.write(b"x" * 1000)
            f.flush()
            os.fsync(f.fileno())
        os.makedirs(os.path.dirname(self.shard(self.B)))
        try:
            os.symlink(copy, self.shard(self.B))
        except OSError:
            self.skipTest("this Windows account may not make links")
        self.assertEqual(srv._drop_unfinished_files(self.runners[self.B]), 0)
        os.remove(copy)
        self.assertEqual(srv._drop_unfinished_files(self.runners[self.B]), 1000)
        self.assertFalse(os.path.lexists(self.shard(self.B)))

    def test_a_model_off_the_list_goes_even_after_a_restart(self):
        self.loaded(self.A)
        self.download(self.A)
        os.makedirs(self.path(self.A, "llama-dist"))
        del self.runners[self.A]
        self.save_runners()
        self.loaded(self.B)  # nothing but the file on disk knows of A
        self.assertFalse(os.path.exists(self.path(self.A)))
        self.assertTrue(os.path.isdir(self.path(self.B, "llama-dist")))

    def test_a_broken_record_costs_the_order_not_the_load(self):
        for text in ("{", "[]", '{"a": {"root": 1}}'):
            with open(srv.MODELS_FILE, "w") as f:
                f.write(text)
            self.assertEqual(srv._read_models_on_disk(), {}, text)
        self.loaded(self.B)
        self.assertEqual(list(srv._read_models_on_disk()), [self.B])


class LoadAfterWakeTest(BootTestCase):
    def wake_asks_for(self, text):
        with open(srv.LOAD_FILE, "w", encoding="utf-8") as f:
            f.write(text)
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            srv.load_what_the_wake_asked_for()
        self.assertFalse(os.path.exists(srv.LOAD_FILE))
        return out.getvalue()

    def test_loads_it_once(self):
        self.wake_asks_for(self.B + "\n")
        self.until(lambda: not srv.TASK_STATE["is_loading_vram"])
        self.assertEqual(self.client.get("/api/status").json()["loaded_model_ids"], [self.B])
        with mock.patch.object(srv, "begin_model_load") as load:
            srv.load_what_the_wake_asked_for()  # a server started anew
        load.assert_not_called()

    def test_what_is_not_on_the_list_is_logged_and_not_loaded(self):
        with mock.patch.object(srv, "begin_model_load") as load:
            self.assertIn("nope", self.wake_asks_for("nope"))
            self.assertIn("''", self.wake_asks_for(""))
            os.remove(self.models_path)
            self.assertIn("没有加载", self.wake_asks_for(self.B))
        load.assert_not_called()


class McpBridgeStartTest(LiveLlmTestCase):
    def test_no_load_waits_for_the_forwarder(self):
        gate, done = threading.Event(), []
        self.addCleanup(gate.set)
        self.patch(srv, "_ensure_mcp_bridge", lambda: (gate.wait(5), done.append(1)))
        self.assertTrue(srv._run_kernel_llm_boot("qwen38-huihui-v2")[0])  # served already
        self.assertEqual(done, [])
        gate.set()
        self.until(lambda: done)


class ReadyLineTest(unittest.TestCase):
    def test_it_is_said_once_the_port_answers(self):
        answers = iter([ConnectionRefusedError(), TimeoutError(), contextlib.nullcontext()])

        def opened(url, timeout):
            self.assertEqual(url, "http://127.0.0.1:7860/health")
            answer = next(answers)
            if isinstance(answer, Exception):
                raise answer
            return answer
        out = io.StringIO()
        with mock.patch.object(srv, "_local_opener", lambda: types.SimpleNamespace(open=opened)), \
                mock.patch.object(srv.time, "sleep"), contextlib.redirect_stdout(out):
            srv._say_ready()
        self.assertEqual(out.getvalue(), "COLAB_YOGA_URL=https://runtime.colab\n")
        self.assertIsNone(next(answers, None))


class GzipStatusTest(BoundStatusTestCase):
    def raw(self, accept):
        with self.client.stream("GET", "/api/status", headers={"Accept-Encoding": accept}) as r:
            return r.headers, b"".join(r.iter_raw())

    def test_compressed_only_when_asked_for_and_worth_it(self):
        with mock.patch.object(srv, "get_console_lines", return_value=["一行日志 " * 10] * 60):
            headers, body = self.raw("gzip, deflate")
            self.assertEqual((headers["content-encoding"], headers["vary"]), ("gzip", "Accept-Encoding"))
            self.assertEqual(int(headers["content-length"]), len(body))
            for accept in ("identity", "br", "gzip;q=0", "gzip; q=0.0"):
                headers, plain = self.raw(accept)
                self.assertNotIn("content-encoding", headers, accept)
                self.assertEqual(json.loads(plain).keys(), json.loads(gzip.decompress(body)).keys())
            self.assertLess(len(body) * 5, len(plain))
        with mock.patch.object(srv, "get_console_lines", return_value=[]), mock.patch.object(srv, "GZIP_MIN_BYTES", 4096):
            self.assertNotIn("content-encoding", self.raw("gzip")[0])


class VmBootMainTest(unittest.TestCase):
    """main() with pkill and pgrep made up; the server it starts is a real process."""

    setUp, run_wait = VmBootWaitTest.setUp, VmBootWaitTest.run_wait

    def run_main(self, killed, alive_for=0):
        """What it slept before the server was started, and what it printed."""
        server = os.path.join(self.tmp.name, "server.py")
        with open(server, "w", newline="\n") as f:
            f.write("print('COLAB_YOGA_URL=https://abc.gradio.live', flush=True)\n")
        slept, alive, started = [], iter([0] * alive_for + [1] * 100), []

        def run(cmd, **kw):
            return types.SimpleNamespace(returncode=next(alive) if cmd[0] == "pgrep" else 0 if cmd[-1] in killed else 1)

        def popen(*a, cwd, **kw):
            started.append((subprocess.Popen(*a, **kw), list(slept)))
            self.addCleanup(started[0][0].wait)
            return started[0][0]

        fake = types.SimpleNamespace(run=run, Popen=popen, STDOUT=subprocess.STDOUT, DEVNULL=subprocess.DEVNULL)
        clock = types.SimpleNamespace(time=time.time, sleep=lambda s: (slept.append(s), time.sleep(0.01)))
        self.boot.update(DEPENDENCIES={}, SERVER=server, subprocess=fake, time=clock)
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.boot["main"]()
        return started[0][1], out.getvalue()

    def test_waits_only_for_a_server_it_has_ended(self):
        self.assertEqual(self.run_main(killed=(), alive_for=3), ([], "WAKE_URL:https://abc.gradio.live\n"))
        old = "python.*/content/colab_yoga_server.py"
        self.assertEqual(self.run_main(killed=(old,), alive_for=3)[0], [0.1] * 3)
        self.assertEqual(self.run_main(killed=(old,))[0], [])

    def test_looks_before_it_sleeps(self):
        with open(self.log, "w", newline="\n") as f:
            f.write("COLAB_YOGA_URL=https://abc.gradio.live\n")
        self.boot["time"] = types.SimpleNamespace(time=time.time, sleep=mock.Mock(side_effect=AssertionError("slept")))
        self.assertIn("WAKE_URL:", self.run_wait(mock.Mock()))


if __name__ == "__main__":
    unittest.main()
