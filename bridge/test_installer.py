"""Offline unit tests for tools/install.py fast-path helpers (nsh console layout)."""
import shutil
import sys
import tempfile
import unittest
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(REPO / "tools"))
import install  # noqa: E402


class InstallerFastPathTests(unittest.TestCase):
    def test_bridge_needs_update_only_when_bridge_files_differ(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            paths = install.InstallPaths(root=tmp)
            self.assertTrue(install.bridge_needs_update(paths))

            dst_bridge = paths.target_install / "bridge"
            dst_bridge.mkdir(parents=True, exist_ok=True)
            for py in (paths.repo / "bridge").glob("*.py"):
                if not py.name.startswith("test_"):
                    shutil.copy2(py, dst_bridge / py.name)
            self.assertFalse(install.bridge_needs_update(paths))

            (dst_bridge / "colab_yoga_bridge.py").write_text("# changed\n", encoding="utf-8")
            self.assertTrue(install.bridge_needs_update(paths))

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

    def test_console_only_layout_replaces_only_console(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            paths = install.InstallPaths(root=tmp)
            if sys.platform == "darwin":
                built = Path(tmp) / "Colab-yoga.app"
                (built / "Contents").mkdir(parents=True)
                (built / "Contents" / "bin").write_bytes(b"new-binary")
            else:
                built = Path(tmp) / "Colab-yoga"
                (built / "nsh").mkdir(parents=True)
                (built / "Colab-yoga.exe").write_bytes(b"new-binary")
                (built / "nsh" / "bundle.nshc").write_bytes(b"bytecode")

            install.layout_install_dir(paths, built, dry_run=False, console_only=True)
            self.assertTrue(install.app_binary_exists(paths.target_exe))
            if sys.platform != "darwin":
                self.assertTrue((paths.target_install / "nsh" / "bundle.nshc").is_file())
            self.assertFalse((paths.target_install / "bridge").exists())

    def test_console_only_cli_fails_fast_when_not_installed(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            rc = install.main(["--root", tmp, "--console-only"])
            self.assertEqual(rc, 1)


if __name__ == "__main__":
    unittest.main()
