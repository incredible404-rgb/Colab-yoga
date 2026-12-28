"""The models an install carries: a kit that is the pinned one or none, and a list made from it
only where the user has none of their own."""
from __future__ import annotations

import contextlib
import io
import json
import os
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

sys.path[:0] = [str(Path(__file__).resolve().parent), str(Path(__file__).resolve().parent.parent / "tools")]
import colab_yoga_bridge as cb  # noqa: E402
import model_kit  # noqa: E402

# Stands for colab_kernel.py: writes what the real one does where it does, and tells what it was given.
KERNEL = """import json, os, sys
d = os.path.join(os.environ["LOCALAPPDATA"], "Colab-yoga")
json.dump({"script": os.path.join(os.path.dirname(os.path.abspath(__file__)), "local_mcp.py")},
          open(os.path.join(d, "local_mcp_bridge.json"), "w"))
json.dump({"args": sys.argv[1:], "user": os.environ["COLAB_USER_MODELS"], "secrets": os.environ["COLAB_LLM_SECRETS"]},
          open(os.path.join(d, "colab_kernel_runners.json"), "w"))
"""


class Case(unittest.TestCase):
    def enter(self, context):
        value = context.__enter__()
        self.addCleanup(context.__exit__, None, None, None)
        return value

    def setUp(self) -> None:
        self.dir = Path(self.enter(tempfile.TemporaryDirectory()))


class SharedFilesTests(unittest.TestCase):
    def test_what_the_bridge_shares_is_the_pinned_file(self) -> None:
        lock = json.loads(model_kit.LOCK.read_text(encoding="utf-8"))
        self.assertEqual(set(lock["bridge"]), set(model_kit.BRIDGE_FILES))
        for name, want in lock["bridge"].items():
            data = (model_kit.BRIDGE / Path(name).name).read_bytes()
            self.assertEqual(model_kit._sha(data), want, f"{name} is changed in {model_kit.REPOSITORY}, then pinned here")


class ListTests(Case):
    def setUp(self) -> None:
        super().setUp()
        self.local = self.dir / "local"
        self.install("app", "one")
        env = {k: v for k, v in os.environ.items() if not k.startswith("COLAB_")}
        env.update(LOCALAPPDATA=str(self.local), HOME=str(self.dir / "home"), USERPROFILE=str(self.dir / "home"))
        self.enter(mock.patch.dict(os.environ, env, clear=True))
        self.enter(mock.patch.object(cb, "_install_dir", lambda: str(self.app)))
        self.runners = self.local / "Colab-yoga" / "colab_kernel_runners.json"
        self.enter(mock.patch.object(cb, "resolve_runners_path", lambda: str(self.runners)))
        (self.local / "Colab-yoga").mkdir(parents=True)

    def install(self, folder: str, version: str) -> None:
        """Unpack a version, in a folder of its own, and run that one from here on."""
        self.app = self.dir / folder
        kit = self.app / cb.KIT_SCRIPTS
        kit.mkdir(parents=True)
        (kit / "local_mcp.py").write_text("")
        (kit / "colab_kernel.py").write_text(KERNEL)
        self.version(version)

    def version(self, v: str) -> None:
        (self.app / "models" / "KIT").write_text(v + "\n")

    def init(self) -> str:
        out = cb.cmd_model_init()
        self.assertTrue(out["ok"], out)
        return out["state"]

    def test_the_first_start_makes_the_list_and_the_next_does_not(self) -> None:
        self.assertEqual([self.init(), self.init()], ["made", "current"])
        made = json.loads(self.runners.read_text())
        self.assertEqual(made["args"], ["--runners-only", "--no-sync-magpie"])
        # An update replaces the install; what the user added has to be elsewhere.
        for path in (made["user"], made["secrets"]):
            self.assertEqual(Path(path).parent, self.local / "Colab-yoga" / "models")

    def test_an_update_of_the_kit_makes_it_again(self) -> None:
        self.init()
        self.version("two")
        self.assertEqual([self.init(), self.init()], ["made", "current"])

    def test_a_new_version_beside_the_old_one_uses_its_own_kit(self) -> None:
        self.init()
        self.install("app-2", "two")
        helper = Path(cb.local_mcp_script_path())
        self.assertEqual(helper, self.app / cb.KIT_SCRIPTS / "local_mcp.py", "not the path the old one's export left")
        self.assertEqual(self.init(), "made")
        user = Path(json.loads(self.runners.read_text())["user"])
        self.assertEqual(user, self.local / "Colab-yoga" / "models" / "user_models.json", "both versions share what the user added")

    def test_a_list_cut_short_is_put_aside_and_made_again(self) -> None:
        self.runners.write_text('{"gemma": {"co')
        self.assertEqual(self.init(), "made")
        self.assertIn("args", json.loads(self.runners.read_text()))
        self.assertTrue(self.runners.with_name(self.runners.name + ".broken").exists())

    def test_a_change_never_replaces_a_list_that_is_not_ours(self) -> None:
        (self.app / cb.KIT_SCRIPTS / "add_model.py").write_text("raise SystemExit('ran')")
        self.runners.write_text('{"mine": 1}')
        out = cb.cmd_model("remove", "--", "x")
        self.assertEqual((out["ok"], out["state"]), (False, "foreign"))
        self.assertEqual(self.runners.read_text(), '{"mine": 1}')
        self.runners.unlink()
        self.assertIn("ran", cb.cmd_model("remove", "--", "x")["error"], "without the console's first start, too, ours is made and changed")
        self.assertEqual(self.init(), "current")

    def test_a_list_of_the_users_own_stays(self) -> None:
        self.runners.write_text('{"mine": 1}')
        self.assertEqual(self.init(), "own")
        self.version("two")
        self.assertEqual(self.init(), "own")
        self.runners.unlink()
        clone = self.dir / "home" / ".agents" / cb.LOCAL_MCP_SKILL_SCRIPT
        clone.parent.mkdir(parents=True)
        clone.write_text("")
        self.assertEqual(self.init(), "own", "a clone of theirs makes the list, with models of theirs")
        self.assertFalse(self.runners.exists())

    def test_a_failure_is_said_and_tried_again(self) -> None:
        kernel = self.app / cb.KIT_SCRIPTS / "colab_kernel.py"
        kernel.write_text("raise SystemExit('disk is full')")
        out = cb.cmd_model_init()
        self.assertFalse(out["ok"])
        self.assertIn("disk is full", out["error"])
        kernel.write_text(KERNEL)
        self.assertEqual(self.init(), "made")


class KitTests(Case):
    def setUp(self) -> None:
        super().setUp()
        self.files = {"LICENSE": b"free", "scripts/a.py": b"print()\n"}
        lock = self.dir / "lock.json"
        lock.write_text(json.dumps({"repository": "o/r", "commit": "c" * 40,
                                    "files": {n: model_kit._sha(b) for n, b in self.files.items()}}))
        self.enter(mock.patch.object(model_kit, "LOCK", lock))
        self.asked = []

        def fetch(url, timeout):
            self.asked.append(url)
            return contextlib.closing(io.BytesIO(self.files[url.split("c" * 40 + "/")[1]]))
        self.enter(mock.patch.object(model_kit.urllib.request, "urlopen", fetch))
        self.enter(mock.patch.dict(os.environ))
        os.environ.pop("COLAB_YOGA_MODEL_KIT", None)

    def ensure(self) -> bool:
        with contextlib.redirect_stdout(io.StringIO()):
            return model_kit.ensure(self.dir / "models", self.dir / "cache")

    def test_only_the_pinned_files_are_taken(self) -> None:
        good, self.files["scripts/a.py"] = self.files["scripts/a.py"], b"other"
        with self.assertRaises(RuntimeError):
            self.ensure()
        self.files["scripts/a.py"] = good
        self.assertTrue(self.ensure())
        self.assertEqual((self.dir / "models" / "scripts" / "a.py").read_bytes(), good)

    def test_what_is_there_is_not_fetched_again_and_what_was_changed_is_mended(self) -> None:
        self.ensure()
        self.assertFalse(self.ensure())
        (self.dir / "models" / "scripts" / "a.py").write_bytes(b"edited")
        self.assertTrue(self.ensure())
        self.assertEqual(len(self.asked), 2, "the second time comes from the cache")
        self.assertEqual((self.dir / "models" / "scripts" / "a.py").read_bytes(), b"print()\n")


class LockTests(unittest.TestCase):
    def test_the_lock_names_every_file(self) -> None:
        lock = json.loads(model_kit.LOCK.read_text(encoding="utf-8"))
        self.assertEqual(set(lock["files"]), set(model_kit.FILES))


if __name__ == "__main__":
    unittest.main()
