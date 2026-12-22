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


if __name__ == "__main__":
    unittest.main()
