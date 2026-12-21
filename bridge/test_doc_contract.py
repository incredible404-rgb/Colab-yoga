"""Executable doc-contract checks for Colab-yoga.

Enforces the prose invariants from docs/architecture.md and docs/integration.md:
- skills/colab-yoga/references/api.md stays in sync with server/colab_yoga_server.py
  routes and the fields console/src/core/status.ts reads.
- All relative Markdown links in tracked docs resolve to existing files.
"""
from __future__ import annotations

import re
import subprocess
import unittest
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent
MD_LINK_RE = re.compile(r"\[[^\]]*\]\(([^)]+)\)")


class DocContractTests(unittest.TestCase):
    def test_api_doc_matches_server_routes(self) -> None:
        server = (REPO / "server" / "colab_yoga_server.py").read_text(encoding="utf-8")
        api_doc = (REPO / "skills" / "colab-yoga" / "references" / "api.md").read_text(encoding="utf-8")
        server_routes = set(re.findall(r"""['"](/api/[a-zA-Z0-9_/-]+|/health)['"]""", server))
        doc_routes = set(re.findall(r"(/api/[a-zA-Z0-9_/-]+|/health)", api_doc))
        self.assertEqual(
            server_routes,
            doc_routes,
            f"api.md routes drift vs colab_yoga_server.py: missing={sorted(server_routes - doc_routes)}, extra={sorted(doc_routes - server_routes)}",
        )

    def test_api_doc_covers_console_status_fields(self) -> None:
        status_ts = (REPO / "console" / "src" / "core" / "status.ts").read_text(encoding="utf-8")
        api_doc = (REPO / "skills" / "colab-yoga" / "references" / "api.md").read_text(encoding="utf-8")
        m = re.search(r"interface StatusFields \{(.*?)\n\}", status_ts, re.S)
        self.assertIsNotNone(m, "interface StatusFields not found in console/src/core/status.ts")
        fields = re.findall(r"^  ([a-z0-9_]+):", m.group(1), re.M)
        self.assertTrue(fields, "no fields parsed from StatusFields")
        missing = [f for f in fields if f"`{f}`" not in api_doc and f'"{f}"' not in api_doc]
        self.assertEqual(missing, [], f"Status fields missing from api.md: {missing}")

    def test_relative_markdown_links_resolve(self) -> None:
        listed = subprocess.run(["git", "ls-files", "-z"], cwd=REPO, capture_output=True)
        if listed.returncode != 0:
            self.skipTest("not a git checkout")
        broken = []
        for rel in listed.stdout.decode("utf-8").split("\0"):
            if not rel or not rel.endswith(".md"):
                continue
            path = REPO / rel
            if not path.is_file():
                continue
            text = re.sub(r"```.*?```", "", path.read_text(encoding="utf-8"), flags=re.S)
            for m in MD_LINK_RE.finditer(text):
                raw = m.group(1).strip()
                if not raw or raw.startswith(("http://", "https://", "mailto:", "#")):
                    continue
                target = raw.split("#")[0].split(" ")[0].strip()
                if not target or any(ch in target for ch in "<>{}*") or target.startswith("/"):
                    continue
                if not (path.parent / target).resolve().exists():
                    broken.append(f"{rel} -> {raw}")
        self.assertEqual(broken, [], f"broken relative Markdown links: {broken}")


if __name__ == "__main__":
    unittest.main()
