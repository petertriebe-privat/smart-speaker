"""net-watch with stand-ins for ip, networkctl and systemctl."""

import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).with_name("net-watch")


class NetWatch(unittest.TestCase):
    def setUp(self):
        self.dir = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.dir)
        for name in ("networkctl", "systemctl"):
            self.command(name, f'echo "{name} $*" >> calls')
        self.route("")

    def command(self, name, body):
        path = self.dir / name
        path.write_text(f"#!/bin/sh\n{body}\n", newline="\n")
        path.chmod(0o755)

    def route(self, text):
        self.command("ip", f'printf "%s" "{text}"')

    def check(self):
        """One run; returns what it called."""
        calls = self.dir / "calls"
        calls.unlink(missing_ok=True)
        env = dict(os.environ, PATH=f"{self.dir}{os.pathsep}{os.environ['PATH']}",
                   RUNTIME_DIRECTORY=".", NET_WATCH_INTERFACE="eth9")
        subprocess.run(["sh", SCRIPT.as_posix()], cwd=self.dir, env=env, check=True, capture_output=True)
        return calls.read_text().split("\n")[:-1] if calls.exists() else []

    def test_leaves_a_working_network_alone(self):
        self.route("default via 192.0.2.1 dev eth9")
        self.assertEqual(self.check(), [])

    def test_configures_again_then_restarts(self):
        again = ["networkctl reconfigure eth9"]
        restart = ["systemctl restart systemd-networkd"]
        self.assertEqual([self.check() for _ in range(4)], [again, again, restart, restart])

    def test_starts_over_after_a_recovery(self):
        self.check()
        self.check()
        self.route("default via 192.0.2.1 dev eth9")
        self.assertEqual(self.check(), [])
        self.route("")
        self.assertEqual(self.check(), ["networkctl reconfigure eth9"])


if __name__ == "__main__":
    unittest.main()
