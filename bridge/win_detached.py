"""Start a Windows process that outlives the job this one runs in.

The console's runtime puts every process it starts in a job of its own that ends with the
process's exit (JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE, no breakaway), and so do several terminals
and agent tools. A plain Popen from in there, detached or not, dies with the job: the keeper
would stop the moment `wake` returned, and a billing GPU would be left with nobody to keep it
alive or to release it when idle.

A process created with PROC_THREAD_ATTRIBUTE_PARENT_PROCESS takes its job from the parent it is
given instead of from its creator, so naming the nearest ancestor outside the job (the console)
puts it where that ancestor is. A shell whose own parent has exited leaves no such ancestor; the
desktop's shell process stands in for it.
"""
from __future__ import annotations

import ctypes
import os
import subprocess
from ctypes import wintypes

DETACHED = 0x00000008 | 0x00000200 | 0x08000000  # DETACHED_PROCESS | NEW_PROCESS_GROUP | NO_WINDOW
CREATE_BREAKAWAY_FROM_JOB = 0x01000000
CREATE_UNICODE_ENVIRONMENT = 0x00000400
EXTENDED_STARTUPINFO_PRESENT = 0x00080000
PROC_THREAD_ATTRIBUTE_PARENT_PROCESS = 0x00020000
PROCESS_CREATE_PROCESS = 0x0080
TOKEN_QUERY_DUPLICATE = 0x0008 | 0x0002
JOB_LIMIT_BREAKAWAY_OK = 0x00000800 | 0x00001000  # BREAKAWAY_OK | SILENT_BREAKAWAY_OK
JOB_BASIC_LIMITS, JOB_PROCESS_IDS = 2, 3
TH32CS_SNAPPROCESS = 0x00000002
INVALID_HANDLE = ctypes.c_void_p(-1).value


class _BasicLimits(ctypes.Structure):
    _fields_ = [
        ("PerProcessUserTimeLimit", ctypes.c_int64), ("PerJobUserTimeLimit", ctypes.c_int64),
        ("LimitFlags", wintypes.DWORD), ("MinimumWorkingSetSize", ctypes.c_size_t),
        ("MaximumWorkingSetSize", ctypes.c_size_t), ("ActiveProcessLimit", wintypes.DWORD),
        ("Affinity", ctypes.c_size_t), ("PriorityClass", wintypes.DWORD), ("SchedulingClass", wintypes.DWORD),
    ]


class _ProcessIds(ctypes.Structure):
    _fields_ = [("Assigned", wintypes.DWORD), ("Listed", wintypes.DWORD), ("Ids", ctypes.c_size_t * 1024)]


class _ProcessEntry(ctypes.Structure):
    _fields_ = [
        ("dwSize", wintypes.DWORD), ("cntUsage", wintypes.DWORD), ("th32ProcessID", wintypes.DWORD),
        ("th32DefaultHeapID", ctypes.c_size_t), ("th32ModuleID", wintypes.DWORD), ("cntThreads", wintypes.DWORD),
        ("th32ParentProcessID", wintypes.DWORD), ("pcPriClassBase", wintypes.LONG), ("dwFlags", wintypes.DWORD),
        ("szExeFile", wintypes.WCHAR * 260),
    ]


class _StartupInfo(ctypes.Structure):
    _fields_ = [
        ("cb", wintypes.DWORD), ("lpReserved", wintypes.LPWSTR), ("lpDesktop", wintypes.LPWSTR),
        ("lpTitle", wintypes.LPWSTR), ("dwX", wintypes.DWORD), ("dwY", wintypes.DWORD),
        ("dwXSize", wintypes.DWORD), ("dwYSize", wintypes.DWORD), ("dwXCountChars", wintypes.DWORD),
        ("dwYCountChars", wintypes.DWORD), ("dwFillAttribute", wintypes.DWORD), ("dwFlags", wintypes.DWORD),
        ("wShowWindow", wintypes.WORD), ("cbReserved2", wintypes.WORD), ("lpReserved2", ctypes.c_void_p),
        ("hStdInput", wintypes.HANDLE), ("hStdOutput", wintypes.HANDLE), ("hStdError", wintypes.HANDLE),
        ("lpAttributeList", ctypes.c_void_p),
    ]


class _ProcessInformation(ctypes.Structure):
    _fields_ = [("hProcess", wintypes.HANDLE), ("hThread", wintypes.HANDLE),
                ("dwProcessId", wintypes.DWORD), ("dwThreadId", wintypes.DWORD)]


def _kernel32():
    k = ctypes.WinDLL("kernel32", use_last_error=True)
    k.OpenProcess.restype = wintypes.HANDLE
    k.GetCurrentProcess.restype = wintypes.HANDLE
    k.CreateToolhelp32Snapshot.restype = wintypes.HANDLE
    k.CloseHandle.argtypes = [wintypes.HANDLE]
    k.DeleteProcThreadAttributeList.argtypes = [ctypes.c_void_p]
    k.Process32FirstW.argtypes = k.Process32NextW.argtypes = [wintypes.HANDLE, ctypes.c_void_p]
    return k


def _check(ok):
    if not ok:
        raise ctypes.WinError(ctypes.get_last_error())
    return ok


def _in_job(k) -> bool:
    inside = wintypes.BOOL()
    _check(k.IsProcessInJob(wintypes.HANDLE(k.GetCurrentProcess()), None, ctypes.byref(inside)))
    return bool(inside.value)


def job_holds_children() -> bool:
    """This process is in a job its children cannot leave by themselves."""
    k = _kernel32()
    if not _in_job(k):
        return False
    limits = _BasicLimits()
    _check(k.QueryInformationJobObject(None, JOB_BASIC_LIMITS, ctypes.byref(limits), ctypes.sizeof(limits), None))
    return not limits.LimitFlags & JOB_LIMIT_BREAKAWAY_OK


def _job_pids(k) -> set[int]:
    ids = _ProcessIds()
    _check(k.QueryInformationJobObject(None, JOB_PROCESS_IDS, ctypes.byref(ids), ctypes.sizeof(ids), None))
    return set(ids.Ids[:ids.Listed])


def _parents(k) -> dict[int, int]:
    snap = k.CreateToolhelp32Snapshot(TH32CS_SNAPPROCESS, 0)
    if snap == INVALID_HANDLE:
        raise ctypes.WinError(ctypes.get_last_error())
    try:
        entry = _ProcessEntry()
        entry.dwSize = ctypes.sizeof(entry)
        out = {}
        more = k.Process32FirstW(snap, ctypes.byref(entry))
        while more:
            out[entry.th32ProcessID] = entry.th32ParentProcessID
            more = k.Process32NextW(snap, ctypes.byref(entry))
        return out
    finally:
        k.CloseHandle(snap)


def _parent_outside_job(k) -> int:
    """The nearest ancestor that is not in this process's job, else the desktop's shell process;
    0 when there is neither."""
    inside, parents = _job_pids(k), _parents(k)
    pid, seen = os.getpid(), set()
    while pid in inside and pid not in seen:
        seen.add(pid)
        pid = parents.get(pid, 0)
    if pid in parents and pid not in seen:
        return pid
    user32 = ctypes.WinDLL("user32", use_last_error=True)
    user32.GetShellWindow.restype = wintypes.HWND
    user32.GetWindowThreadProcessId.argtypes = [wintypes.HWND, ctypes.POINTER(wintypes.DWORD)]
    shell = wintypes.DWORD()
    window = user32.GetShellWindow()
    if window:
        user32.GetWindowThreadProcessId(window, ctypes.byref(shell))
    return shell.value


def _user_environment() -> dict[str, str]:
    """The environment a program started from the desktop gets. The console hands the bridge a
    short list of variables; what lives on (the keeper, the local MCP and its shell) needs all."""
    # Windows expands the block's %SystemDrive% and %ProgramFiles% from the caller's environment.
    os.environ.setdefault("SystemDrive", os.path.splitdrive(os.environ["SYSTEMROOT"])[0])
    os.environ.setdefault("ProgramFiles", os.environ["SystemDrive"] + "\\Program Files")
    k = _kernel32()
    advapi = ctypes.WinDLL("advapi32", use_last_error=True)
    userenv = ctypes.WinDLL("userenv", use_last_error=True)
    token, block = wintypes.HANDLE(), ctypes.c_void_p()
    _check(advapi.OpenProcessToken(wintypes.HANDLE(k.GetCurrentProcess()), TOKEN_QUERY_DUPLICATE, ctypes.byref(token)))
    try:
        _check(userenv.CreateEnvironmentBlock(ctypes.byref(block), token, False))
        try:
            env, at = {}, block.value
            while True:
                item = ctypes.wstring_at(at)
                if not item:
                    return env
                at += (len(item) + 1) * ctypes.sizeof(ctypes.c_wchar)
                name, _, value = item[1:].partition("=")  # "=C:=C:\\..." entries keep their first "="
                env[item[0] + name] = value
        finally:
            userenv.DestroyEnvironmentBlock(block)
    finally:
        k.CloseHandle(token)


def _merged_environment(extra: dict[str, str]) -> dict[str, str]:
    """The user's environment with this process's own variables over it, names matched as Windows
    does, regardless of case."""
    env = {name.upper(): (name, value) for name, value in _user_environment().items()}
    for name, value in [*os.environ.items(), *extra.items()]:
        env[name.upper()] = (name, value)
    return dict(env.values())


def _create_with_parent(k, parent: int, cmd: list[str], cwd: str, env: dict[str, str]) -> None:
    handle = wintypes.HANDLE(_check(k.OpenProcess(PROCESS_CREATE_PROCESS, False, parent)))
    try:
        size = ctypes.c_size_t()
        k.InitializeProcThreadAttributeList(None, 1, 0, ctypes.byref(size))
        attrs = ctypes.create_string_buffer(size.value)
        _check(k.InitializeProcThreadAttributeList(attrs, 1, 0, ctypes.byref(size)))
        try:
            _check(k.UpdateProcThreadAttribute(
                attrs, 0, ctypes.c_size_t(PROC_THREAD_ATTRIBUTE_PARENT_PROCESS), ctypes.byref(handle),
                ctypes.c_size_t(ctypes.sizeof(handle)), None, None))
            startup = _StartupInfo(cb=ctypes.sizeof(_StartupInfo),
                                   lpAttributeList=ctypes.cast(attrs, ctypes.c_void_p))
            info = _ProcessInformation()
            block = "".join(f"{name}={value}\0" for name, value in sorted(env.items(), key=lambda kv: kv[0].upper()))
            _check(k.CreateProcessW(
                None, ctypes.create_unicode_buffer(subprocess.list2cmdline(cmd)), None, None, False,
                DETACHED | CREATE_UNICODE_ENVIRONMENT | EXTENDED_STARTUPINFO_PRESENT,
                ctypes.create_unicode_buffer(block + "\0"), cwd, ctypes.byref(startup), ctypes.byref(info)))
            k.CloseHandle(info.hThread)
            k.CloseHandle(info.hProcess)
        finally:
            k.DeleteProcThreadAttributeList(attrs)
    finally:
        k.CloseHandle(handle)


def spawn(cmd: list[str], cwd: str, extra_env: dict[str, str] | None = None) -> bool:
    """Start cmd detached and outside this process's job. False when Windows allows neither way:
    a process left in the job would look started and end with it."""
    env = _merged_environment(extra_env or {})
    try:
        subprocess.Popen(cmd, cwd=cwd, env=env, creationflags=DETACHED | CREATE_BREAKAWAY_FROM_JOB,
                         stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                         close_fds=True)
        return True
    except PermissionError:
        pass  # the job allows no breakaway
    except OSError as e:
        print(f"could not start {cmd[0]}: {e}", flush=True)
        return False
    k = _kernel32()
    parent = _parent_outside_job(k)
    if not parent:
        return False
    try:
        _create_with_parent(k, parent, cmd, cwd, env)
    except OSError as e:
        print(f"could not start a process outside the job: {e}", flush=True)
        return False
    return True
