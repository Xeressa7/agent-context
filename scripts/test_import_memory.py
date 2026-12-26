"""python -m unittest scripts/test_import_memory.py"""
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import import_memory as im  # noqa: E402

CTX = Path(tempfile.gettempdir()) / f"ctx-import-test-{os.getpid()}{'.exe' if os.name == 'nt' else ''}"


def setUpModule():
    subprocess.run(["go", "build", "-o", str(CTX), "./go/cmd/ctx"], check=True, cwd=Path(__file__).resolve().parent.parent)


def tearDownModule():
    CTX.unlink(missing_ok=True)


ENV = {**os.environ, "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": os.devnull}


def git(repo, *args, when="2024-03-01T10:00:00+0300", who="Ada"):
    env = {**ENV, "GIT_AUTHOR_NAME": who, "GIT_AUTHOR_EMAIL": f"{who}@example.invalid", "GIT_AUTHOR_DATE": when,
           "GIT_COMMITTER_NAME": "Sync", "GIT_COMMITTER_EMAIL": "s@example.invalid", "GIT_COMMITTER_DATE": when}
    return subprocess.run(["git", "-C", str(repo), "-c", "core.autocrlf=false", *args], check=True, env=env,
                          capture_output=True).stdout.decode("utf-8", "replace").strip()


def write(path, text):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(text.encode())


class ImportTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        root = Path(self.tmp.name)
        self.project, self.shared = root / "app folder", root / "shared"
        self.source = self.project / ".memory"
        self.source.mkdir(parents=True)
        self.shared.mkdir()
        os.environ.update(GIT_CONFIG_GLOBAL=str(root / "cfg"), GIT_CONFIG_NOSYSTEM="1")
        (root / "cfg").write_text("[user]\nname = T\nemail = t@example.invalid\n")
        git(self.project, "init", "-q")
        git(self.project, "remote", "add", "origin", "https://user:secret@github.com/Me/App.git")
        git(self.project, "remote", "add", "upstream", "https://github.com/orig/app")
        s = self.source
        git(s, "init", "-q", "-b", "master")
        write(s / "facts/çalışma \"notu\".md" if os.name != "nt" else s / "facts/çalışma notu.md", "bir\n")
        write(s / "facts/eski.md", "x\r\ny\r\n")
        write(s / ".gitignore", "sessions/.pending/\n")
        git(s, "add", "-A")
        git(s, "commit", "-q", "-m", "ilk — başlangıç\n\ngövde")
        git(s, "mv", "facts/eski.md", "facts/yeni ad.md")
        git(s, "commit", "-q", "-m", "rename", when="2024-04-01T10:00:00+0000", who="Grace")
        git(s, "checkout", "-q", "-b", "side", "HEAD~1")
        write(s / "decisions/d.md", "karar\n")
        git(s, "add", "-A")
        git(s, "commit", "-q", "-m", "side", when="2024-05-01T10:00:00+0000")
        git(s, "checkout", "-q", "master")
        git(s, "merge", "-q", "--no-ff", "-m", "merge", "side", when="2024-06-01T10:00:00+0000")
        git(s, "commit", "-q", "--allow-empty", "-m", "boş", when="2024-06-02T10:00:00+0000")
        git(s, "rm", "-q", "decisions/d.md")
        git(s, "commit", "-q", "-m", "delete", when="2024-07-01T10:00:00+0000")
        write(self.shared / "facts/kisisel.md", "p\n")
        git(self.shared, "init", "-q", "-b", "master")
        git(self.shared, "add", "-A")
        git(self.shared, "commit", "-q", "-m", "personal")

    def run_import(self, *extra):
        return im.main([str(self.source), "--shared", str(self.shared), "--ctx", str(CTX), *extra])

    def snapshot(self):
        return {p.relative_to(self.source).as_posix(): (p.read_bytes(), p.stat().st_mtime_ns)
                for p in self.source.rglob("*") if p.is_file()}

    def test_history_and_files_are_identical(self):
        before = self.snapshot()
        write(self.shared / "facts/kisisel.md", "uncommitted personal edit\n")
        self.assertEqual(self.run_import(), 0)
        self.assertEqual(self.snapshot(), before, "the source was written to")
        self.assertEqual(git(self.shared, "rev-parse", "HEAD~1:projects/app"), git(self.source, "rev-parse", "HEAD^{tree}"))
        self.assertEqual((self.shared / "projects/app/facts/yeni ad.md").read_bytes(), b"x\r\ny\r\n")
        self.assertEqual((self.shared / "projects/app/project.yaml").read_text(), "name: app\nremotes: [github.com/me/app]\n")
        self.assertEqual((self.shared / "facts/kisisel.md").read_text(), "uncommitted personal edit\n")
        self.assertEqual(git(self.shared, "status", "--porcelain"), "M facts/kisisel.md")
        log = git(self.shared, "log", "-1", "--format=%an %ad", "--date=iso", "--", "projects/app/facts/yeni ad.md")
        self.assertEqual(log, "Grace 2024-04-01 10:00:00 +0000")
        self.assertEqual(git(self.shared, "rev-list", "--count", "refs/ctx/approved/app"), git(self.source, "rev-list", "--count", "HEAD"))
        self.assertEqual(self.run_import(), 1, "a second import must refuse")

    def test_dirty_source_is_refused(self):
        write(self.source / "facts/yarim.md", "z\n")
        self.assertEqual(self.run_import(), 1)
        self.assertFalse((self.shared / "projects").exists())
        self.assertEqual(self.run_import("--allow-dirty", "--id", "baska"), 0)
        self.assertFalse((self.shared / "projects/baska/facts/yarim.md").exists())

    def test_raw_digests_are_left_out_of_every_commit(self):
        s = self.source
        write(s / ".gitignore", "")
        write(s / "sessions/.pending/ham.md", "ali@example.com\n")
        write(s / "sessions/.pending/şey \u00e7.md", "x\n")
        git(s, "add", "-A")
        git(s, "commit", "-q", "-m", "only digests")
        write(s / "sessions/CURRENT.md", "c\n")
        git(s, "add", "-A")
        git(s, "commit", "-q", "-m", "with a neighbour")
        git(s, "rm", "-q", "sessions/.pending/ham.md")
        git(s, "commit", "-q", "-m", "gone")
        self.assertEqual(self.run_import(), 0)
        names = git(self.shared, "log", "--all", "--format=", "--name-only")
        self.assertNotIn(".pending", names)
        self.assertIn("projects/app/sessions/CURRENT.md", names)
        self.assertFalse((self.shared / "projects/app/sessions/.pending").exists())
        self.assertEqual(git(self.shared, "rev-list", "--count", "refs/ctx/approved/app"), "9")

    def test_findings_need_acceptance_one_by_one(self):
        write(self.source / "facts/a.md", "api_key: abcdefghijklmnop12345\n")
        git(self.source, "add", "-A")
        git(self.source, "commit", "-q", "-m", "oops")
        write(self.source / "facts/a.md", "veli 10000000146\n")
        git(self.source, "commit", "-qam", "gone, but not from history")
        self.assertEqual(self.run_import(), 1)
        self.assertFalse((self.shared / "projects").exists())
        refs = [f["ref"] for f in im.scan(str(CTX), self.source)]
        self.assertEqual(len(refs), 2)
        self.assertNotIn("abcdefgh", " ".join(refs))
        self.assertEqual(self.run_import("--accept", refs[0]), 1)
        self.assertEqual(self.run_import("--accept", refs[0], "--accept", refs[1]), 0)

    def test_names_what_it_does_not_carry(self):
        s, up = self.source, self.source.parent / "up.git"
        git(s, "clone", "-q", "--bare", str(s), str(up))
        git(s, "remote", "add", "origin", str(up))
        git(s, "fetch", "-q", "origin")
        git(s, "branch", "-q", "--set-upstream-to=origin/master")
        git(s, "branch", "yan")
        git(s, "reset", "-q", "--hard", "HEAD~1")
        write(s / ".git/info/exclude", "yerel.md\n")
        write(s / "yerel.md", "x\n")
        write(s / "facts/yeni ad.md", "zula\n")
        git(s, "stash", "-q")
        args = [str(s), "--shared", str(self.shared), "--ctx", str(CTX), "--dry-run"]
        out = subprocess.run([sys.executable, im.__file__, *args], capture_output=True, env=ENV).stderr.decode("utf-8", "replace")
        for want in ("1 commit(s) of its upstream", "stash: stash@{0}", "branch: yan", "ignored file: yerel.md"):
            self.assertIn(want, out)

    def test_changed_history_is_noticed(self):
        self.assertEqual(self.run_import(), 0)
        good = git(self.shared, "rev-parse", "refs/ctx/approved/app")
        other = git(self.shared, "commit-tree", f"{good}^{{tree}}", "-p", f"{good}^", "-m", "forged")
        old = git(self.source, "rev-list", "HEAD").split()
        git(self.shared, "fetch", "-q", str(self.source), "HEAD:refs/ctx/check")
        new = git(self.shared, "rev-list", good).split()
        by_subject = dict(zip(old, new))
        self.assertEqual(im.verify_history(self.shared, "refs/ctx/check", by_subject, good, "projects/app/"), 6)
        by_subject[old[0]] = other
        with self.assertRaises(im.ImportFailed):
            im.verify_history(self.shared, "refs/ctx/check", by_subject, other, "projects/app/")

    def test_quoted_paths(self):
        self.assertEqual(im.prefix_path(b'"a\\303\\247 \\"b\\".md"', b"p/x/"), b'"p/x/a\\303\\247 \\"b\\".md"')
        self.assertEqual(im.prefix_path(b"a b.md", b"p/x/"), b"p/x/a b.md")

    def test_normalize_remote(self):
        for raw, want in {"https://u:p@github.com/Me/App.git": "github.com/me/app", "git@github.com:me/app": "github.com/me/app",
                          "ssh://git@github.com:22/me/app.git": "github.com/me/app", "C:/x/y": "", "/home/x/y": "", "file:///x/y": ""}.items():
            self.assertEqual(im.normalize_remote(raw), want, raw)


if __name__ == "__main__":
    unittest.main()
