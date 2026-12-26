"""publish.sh: sahte gh (bir dizin = yayın) ve gerçek git geçmişiyle."""
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent / "publish.sh"
FAKE_GH = """#!/usr/bin/env python3
import os, shutil, sys
args, release = sys.argv[1:], os.environ["FAKE_RELEASE"]
command = args[1]
if command == "view":
    if not os.path.isdir(release):
        sys.exit(1)
    if "--json" in args:
        print("\\n".join(sorted(os.listdir(release))))
elif command == "create":
    os.mkdir(release)
elif command == "download":
    sys.stdout.write(open(release + "/manifest.json").read())
elif command == "upload":
    for path in args[3:]:
        if path != "--clobber":
            shutil.copy(path, release)
            print("upload", os.path.basename(path))
elif command == "delete-asset":
    os.remove(release + "/" + args[3])
elif command != "edit":
    sys.exit("unexpected: " + command)
"""


@unittest.skipIf(sys.platform == "win32", "publish.sh yalnız CI'da (Linux) koşar")
class PublishTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.repo = self.root / "repo"
        self.repo.mkdir()
        self.release = self.root / "release"
        gh = self.root / "bin" / "gh"
        gh.parent.mkdir()
        gh.write_text(FAKE_GH, encoding="utf-8")
        gh.chmod(0o755)
        self.git("init", "-q", "-b", "master")

    def git(self, *args):
        return subprocess.run(
            ["git", "-c", "user.name=t", "-c", "user.email=t@t", *args], cwd=self.repo,
            check=True, capture_output=True, text=True).stdout.strip()

    def commit(self, message):
        self.git("commit", "-q", "--allow-empty", "-m", message)
        return self.git("rev-parse", "HEAD")

    def publish(self, commit):
        build = int(self.git("rev-list", "--count", commit))
        dist = self.root / f"dist-{commit}"
        dist.mkdir(exist_ok=True)
        (dist / f"ctx-{build}-linux-amd64").write_text(commit)
        (dist / "manifest.json").write_text(json.dumps({"build": build, "commit": commit}))
        env = {**os.environ, "FAKE_RELEASE": str(self.release),
               "PATH": f"{self.root / 'bin'}:{os.environ['PATH']}"}
        return subprocess.run(["bash", str(SCRIPT), str(dist)], cwd=self.repo, env=env,
                              capture_output=True, text=True)

    def published(self):
        return json.loads((self.release / "manifest.json").read_text())["commit"]

    def assets(self):
        return sorted(p.name for p in self.release.iterdir())

    def test_manifest_last_and_previous_build_kept(self):
        for message in "abc":
            result = self.publish(self.commit(message))
            self.assertEqual(result.returncode, 0, result.stderr)
            uploads = [line for line in result.stdout.splitlines() if line.startswith("upload")]
            self.assertEqual(uploads[-1], "upload manifest.json")
        self.assertEqual(self.assets(), ["ctx-2-linux-amd64", "ctx-3-linux-amd64", "manifest.json"])

    def test_rerun_of_published_commit(self):
        for message in "ab":
            commit = self.commit(message)
            self.publish(commit)
        before = self.assets()
        self.assertEqual(self.publish(commit).returncode, 0)
        self.assertEqual(self.assets(), before)

    def test_rerun_of_older_ancestor_is_skipped(self):
        old, new = self.commit("a"), self.commit("b")
        self.publish(new)
        self.assertEqual(self.publish(old).returncode, 0)
        self.assertEqual(self.published(), new)

    def test_rewritten_history_fails_loudly(self):
        self.commit("a")
        new = self.commit("b")
        self.publish(new)
        for count in (1, 2):  # fewer commits, then as many but another commit
            with self.subTest(count=count):
                self.git("checkout", "-q", "--orphan", f"rewritten{count}")
                for n in range(count):
                    commit = self.commit(f"x{n}")
                result = self.publish(commit)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("::error::", result.stdout + result.stderr)
                self.assertEqual(self.published(), new)

    def test_unknown_published_commit_fails(self):
        commit = self.commit("a")
        self.release.mkdir()
        (self.release / "manifest.json").write_text(json.dumps({"build": 9, "commit": "f" * 40}))
        self.assertNotEqual(self.publish(commit).returncode, 0)


if __name__ == "__main__":
    unittest.main()
