#!/usr/bin/env python3
"""What each command loads, and that colab-cli works without what it was spared. Offline: every case
is a process of its own, as the commands are, with an empty home and no keyring."""
from __future__ import annotations

import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

BRIDGE = Path(__file__).resolve().parent


class LazyImportTests(unittest.TestCase):
    def run_code(self, code: str) -> str:
        home = tempfile.TemporaryDirectory()
        self.addCleanup(home.cleanup)
        Path(home.name, ".config", "colab-cli").mkdir(parents=True)  # as auth_url leaves it
        env = {**os.environ, "PYTHON_KEYRING_BACKEND": "keyring.backends.null.Keyring",
               **dict.fromkeys(("USERPROFILE", "HOME", "LOCALAPPDATA", "APPDATA"), home.name)}
        code = f"import sys; sys.path[:0] = {[str(BRIDGE)] + [p for p in sys.path if p]!r}\nimport colab_yoga_bridge as cb\n{code}"
        done = subprocess.run([sys.executable, "-X", "utf8", "-c", code], capture_output=True, text=True,
                              encoding="utf-8", env=env, timeout=60)
        self.assertEqual(done.returncode, 0, done.stderr[-1500:])
        return done.stdout.strip().splitlines()[-1]

    def test_commands_that_ask_no_account_load_no_third_party_code(self) -> None:
        for argv in (["keeper_guard"], ["keeper_start"], ["keep", "hold"], ["model_list"], ["mcp_start"]):
            with self.subTest(argv=argv):
                self.assertEqual("[]", self.run_code(
                    f"cb.spawn_keeper = lambda: True\ncb.main({argv!r})\n"
                    "print(sorted({'requests', 'google', 'keyring', 'colab_cli', 'pydantic', 'typer', 'inspect'} & set(sys.modules)))"))

    def test_an_account_command_loads_nothing_for_signing_in_or_for_a_terminal(self) -> None:
        self.assertEqual("[]", self.run_code(
            "cb.state.store\ncb.main(['auth_status'])\nimport lazy_import\n"
            "print(sorted({*lazy_import.SPARED, 'rich', 'cryptography', 'jupyter_kernel_client'} & set(sys.modules)))"))

    def test_what_was_spared_is_the_real_thing_when_colab_cli_uses_it(self) -> None:
        self.assertEqual("ok", self.run_code(
            "cb.state.store\nfrom colab_cli import auth, common, utils\nimport typer, rich.markdown\n"
            "try:\n    raise common.typer.Exit(3)\nexcept typer.Exit as e:\n    assert e.exit_code == 3\n"
            "assert type(utils.render_display_data({'text/markdown': 'x'})) is rich.markdown.Markdown\n"
            "assert 'accounts.google' in str(auth.InstalledAppFlow.from_client_config(cb._load_client_config(), ['openid']).authorization_url())\n"
            "print('ok')"))

    def test_an_error_is_told_apart_before_and_after_its_module_is_loaded(self) -> None:
        self.assertEqual("ok", self.run_code(
            "assert cb._grab_refusal(ValueError()) is None and 'colab_cli.client' not in sys.modules\n"
            "import types\nfrom colab_cli.client import ColabRequestError, TooManyAssignmentsError\n"
            "err = ColabRequestError('no', None, types.SimpleNamespace(status_code=503))\n"
            "assert cb._grab_refusal(err)[1] is None and cb._grab_refusal(TooManyAssignmentsError())\nprint('ok')"))


if __name__ == "__main__":
    unittest.main()
