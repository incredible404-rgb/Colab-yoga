"""win_detached against real Windows jobs: the console's runtime ends every process it starts with
a job (KILL_ON_JOB_CLOSE, no breakaway), and the keeper has to outlive that."""
import ctypes
import json
import os
import subprocess
import sys
import tempfile
import time
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

# Beats until told to stop, so a failed test leaves nothing running for long.
BEAT = """
import os, sys, time
for _ in range(300):
    with open(sys.argv[1], 'w') as f:
        f.write(repr(time.time()))
    if os.path.exists(sys.argv[1] + '.stop'):
        break
    time.sleep(0.1)
"""
# What the bridge is to the console: started in the job, starts something that must stay, exits.
MIDDLE = """
import json, os, subprocess, sys
sys.path.insert(0, sys.argv[1])
beat, plain, kept = sys.argv[2:5]
sys.stdin.readline()
import win_detached
null = dict(stdin=-3, stdout=-3, stderr=-3)
subprocess.Popen([sys.executable, '-c', beat, plain], creationflags=win_detached.DETACHED, **null)
ok = win_detached.spawn([sys.executable, '-c', beat, kept], cwd=os.getcwd())
print(json.dumps({'held': win_detached.job_holds_children(), 'ok': ok}))
"""


@unittest.skipUnless(sys.platform == "win32", "Windows jobs")
class OutlivesTheJobTests(unittest.TestCase):
    def setUp(self):
        import win_detached
        self.wd = win_detached
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.tmp = Path(tmp.name)

    def job(self):
        k = self.wd._kernel32()
        k.CreateJobObjectW.restype = ctypes.c_void_p
        handle = ctypes.c_void_p(k.CreateJobObjectW(None, None))

        class Extended(ctypes.Structure):
            _fields_ = [("Basic", self.wd._BasicLimits), ("Io", ctypes.c_uint64 * 6), ("Mem", ctypes.c_size_t * 4)]

        limits = Extended()
        limits.Basic.LimitFlags = 0x2000  # KILL_ON_JOB_CLOSE
        self.assertTrue(k.SetInformationJobObject(handle, 9, ctypes.byref(limits), ctypes.sizeof(limits)))
        return k, handle

    @staticmethod
    def beating(path):
        time.sleep(0.6)
        return time.time() - path.stat().st_mtime < 0.5

    def test_spawn_outlives_the_job_and_a_plain_process_does_not(self):
        plain, kept = self.tmp / "plain", self.tmp / "kept"
        k, job = self.job()
        middle = subprocess.Popen([sys.executable, "-c", MIDDLE, str(HERE), BEAT, str(plain), str(kept)],
                                  stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
        self.assertTrue(k.AssignProcessToJobObject(job, ctypes.c_void_p(int(middle._handle))))
        out, _ = middle.communicate("go\n", timeout=30)
        self.assertEqual(json.loads(out.strip().splitlines()[-1]), {"held": True, "ok": True})

        def stop():
            Path(f"{kept}.stop").touch()
            time.sleep(0.4)

        self.addCleanup(stop)
        deadline = time.time() + 10
        while not (plain.exists() and kept.exists()) and time.time() < deadline:
            time.sleep(0.05)
        self.assertTrue(self.beating(plain) and self.beating(kept))
        k.CloseHandle(job)  # what the console's runtime does once the bridge returned
        self.assertFalse(self.beating(plain), "the job ends what a plain Popen started")
        self.assertTrue(self.beating(kept), "what win_detached started goes on")

    def test_the_kept_process_gets_the_users_whole_environment(self):
        short = {"SYSTEMROOT": os.environ["SYSTEMROOT"], "PATH": "only-this"}
        # Only these names leave the process: a user's environment holds keys, and a failing
        # assertion prints what it was given.
        code = ("import json, sys; sys.path.insert(0, sys.argv[1]); import win_detached as w; "
                "env = {k.upper(): v for k, v in w._merged_environment({'cy_mark': '1'}).items()}; "
                "print(json.dumps({k: env.get(k) for k in "
                "('PATH', 'CY_MARK', 'USERPROFILE', 'SYSTEMDRIVE', 'PROGRAMDATA')}))")
        r = subprocess.run([sys.executable, "-c", code, str(HERE)], env=short, capture_output=True, text=True,
                           timeout=30)
        env = json.loads(r.stdout)
        self.assertEqual(env["PATH"], "only-this")
        self.assertEqual(env["CY_MARK"], "1")
        self.assertEqual(env["USERPROFILE"].lower(), os.environ["USERPROFILE"].lower())
        self.assertEqual(env["PROGRAMDATA"], env["SYSTEMDRIVE"] + "\\ProgramData")


if __name__ == "__main__":
    unittest.main()
