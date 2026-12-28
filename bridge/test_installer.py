"""Offline unit tests for tools/install.py and tools/package.py."""
import contextlib
import io
import json
import os
import shutil
import sys
import tempfile
import unittest
import zipfile
from pathlib import Path
from unittest import mock

REPO = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(REPO / "tools"))
import install  # noqa: E402
import package  # noqa: E402


class InstallerFastPathTests(unittest.TestCase):
    def test_an_unfinished_handoff_never_forces_a_console_to_close(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            paths = install.InstallPaths(root=tmp)
            paths.is_sandbox = False
            with mock.patch.object(install, "get_gui_pids", return_value=[os.getpid()]), \
                    mock.patch.object(install.subprocess, "run") as run, mock.patch.object(install.os, "kill") as kill:
                with self.assertRaisesRegex(SystemExit, "handoff"):
                    install.close_consoles(paths, False, False)
                run.assert_not_called()
                kill.assert_not_called()

    def test_backend_update_leaves_a_running_worker_alone(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            paths = install.InstallPaths(root=tmp)
            paths.target_config.mkdir(parents=True)
            for task in ("grab", "wake", "keeper"):
                with self.subTest(task=task):
                    marker = paths.target_config / (task + ".json")
                    marker.write_text(json.dumps({"pid": os.getpid(), "id": "ours"}))
                    with self.assertRaisesRegex(SystemExit, task):
                        install.require_idle_backend(paths)
                    self.assertFalse((paths.target_config / "grab.stop").exists())
                    marker.write_text(json.dumps({"pid": os.getpid(), "ended": 1}))
                    install.require_idle_backend(paths)

    def test_bridge_needs_update_only_when_bridge_files_differ(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            paths = install.InstallPaths(root=tmp)
            self.assertTrue(install.scripts_changed(paths, "bridge"))

            dst_bridge = paths.target_install / "bridge"
            dst_bridge.mkdir(parents=True, exist_ok=True)
            for py in (paths.repo / "bridge").glob("*.py"):
                if not py.name.startswith("test_"):
                    shutil.copy2(py, dst_bridge / py.name)
            self.assertFalse(install.scripts_changed(paths, "bridge"))

            (dst_bridge / "colab_yoga_bridge.py").write_text("# changed\n", encoding="utf-8")
            self.assertTrue(install.scripts_changed(paths, "bridge"))

    def test_shortcut_matches_even_and_odd_utf16le_offsets(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            exe = root / "Programs" / "Colab-yoga" / "Colab-yoga.exe"
            lnk = root / "Colab-yoga.lnk"
            self.assertFalse(install.shortcut_matches(lnk, exe, exe.parent))

            payload = str(exe).encode("utf-16-le") + b"\x00\x00" + str(exe.parent).encode("utf-16-le")
            lnk.write_bytes(b"\x4c\x00" + payload)  # even offset
            self.assertTrue(install.shortcut_matches(lnk, exe, exe.parent))

            lnk.write_bytes(b"\x4c" + payload)  # odd byte offset
            self.assertTrue(install.shortcut_matches(lnk, exe, exe.parent))

            other = root / "Other" / "Colab-yoga.exe"
            self.assertFalse(install.shortcut_matches(lnk, other, other.parent))

    def test_console_only_layout_replaces_only_binary(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            paths = install.InstallPaths(root=tmp)
            fake_exe = Path(tmp) / "built.exe"
            fake_exe.write_bytes(b"new-binary")
            if sys.platform == "darwin":
                fake_app = Path(tmp) / "Colab-yoga.app"
                (fake_app / "Contents").mkdir(parents=True)
                (fake_app / "Contents" / "bin").write_bytes(b"new-binary")
                built = fake_app
            else:
                built = fake_exe

            install.layout_install_dir(paths, built, dry_run=False, console_only=True)
            self.assertTrue(install.app_binary_exists(paths.target_exe))
            self.assertFalse((paths.target_install / "bridge").exists())

    def test_console_only_cli_fails_fast_when_not_installed(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            rc = install.main(["--root", tmp, "--console-only"])
            self.assertEqual(rc, 1)


class ServerDevVenvStampTests(unittest.TestCase):
    def _make_sandbox(self, tmp: str) -> tuple[install.InstallPaths, Path, Path, Path]:
        root = Path(tmp)
        paths = install.InstallPaths(root=str(root / "sandbox"))
        fake_repo = root / "repo"
        (fake_repo / "server").mkdir(parents=True)
        reqs = fake_repo / "server" / "requirements-dev.txt"
        reqs.write_text("fastapi\nhttpx\n", encoding="utf-8")
        paths.repo = fake_repo
        vpy = install._dev_venv_python(paths)
        stamp = install._dev_venv_stamp(paths)
        return paths, reqs, vpy, stamp

    def test_warm_hit_uses_stamp_without_spawning_subprocess(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            paths, reqs, vpy, stamp = self._make_sandbox(tmp)
            vpy.parent.mkdir(parents=True, exist_ok=True)
            vpy.write_bytes(b"py")
            stamp.write_text(install.sha256_of(reqs) + "\n", encoding="ascii")

            with mock.patch.object(install.subprocess, "run", side_effect=AssertionError("unexpected subprocess")):
                self.assertTrue(install.server_dev_venv_ready(paths))
                got, out = install._ensure_server_test_python(paths, capture=True)
            self.assertEqual(got, str(vpy))
            self.assertEqual(out, "")

    def test_reqs_change_reinstalls_and_updates_stamp(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            paths, reqs, vpy, stamp = self._make_sandbox(tmp)
            vpy.parent.mkdir(parents=True, exist_ok=True)
            vpy.write_bytes(b"py")
            stamp.write_text("0" * 64 + "\n", encoding="ascii")

            calls: list[list[str]] = []

            def fake_run(cmd, **_kw):
                calls.append(list(cmd))
                return mock.Mock(returncode=0, stdout="", stderr="")

            with mock.patch.object(install.subprocess, "run", side_effect=fake_run):
                got, _ = install._ensure_server_test_python(paths, capture=True)
            self.assertEqual(got, str(vpy))
            self.assertEqual(len(calls), 1)
            self.assertIn("pip", calls[0])
            self.assertEqual(stamp.read_text(encoding="ascii").strip(), install.sha256_of(reqs))

    def test_legacy_venv_probes_once_and_stamps_without_reinstalling(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            paths, reqs, vpy, stamp = self._make_sandbox(tmp)
            vpy.parent.mkdir(parents=True, exist_ok=True)
            vpy.write_bytes(b"py")

            calls: list[list[str]] = []

            def fake_run(cmd, **_kw):
                calls.append(list(cmd))
                return mock.Mock(returncode=0, stdout="", stderr="")

            with mock.patch.object(install.subprocess, "run", side_effect=fake_run):
                got, _ = install._ensure_server_test_python(paths, capture=True)
            self.assertEqual(got, str(vpy))
            self.assertEqual(len(calls), 1)
            self.assertIn("import fastapi, httpx", calls[0])
            self.assertEqual(stamp.read_text(encoding="ascii").strip(), install.sha256_of(reqs))

    def test_fresh_venv_skips_probe_and_installs_directly(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            paths, reqs, vpy, stamp = self._make_sandbox(tmp)
            calls: list[list[str]] = []

            def fake_run(cmd, **_kw):
                calls.append(list(cmd))
                if "-m" in cmd and "venv" in cmd:
                    vpy.parent.mkdir(parents=True, exist_ok=True)
                    vpy.write_bytes(b"py")
                return mock.Mock(returncode=0, stdout="", stderr="")

            with mock.patch.object(install, "find_dev_python", return_value=[sys.executable]), \
                    mock.patch.object(install.subprocess, "run", side_effect=fake_run):
                got, _ = install._ensure_server_test_python(paths, capture=True)
            self.assertEqual(got, str(vpy))
            self.assertEqual(len(calls), 2)
            self.assertIn("venv", calls[0])
            self.assertIn("pip", calls[1])
            self.assertEqual(stamp.read_text(encoding="ascii").strip(), install.sha256_of(reqs))


class CheckPipelineAndSmokeTests(unittest.TestCase):
    def _mini_repo(self, root: Path) -> install.InstallPaths:
        repo = root / "repo"
        (repo / "bridge").mkdir(parents=True)
        (repo / "server").mkdir(parents=True)
        (repo / "tools").mkdir(parents=True)
        (repo / "bridge" / "test_pass.py").write_text("print('PASS_OK')\n", encoding="utf-8")
        (repo / "server" / "requirements-dev.txt").write_text("fastapi\n", encoding="utf-8")
        (repo / "server" / "test_server.py").write_text("print('SRV_OK')\n", encoding="utf-8")
        paths = install.InstallPaths(root=str(root / "sandbox"))
        paths.repo = repo
        paths.console_src = repo / "console"  # absent by default
        return paths

    def test_failing_bridge_test_fails_overall_and_prints_full_output(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            paths = self._mini_repo(Path(tmp))
            (paths.repo / "bridge" / "test_boom.py").write_text(
                "import sys\nprint('BRIDGE_FAIL_SENTINEL_XYZ')\nsys.exit(1)\n", encoding="utf-8"
            )
            buf = io.StringIO()
            with mock.patch.object(install, "_ensure_server_test_python", return_value=(sys.executable, "")), \
                    mock.patch.object(install, "check_bridge_runtime", return_value=(True, 0.01, "ok")), \
                    contextlib.redirect_stdout(buf):
                ok = install.run_all_checks(paths, prepare=False)
            self.assertFalse(ok)
            self.assertIn("bridge/test_boom.py FAILED", buf.getvalue())
            self.assertIn("BRIDGE_FAIL_SENTINEL_XYZ", buf.getvalue())

    def test_failing_bridge_smoke_or_go_vet_fails_overall_with_output(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            paths = self._mini_repo(Path(tmp))
            paths.console_src.mkdir()

            def fake_go(_cdir, _go, args, label, capture=True):
                if args[0] == "vet":
                    return False, 0.02, "GO_VET_BROKEN_SENTINEL\n"
                return True, 0.02, "console: go test OK\n"

            buf = io.StringIO()
            with mock.patch.object(install, "find_go", return_value="go"), \
                    mock.patch.object(install, "_run_go_cmd", side_effect=fake_go), \
                    mock.patch.object(install, "_ensure_server_test_python", return_value=(sys.executable, "")), \
                    mock.patch.object(install, "check_bridge_runtime", return_value=(False, 0.01, "SMOKE_MISSING_PKG\n")), \
                    contextlib.redirect_stdout(buf):
                ok = install.run_all_checks(paths, prepare=False)
            self.assertFalse(ok)
            out = buf.getvalue()
            self.assertIn("console (go vet) FAILED", out)
            self.assertIn("GO_VET_BROKEN_SENTINEL", out)
            self.assertIn("bridge runtime smoke FAILED", out)
            self.assertIn("SMOKE_MISSING_PKG", out)

    def test_bridge_smoke_fails_when_bundled_python_is_missing(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            ok, _, out = install.check_bridge_runtime(Path(tmp), bridge_dir=REPO / "bridge")
            self.assertFalse(ok)
            self.assertIn("bundled Python missing", out)


class PackageZipPruningTests(unittest.TestCase):
    def test_zip_tree_prunes_only_site_packages_tests_and_stubs(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            staged = root / "staged"
            files = {
                "site-packages/pkg/mod.py": b"x = 1\n",
                "site-packages/pkg/mod.pyi": b"x: int\n",
                "site-packages/pkg/py.typed": b"",
                "site-packages/pkg/tests/test_a.py": b"assert True\n",
                "site-packages/tornado/test/runtests.py": b"assert True\n",
                "site-packages/pkg/__pycache__/mod.cpython-312.pyc": b"pyc",
                "site-packages/pkg-1.0.dist-info/METADATA": b"Name: pkg\n",
                "site-packages/pkg-1.0.dist-info/entry_points.txt": b"[keyring.backends]\n",
                "site-packages/pkg-1.0.dist-info/RECORD": b"",
                "runtime/test/keep.py": b"# runtime untouched\n",
                "runtime/keep.pyi": b"# runtime untouched\n",
                "runtime/py.typed": b"",
                "bridge/colab_yoga_bridge.py": b"# bridge\n",
            }
            for rel, data in files.items():
                p = staged / rel
                p.parent.mkdir(parents=True, exist_ok=True)
                p.write_bytes(data)

            zpath = root / "out.zip"
            names = package.zip_tree(staged, zpath)
            with zipfile.ZipFile(zpath) as zf:
                archived = set(zf.namelist())
            self.assertEqual(set(names), archived)

            kept = {
                f"{package.ROOT_NAME}/site-packages/pkg/mod.py",
                f"{package.ROOT_NAME}/site-packages/pkg-1.0.dist-info/METADATA",
                f"{package.ROOT_NAME}/site-packages/pkg-1.0.dist-info/entry_points.txt",
                f"{package.ROOT_NAME}/site-packages/pkg-1.0.dist-info/RECORD",
                f"{package.ROOT_NAME}/runtime/test/keep.py",
                f"{package.ROOT_NAME}/runtime/keep.pyi",
                f"{package.ROOT_NAME}/runtime/py.typed",
                f"{package.ROOT_NAME}/bridge/colab_yoga_bridge.py",
            }
            self.assertEqual(archived, kept)
            # Staged install directory on disk is left untouched.
            self.assertTrue((staged / "site-packages/pkg/tests/test_a.py").is_file())
            self.assertTrue((staged / "site-packages/pkg/mod.pyi").is_file())


if __name__ == "__main__":
    unittest.main()
