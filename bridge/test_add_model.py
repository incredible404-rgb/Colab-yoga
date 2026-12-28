#!/usr/bin/env python3
"""
The model list (`model_inspect`, `model_add`, `model_remove`, `model_restore`, `model_list`) and sending the list to the running
instance (`push_runners`). Offline: a stand-in for colab-gpu-llm-service's add_model.py really
runs as a process, and the instance is a list of uploads.
"""
from __future__ import annotations

import contextlib
import hashlib
import io
import json
import os
import sys
import tempfile
import types
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))

import colab_yoga_bridge as cb  # noqa: E402

ECHO = ("import json,os,sys\nprint('some noise')\n"
        "print(json.dumps({'ok': True, 'argv': sys.argv[1:], 'hf': os.environ.get('HF_TOKEN', '')}))\n")


class Case(unittest.TestCase):
    def setUp(self) -> None:
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.dir = Path(tmp.name)
        self.patch(cb, "_colab_yoga_config_dir", lambda: str(self.dir))
        self.patch(cb, "_local_mcp_python", lambda: sys.executable)
        self.patch(cb, "local_mcp_script_path", lambda: str(self.dir / "local_mcp.py"))
        env = mock.patch.dict(os.environ)
        env.start()
        self.addCleanup(env.stop)
        os.environ.pop("HF_TOKEN", None)

    def patch(self, obj, name, value) -> None:
        p = mock.patch.object(obj, name, value)
        p.start()
        self.addCleanup(p.stop)

    def helper(self, code: str) -> None:
        (self.dir / "add_model.py").write_text(code, encoding="utf-8")

    def cli(self, *argv) -> dict:
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            cb.main(list(argv))
        return json.loads(out.getvalue())


class AddModelTests(Case):
    def test_the_link_reaches_the_helper_as_one_argument(self) -> None:
        self.helper(ECHO)
        link = "--choice=x y&z"  # never an option, never a shell word
        self.assertEqual(self.cli("model_inspect", "--", link)["argv"], ["inspect", "--", link])
        self.assertEqual(self.cli("model_add", "--choice=Q8_0/m", "--", link)["argv"],
                         ["add", "--choice=Q8_0/m", "--", link])
        self.assertEqual(self.cli("model_remove", "my-model")["argv"], ["remove", "--", "my-model"])
        self.assertEqual(self.cli("model_restore", "my-model")["argv"], ["restore", "--", "my-model"])
        self.assertEqual(self.cli("model_list")["argv"], ["list"])

    def test_the_consoles_hugging_face_token_goes_along(self) -> None:
        self.helper(ECHO)
        (self.dir / "settings.json").write_text(json.dumps({"hfToken": " hf_x "}), encoding="utf-8")
        self.assertEqual(self.cli("model_inspect", "a/b")["hf"], "hf_x")
        os.environ["HF_TOKEN"] = "hf_env"
        self.assertEqual(self.cli("model_inspect", "a/b")["hf"], "hf_env")

    def test_without_the_other_project_or_with_an_old_one(self) -> None:
        self.assertEqual(self.cli("model_inspect", "a/b")["state"], "outdated")
        self.patch(cb, "local_mcp_script_path", lambda: None)
        out = self.cli("model_inspect", "a/b")
        self.assertEqual((out["ok"], out["state"]), (False, "absent"))

    def test_a_script_from_before_the_command(self) -> None:
        self.helper("import argparse\np = argparse.ArgumentParser()\n"
                    "p.add_subparsers(required=True).add_parser('add')\np.parse_args()\n")
        self.assertEqual(self.cli("model_list")["state"], "outdated")

    def test_what_the_helper_refuses_or_breaks_on(self) -> None:
        self.helper("import json,sys\nprint(json.dumps({'ok': False, 'error': 'x', 'suggestions': [1]}))\nsys.exit(1)\n")
        self.assertEqual(self.cli("model_inspect", "a/b"), {"ok": False, "error": "x", "suggestions": [1]})
        self.helper("raise RuntimeError('boom')\n")
        out = self.cli("model_inspect", "a/b")
        self.assertFalse(out["ok"])
        self.assertIn("RuntimeError: boom", out["error"])
        self.helper("import time\ntime.sleep(60)\n")
        self.patch(cb, "ADD_MODEL_TIMEOUT_S", 0.5)
        self.assertIn("等太久", self.cli("model_inspect", "a/b")["error"])


class PushRunnersTests(Case):
    def setUp(self) -> None:
        super().setUp()
        self.runners = self.dir / "colab_kernel_runners.json"
        self.runners.write_text('{"m": {}}', encoding="utf-8")
        self.patch(cb, "resolve_runners_path", lambda: str(self.runners))
        self.uploads = []
        session = types.SimpleNamespace(name="easycolab", endpoint="vm1", token="old", url="old", token_expires_at=None)
        proxy = types.SimpleNamespace(token="new", url="new", expires_at=lambda: None)
        self.sync = ({"easycolab": session}, [types.SimpleNamespace(endpoint="vm1", runtime_proxy_info=proxy)], True)
        self.patch(cb, "_safe_sync_sessions", lambda with_status=False: self.sync)
        self.patch(cb, "state", types.SimpleNamespace(store=types.SimpleNamespace(add=lambda s: None)))
        self.patch(cb, "ContentsClient", lambda s: types.SimpleNamespace(
            upload=lambda src, dst: self.uploads.append((s.token, Path(src).name, dst))))

    def test_the_list_goes_where_the_server_reads_it(self) -> None:
        out = self.cli("push_runners")
        self.assertEqual((out["ok"], out["state"]), (True, "sent"))
        self.assertEqual(out["runners_sha"], hashlib.sha256(self.runners.read_bytes()).hexdigest()[:16])
        self.assertEqual(self.uploads, [("new", "colab_kernel_runners.json", "content/colab_kernel_runners.json")])

    def test_nothing_is_sent_without_an_instance_or_an_answer(self) -> None:
        sessions, assignments, _ = self.sync
        self.sync = (sessions, [], True)
        self.assertEqual(self.cli("push_runners"), {"ok": True, "state": "idle"})
        self.sync = (sessions, [], False)
        self.assertFalse(self.cli("push_runners")["ok"], "an account that cannot be read is not an idle one")
        self.sync = (sessions, assignments, True)
        self.runners.unlink()
        self.assertFalse(self.cli("push_runners")["ok"])
        self.assertEqual(self.uploads, [])

    def test_a_broken_upload_is_said(self) -> None:
        def fail(_s):
            raise OSError("reset")
        self.patch(cb, "ContentsClient", fail)
        self.assertIn("OSError", self.cli("push_runners")["error"])

    def test_a_partial_export_never_replaces_the_vms_list(self) -> None:
        self.runners.write_text('{"m": {}, "next":', encoding="utf-8")
        self.assertFalse(self.cli("push_runners")["ok"])
        self.assertEqual(self.uploads, [])



class GatewayTests(Case):
    """Where Colab's port proxy has the server: asked for the port the server is at, of our machine."""

    def setUp(self) -> None:
        super().setUp()
        self.calls = []

        def request(url, params, headers, schema):
            self.calls.append((url, params))
            return schema.model_validate({"token": "pass", "tokenExpiresInSeconds": 3600, "url": "https://7860-vm2.colab.dev"})
        client = types.SimpleNamespace(colab_domain="https://colab.example", _issue_request=request)
        self.patch(cb, "state", types.SimpleNamespace(client=client))
        self.patch(cb, "_has_valid_token", lambda: self.signed_in)
        self.signed_in = True
        machines = [types.SimpleNamespace(endpoint=e) for e in ("vm1", "vm2")]
        named = {n: types.SimpleNamespace(name=n, endpoint=e) for n, e in (("another", "vm1"), ("easycolab", "vm2"))}
        self.sync = (named, machines, True)
        self.patch(cb, "_safe_sync_sessions", lambda with_status=False: self.sync)

    def test_signed_out_is_said_and_nobody_is_asked(self) -> None:
        self.signed_in = False
        self.assertIn("没有登录", self.cli("gateway")["error"])
        self.assertEqual(self.calls, [])

    def test_the_way_to_our_machine(self) -> None:
        self.assertEqual(self.cli("gateway"), {"ok": True, "url": "https://7860-vm2.colab.dev", "pass": "pass", "expires_in": 3600})
        self.assertEqual(self.calls, [("https://colab.example/tun/m/runtime-proxy-token", {"endpoint": "vm2", "port": "7860"})])

    def test_no_machine_and_no_answer_are_two_things(self) -> None:
        self.sync = ({}, [], True)
        self.assertIn("没有实例", self.cli("gateway")["error"])
        self.sync = ({}, [], False)
        self.assertIn("查不到", self.cli("gateway")["error"])
        self.assertEqual(self.calls, [])


class McpFolderTests(Case):
    def test_stopped_by_the_user_it_stays_stopped(self) -> None:
        self.patch(cb, "_colab_yoga_config_dir", lambda: str(self.dir))
        self.patch(cb, "local_mcp_tunnel_configured", lambda: True)
        self.assertTrue(cb.local_mcp_wanted())
        self.assertTrue(self.cli("mcp_stop")["ok"])
        self.assertFalse(cb.local_mcp_wanted(), "the keeper would start it again within the minute")
        self.up = True
        self.cli("mcp_folder", str(self.dir))
        self.cli("mcp_start")
        self.assertTrue(cb.local_mcp_wanted())

    def setUp(self) -> None:
        super().setUp()
        self.patch(cb.os.path, "expanduser", lambda p: p.replace("~", str(self.dir)))
        self.file = self.dir / ".config" / "colab-cli" / "local-mcp.json"
        self.ran = []
        self.patch(cb, "run_local_mcp", lambda action: self.ran.append(action) or {"ok": True, "running": True, "started": True})
        self.up = False
        self.patch(cb, "local_mcp_healthy", lambda: self.up)

    def test_the_folder_goes_where_the_mcp_reads_it(self) -> None:
        self.assertTrue(self.cli("mcp_folder", str(self.dir))["ok"])
        self.assertEqual(json.loads(self.file.read_text(encoding="utf-8")), {"cwd": str(self.dir)})
        self.assertEqual(self.ran, [])
        self.file.write_text('{"token": "t", "cwd": "old"}', encoding="utf-8")
        self.up = True
        self.assertTrue(self.cli("mcp_folder", str(self.dir))["ok"])
        self.assertEqual(json.loads(self.file.read_text(encoding="utf-8")), {"token": "t", "cwd": str(self.dir)})
        self.assertEqual(self.ran, ["stop", "start", "status"], "it reads its folder as it starts")

    def test_nothing_is_written_that_would_break_it(self) -> None:
        self.assertFalse(self.cli("mcp_folder", str(self.dir / "nowhere"))["ok"])
        self.assertFalse(self.file.exists())
        self.file.parent.mkdir(parents=True)
        self.file.write_text("{broken", encoding="utf-8")
        self.assertFalse(self.cli("mcp_folder", str(self.dir))["ok"])
        self.assertEqual(self.file.read_text(encoding="utf-8"), "{broken")


if __name__ == "__main__":
    unittest.main()
