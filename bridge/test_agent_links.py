"""Adding Colab-yoga to an agent, over stand-ins for the agents' commands: programs that write what the
real ones do, and a home of its own."""
import json
import os
import stat
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import agent_links as al  # noqa: E402

CLAUDE = """
import json, os, sys
path = os.environ["FAKE_HOME"] + "/.claude.json"
doc = json.load(open(path)) if os.path.exists(path) else {}
servers = doc.setdefault("mcpServers", {})
if sys.argv[1:3] == ["mcp", "add"]:
    servers[sys.argv[-2]] = {"type": "http", "url": sys.argv[-1]}
elif sys.argv[1:3] == ["mcp", "remove"]:
    if servers.pop(sys.argv[-1], None) is None: sys.exit("no such server")
json.dump(doc, open(path, "w"))
"""
CODEX = """
import json, sys
print("WARNING: a newer codex is out", file=sys.stderr)
if sys.argv[1:] == ["mcp", "list", "--json"]:
    print(json.dumps([{"name": "colab-yoga", "enabled": False, "transport": {"type": "streamable_http", "url": "http://127.0.0.1:3427/mcp"}}]))
"""
MAGPIE = """
import json, os, sys
d = os.environ["FAKE_HOME"] + "/.config/magpie/"
def edit(name, do):
    doc = json.load(open(d + name)) if os.path.exists(d + name) else {}
    do(doc); json.dump(doc, open(d + name, "w"))
a = sys.argv[1:]
open(d + "ran", "a").write(" ".join(a) + "\\n")
if a[:2] == ["plugin", "add"]: edit("plugins.json", lambda x: x.setdefault("plugins", []).append({"spec": a[2]}))
if a[:2] == ["plugin", "on"]: edit("plugins.json", lambda x: [p.pop("off", None) for p in x["plugins"]])
if a[:2] == ["plugin", "rm"]: edit("plugins.json", lambda x: x.update(plugins=[p for p in x["plugins"] if p["spec"] != a[2]]))
if a[:2] == ["plugin", "login"]: edit("plugin-auth.json", lambda x: x.update({a[2]: {}}))
if a[:2] == ["plugin", "logout"]: edit("plugin-auth.json", lambda x: x.pop(a[2], None))
"""


class AgentLinkTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.home, self.bin = Path(tmp.name, "home"), Path(tmp.name, "bin")
        (self.home / ".config" / "magpie").mkdir(parents=True)
        self.bin.mkdir()
        env = {k: v for k, v in os.environ.items() if k.upper() not in ("PATH", "APPDATA", "CLAUDE_CONFIG_DIR")}
        env.update(PATH=str(self.bin), FAKE_HOME=str(self.home))
        self.app = str(Path(tmp.name, "app"))
        self.place = al.Place(str(self.home), self.app, env)

    def install(self, name, code):
        script = self.bin / f"{name}.py"
        script.write_text(code, encoding="utf-8")
        if sys.platform == "win32":
            (self.bin / f"{name}.cmd").write_text(f'@"{sys.executable}" "{script}" %*\r\n', encoding="utf-8")
        else:
            run = self.bin / name
            run.write_text(f'#!/bin/sh\nexec "{sys.executable}" "{script}" "$@"\n', encoding="utf-8")
            run.chmod(run.stat().st_mode | stat.S_IXUSR)

    def states(self):
        return {l["id"]: l["state"] for l in al.look(self.app, self.place)["links"]}

    def test_only_what_is_installed_is_offered(self):
        self.assertEqual({k: v for k, v in self.states().items() if k == "claude"}, {})
        self.install("claude", CLAUDE)
        self.assertEqual(self.states()["claude"], "not_added")

    def test_claude_code_there_and_back(self):
        self.install("claude", CLAUDE)
        done = al.change(self.app, "claude", True, self.place)
        self.assertEqual((done["ok"], done["link"]["state"]), (True, "added"), done)
        self.assertEqual(json.loads((self.home / ".claude.json").read_text())["mcpServers"]["colab-yoga"]["url"], al.MCP_URL)
        self.assertEqual(al.change(self.app, "claude", False, self.place)["link"]["state"], "not_added")

    def test_an_entry_of_the_users_own_is_left_alone(self):
        self.install("claude", CLAUDE)
        own = {"mcpServers": {"colab-yoga": {"type": "stdio", "command": "mine"}}}
        (self.home / ".claude.json").write_text(json.dumps(own))
        for add in (True, False):
            done = al.change(self.app, "claude", add, self.place)
            self.assertEqual((done["ok"], done["error"]), (False, al.PROBLEMS[al.State.NAME_TAKEN]))
        self.assertEqual(json.loads((self.home / ".claude.json").read_text()), own)
        (self.home / ".claude.json").write_text("not json")
        self.assertEqual(self.states()["claude"], "unreadable")

    def test_codex_says_itself_that_it_is_switched_off(self):
        self.install("codex", CODEX)
        self.assertEqual(self.states()["codex"], "disabled")

    def test_magpie_gets_the_plugin_and_a_sign_in(self):
        self.install("magpie", MAGPIE)
        gone = str(Path(self.app).parent / "old" / "plugins" / al.PLUGIN)
        (self.home / ".config" / "magpie" / "plugins.json").write_text(json.dumps({"plugins": [{"spec": gone}, {"spec": "other"}]}))
        self.assertEqual(self.states()["magpie"], "not_added")
        self.assertEqual(al.change(self.app, "magpie", True, self.place)["link"]["state"], "added")
        folder = os.path.join(self.app, "plugins", al.PLUGIN)
        ran = (self.home / ".config" / "magpie" / "ran").read_text().splitlines()
        self.assertEqual(ran, [f"plugin rm {gone}", f"plugin add {folder}", "plugin login colab-yoga 1", "provider refresh colab-yoga"])
        self.assertEqual(al.change(self.app, "magpie", False, self.place)["link"]["state"], "not_added")
        left = json.loads((self.home / ".config" / "magpie" / "plugins.json").read_text())["plugins"]
        self.assertEqual(left, [{"spec": "other"}])


if __name__ == "__main__":
    unittest.main()
