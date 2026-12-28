"""Setting up the agents on this PC: Magpie gets the model, by its provider plugin, and Claude Code and
Codex get the machine, by the console's MCP server. Each is done by the agent's own command, never by
writing in its files, and only where that agent is installed. The console asks by way of the bridge.
"""
from __future__ import annotations

import json
import os
import shutil
import subprocess
import sys
from dataclasses import dataclass
from enum import Enum

import local_address

NAME = "colab-yoga"  # what agents know Colab-yoga by
PLUGIN = "magpie-colab-yoga"
MCP_URL = f"http://127.0.0.1:{local_address.PORT}/mcp"
COMMAND_S = 40


class State(str, Enum):
    ADDED = "added"
    NOT_ADDED = "not_added"
    NAME_TAKEN = "name_taken"  # the name alone is no permission to replace or remove the user's own entry
    UNREADABLE = "unreadable"
    DISABLED = "disabled"


PROBLEMS = {
    State.NAME_TAKEN: "已有同名配置，地址或类型不同。请在该软件里核对，Colab-yoga 不会覆盖或移除它。",
    State.UNREADABLE: "读不到配置，无法确认同名项。请检查该软件的配置后重新打开接入。",
    State.DISABLED: "已在该软件里停用，请在那里重新启用。",
}


@dataclass(frozen=True)
class Place:
    """This PC as the agents see it."""
    home: str
    app_dir: str
    env: dict

    @staticmethod
    def here(app_dir: str) -> "Place":
        env = dict(os.environ)
        if sys.platform == "win32":  # the console hands the bridge a short list of variables, without PATH
            import win_detached
            env = win_detached.merged_environment({})
        return Place(os.path.expanduser("~"), app_dir, env)

    def var(self, name: str) -> str:
        return next((v for k, v in self.env.items() if k.upper() == name), "")

    def find(self, name: str) -> str:
        """A command as a terminal would find it, then where these install themselves to: an app
        started from the Dock or the Start menu may not have a terminal's PATH."""
        windows = sys.platform == "win32"
        dirs = [os.path.join(self.home, *p) for p in ((".local", "bin"), (".bun", "bin"), (".npm-global", "bin"))]
        dirs += [os.path.join(self.var("APPDATA"), "npm")] if windows else ["/opt/homebrew/bin", "/usr/local/bin"]
        for folder in [*self.var("PATH").split(os.pathsep), *dirs]:
            for ext in ((".exe", ".cmd") if windows else ("",)):
                path = os.path.join(folder, name + ext)
                if folder and os.path.isabs(path) and shutil.which(path):
                    return path
        return ""

    def run(self, exe: str, *args: str, timeout: float = COMMAND_S) -> subprocess.CompletedProcess:
        return subprocess.run([exe, *args], cwd=self.home, env=self.env, stdin=subprocess.DEVNULL,  # some keep settings per folder
                              stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=timeout,
                              creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0))


def _read(path: str) -> dict:
    """{} for an agent that has made no config yet; ValueError for one that cannot be read."""
    try:
        with open(path, "r", encoding="utf-8-sig") as f:
            found = json.load(f)
    except FileNotFoundError:
        return {}
    if not isinstance(found, dict):
        raise ValueError(f"not an object: {path}")
    return found


class Magpie:
    agent, command = "Magpie", "magpie"

    @staticmethod
    def _config(place: Place, name: str) -> str:
        return os.path.join(place.home, ".config", "magpie", name)

    def _spec(self, place: Place) -> tuple[str, bool]:
        """The plugin's entry in plugins.json, and whether it is on. "" without one."""
        for p in _read(self._config(place, "plugins.json")).get("plugins") or []:
            spec = str(p.get("spec") or "")
            if spec.replace("\\", "/").rstrip("/").split("/")[-1] == PLUGIN:
                return spec, not p.get("off")
        return "", False

    def _signed_in(self, place: Place) -> bool:
        return any(k == NAME or k.startswith(NAME + "#") for k in _read(self._config(place, "plugin-auth.json")))

    def state(self, place: Place, exe: str) -> State:
        spec, on = self._spec(place)
        # Off or not signed in is not there yet: adding turns it on and signs in.
        return State.ADDED if spec and on and self._signed_in(place) else State.NOT_ADDED

    def add(self, place: Place) -> list[list[str]]:
        folder = os.path.join(place.app_dir, "plugins", PLUGIN)
        spec, _ = self._spec(place)
        steps = []
        if spec and not local_address._same_path(spec, folder) and os.path.isabs(spec) and not os.path.exists(spec):
            steps.append(["plugin", "rm", spec])  # of an install that is gone
            spec = ""
        steps.append(["plugin", "on", spec] if spec else ["plugin", "add", folder])
        if not self._signed_in(place):
            steps.append(["plugin", "login", NAME, "1"])
        return [*steps, ["provider", "refresh", NAME]]

    def remove(self, place: Place) -> list[list[str]]:
        spec, _ = self._spec(place)
        return [["plugin", "logout", NAME], ["plugin", "rm", spec or os.path.join(place.app_dir, "plugins", PLUGIN)]]


class ClaudeCode:
    agent, command = "Claude Code", "claude"

    def state(self, place: Place, exe: str) -> State:
        servers = _read(os.path.join(place.var("CLAUDE_CONFIG_DIR") or place.home, ".claude.json")).get("mcpServers") or {}
        entry = servers.get(NAME)
        if entry is None:
            return State.NOT_ADDED
        return State.ADDED if entry.get("type") == "http" and entry.get("url") == MCP_URL else State.NAME_TAKEN

    def add(self, place: Place) -> list[list[str]]:
        return [["mcp", "add", "--scope", "user", "--transport", "http", NAME, MCP_URL]]

    def remove(self, place: Place) -> list[list[str]]:
        return [["mcp", "remove", "--scope", "user", NAME]]


class Codex:
    agent, command = "Codex", "codex"

    def state(self, place: Place, exe: str) -> State:
        # Codex resolves quoted TOML keys, profiles and CODEX_HOME itself.
        listed = json.loads(place.run(exe, "mcp", "list", "--json", timeout=10).stdout)
        if not isinstance(listed, list):
            raise ValueError("not a list")
        entry = next((e for e in listed if e.get("name") == NAME), None)
        if entry is None:
            return State.NOT_ADDED
        transport = entry.get("transport") or {}
        if transport.get("type") != "streamable_http" or transport.get("url") != MCP_URL:
            return State.NAME_TAKEN
        return State.ADDED if entry.get("enabled") else State.DISABLED

    def add(self, place: Place) -> list[list[str]]:
        return [["mcp", "add", NAME, "--url", MCP_URL]]

    def remove(self, place: Place) -> list[list[str]]:
        return [["mcp", "remove", NAME]]


LINKS = {"magpie": Magpie(), "claude": ClaudeCode(), "codex": Codex()}


def _state(link, place: Place, exe: str) -> State:
    try:
        return link.state(place, exe)
    except (OSError, ValueError, AttributeError, TypeError, subprocess.SubprocessError):
        return State.UNREADABLE


def _entry(id_: str, link, place: Place, exe: str) -> dict:
    state = _state(link, place, exe)
    steps = [] if state is State.UNREADABLE else link.remove(place) if state is State.ADDED else link.add(place)
    return {"id": id_, "agent": link.agent, "state": state.value, "problem": PROBLEMS.get(state, ""),
            "runs": " && ".join(" ".join([link.command, *s]) for s in steps)}


def look(app_dir: str, place: Place | None = None) -> dict:
    """The agents installed here, and what each has of us."""
    from concurrent.futures import ThreadPoolExecutor
    place = place or Place.here(app_dir)
    found = [(id_, link, exe) for id_, link in LINKS.items() if (exe := place.find(link.command))]
    with ThreadPoolExecutor(max_workers=len(LINKS)) as pool:
        return {"ok": True, "links": list(pool.map(lambda f: _entry(f[0], f[1], place, f[2]), found))}


def change(app_dir: str, id_: str, add: bool, place: Place | None = None) -> dict:
    """Adds the link to its agent or takes it away. Another window may already have done it."""
    place, link = place or Place.here(app_dir), LINKS[id_]
    exe = place.find(link.command)
    if not exe:
        return {"ok": False, "error": f"找不到 {link.command} 命令，请重新打开接入。"}
    before = _state(link, place, exe)
    if before in PROBLEMS:
        return {"ok": False, "error": PROBLEMS[before], "link": _entry(id_, link, place, exe)}
    said = ""
    if (before is State.ADDED) != add:
        for step in link.add(place) if add else link.remove(place):
            try:
                done = place.run(exe, *step)
            except (OSError, subprocess.SubprocessError) as e:
                said = said or f"命令没有运行完（{type(e).__name__}）。"
                continue
            if done.returncode != 0:
                lines = (done.stdout + b"\n" + done.stderr).decode("utf-8", "replace").strip().splitlines()
                said = said or (lines[-1].strip()[:160] if lines else f"命令以 {done.returncode} 结束。")
    after = _entry(id_, link, place, exe)
    if (after["state"] == State.ADDED.value) != add:
        return {"ok": False, "error": after["problem"] or said or "命令结束后没有读到预期配置。", "link": after}
    return {"ok": True, "link": after}


def refresh_magpie(app_dir: str) -> dict:
    """Has Magpie read the plugin's models again, after another one was loaded."""
    place = Place.here(app_dir)
    exe = place.find(Magpie.command)
    if not exe or _state(LINKS["magpie"], place, exe) is not State.ADDED:
        return {"ok": True, "refreshed": False}
    return {"ok": place.run(exe, "provider", "refresh", NAME).returncode == 0, "refreshed": True}
