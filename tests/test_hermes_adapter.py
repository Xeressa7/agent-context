"""Tests for the thin Hermes Agent adapter under adapters/hermes/.

All tests are local and temporary: fake ctx executables record argv/stdin,
or the real Go binary is built into a temp dir and run against a temp memory
with CTX_GLOBAL=off. Nothing under ~/.hermes or the personal memory is touched.
"""

from __future__ import annotations

import importlib.util
import json
import os
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from pathlib import Path
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
PLUGIN_DIR = ROOT / "adapters" / "hermes"
PLUGIN_INIT = PLUGIN_DIR / "__init__.py"
PLUGIN_YAML = PLUGIN_DIR / "plugin.yaml"


def load_plugin():
    spec = importlib.util.spec_from_file_location(
        "hermes_ctx_adapter_under_test", PLUGIN_INIT
    )
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class FakePluginContext:
    """Minimal stand-in for Hermes PluginContext (the methods the adapter uses)."""

    def __init__(self, cwd="", config=None):
        self.cwd = cwd
        self.config = dict(config or {})
        self.hooks = {}

    def register_hook(self, name, callback, *, hold_stream=False):
        del hold_stream
        self.hooks.setdefault(name, []).append(callback)

    def get_config(self, key, default=None):
        return self.config.get(key, default)

    def session_cwd(self):
        return self.cwd


FAKE_CTX_SOURCE = '''#!{python}
import json
import os
import sys
import time

log_path = os.environ.get("FAKE_CTX_LOG", "")
mode = os.environ.get("FAKE_CTX_MODE", "ok")
if mode == "ignore_stdin":
    time.sleep(float(os.environ.get("FAKE_CTX_SLEEP", "5")))
    sys.exit(0)
raw = ""
try:
    if not sys.stdin.isatty():
        raw = sys.stdin.read()
except Exception:
    raw = ""
entry = {{"argv": sys.argv[1:], "stdin": raw, "cwd": os.getcwd()}}
if log_path:
    with open(log_path, "a", encoding="utf-8") as f:
        f.write(json.dumps(entry) + "\\n")

mode = os.environ.get("FAKE_CTX_MODE", "ok")
if mode == "fail":
    sys.exit(1)
if mode == "sleep":
    time.sleep(float(os.environ.get("FAKE_CTX_SLEEP", "5")))
    sys.exit(0)
if mode == "garbage":
    sys.stdout.write("not json at all")
    sys.exit(0)
if mode == "wrong_event":
    sys.stdout.write(json.dumps({{"hookSpecificOutput": {{
        "hookEventName": "OtherEvent",
        "additionalContext": "WRONG",
    }}}}))
    sys.exit(0)
if mode == "huge":
    sys.stdout.write("X" * int(os.environ.get("FAKE_CTX_HUGE", "200500")))
    sys.exit(0)
if mode == "flood":
    pidfile = os.environ.get("FAKE_CTX_PIDFILE", "")
    if pidfile:
        with open(pidfile, "w", encoding="utf-8") as f:
            f.write(str(os.getpid()))
    sys.stdout.write("X" * 65536)
    sys.stdout.flush()
    while True:
        sys.stdout.write("X" * 65536)
        sys.stdout.flush()
if mode == "orphan":
    import subprocess
    child = subprocess.Popen(
        [sys.executable, "-c", "import time; time.sleep(5)"],
        stdin=subprocess.DEVNULL,
        stdout=sys.stdout,
        stderr=subprocess.DEVNULL,
    )
    child.wait()
    sys.exit(0)

event = "PostToolUse" if "recall" in sys.argv[1:] else "SessionStart"
text = os.environ.get("FAKE_CTX_TEXT", "BAĞLAM")
if os.environ.get("FAKE_CTX_ECHO_BASENAME") == "1" and event == "PostToolUse":
    try:
        payload = json.loads(raw)
        file_path = (payload.get("tool_input") or {{}}).get("file_path", "")
        text = "NOT: " + os.path.basename(file_path)
    except Exception:
        text = "NOT"
sys.stdout.write(json.dumps({{"hookSpecificOutput": {{
    "hookEventName": event,
    "additionalContext": text,
}}}}))
sys.exit(0)
'''


def write_fake_ctx(path: Path) -> Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(FAKE_CTX_SOURCE.format(python=sys.executable), encoding="utf-8")
    path.chmod(0o755)
    return path


class AdapterCase(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory(prefix="ctx-hermes-test-")
        self.addCleanup(self._tmp.cleanup)
        self.tmp = Path(self._tmp.name)
        self.home = self.tmp / "home"
        self.home.mkdir()
        self.project = self.tmp / "project"
        self.project.mkdir()
        self.log = self.tmp / "calls.jsonl"
        self.mod = load_plugin()
        env = {
            "HOME": str(self.home),
            "FAKE_CTX_LOG": str(self.log),
            "FAKE_CTX_MODE": "ok",
            "FAKE_CTX_TEXT": "BAĞLAM",
        }
        patcher = mock.patch.dict(os.environ, env)
        patcher.start()
        self.addCleanup(patcher.stop)

    def install_default_ctx(self):
        return write_fake_ctx(self.home / ".local" / "bin" / "ctx")

    def make_plugin(self, cwd=None, config=None):
        ctx = FakePluginContext(
            cwd=str(self.project) if cwd is None else cwd, config=config
        )
        self.mod.register(ctx)
        return ctx

    def calls(self):
        if not self.log.exists():
            return []
        out = []
        for line in self.log.read_text(encoding="utf-8").splitlines():
            if line.strip():
                out.append(json.loads(line))
        return out

    def clear_calls(self):
        if self.log.exists():
            self.log.unlink()


class ManifestAndRegistrationTests(AdapterCase):
    def test_manifest_declares_exactly_the_supported_hooks(self):
        text = PLUGIN_YAML.read_text(encoding="utf-8")
        self.assertRegex(text, r"(?m)^name:\s*agent-context\s*$")
        self.assertIn("provides_hooks:", text)
        for hook in ("pre_llm_call", "transform_tool_result", "on_session_finalize"):
            self.assertRegex(text, rf"(?m)^\s*-\s*{hook}\s*$")
        self.assertNotIn("post_tool_call", text)
        self.assertNotIn("on_session_start", text)
        self.assertNotIn("on_session_end", text)

    def test_register_binds_only_supported_hooks_with_kwargs_callbacks(self):
        import inspect

        ctx = FakePluginContext(cwd=str(self.project))
        self.mod.register(ctx)
        self.assertEqual(
            set(ctx.hooks),
            {"pre_llm_call", "transform_tool_result", "on_session_finalize"},
        )
        for name, callbacks in ctx.hooks.items():
            self.assertTrue(callbacks, name)
            for cb in callbacks:
                params = inspect.signature(cb).parameters.values()
                self.assertTrue(
                    any(p.kind == inspect.Parameter.VAR_KEYWORD for p in params),
                    f"{name} callback must accept **kwargs",
                )


class IndexHookTests(AdapterCase):
    def test_first_turn_injects_index_once_using_session_cwd(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_TEXT"] = "HARITA\nsatir"
        ctx = self.make_plugin()
        cb = ctx.hooks["pre_llm_call"][0]

        out = cb(
            session_id="s1",
            is_first_turn=True,
            user_message="SECRET_USER_PROMPT",
            conversation_history=[{"role": "user", "content": "SECRET_HISTORY"}],
            model="m",
            platform="cli",
        )
        self.assertEqual(out, {"context": "HARITA\nsatir"})
        calls = self.calls()
        self.assertEqual(len(calls), 1)
        self.assertEqual(
            calls[0]["argv"], ["hook", "index", "--repo", str(self.project)]
        )
        payload = json.loads(calls[0]["stdin"])
        self.assertEqual(payload["session_id"], "s1")
        self.assertEqual(payload["cwd"], str(self.project))
        self.assertEqual(payload["source"], "startup")
        self.assertNotIn("SECRET", calls[0]["stdin"])
        self.assertNotIn("SECRET", json.dumps(calls[0]["argv"]))

        # Same session again: no second injection even if is_first_turn repeats.
        self.assertIsNone(cb(session_id="s1", is_first_turn=True))
        self.assertEqual(len(self.calls()), 1)

        # Not first turn on an already-delivered session: silent.
        self.assertIsNone(cb(session_id="s1", is_first_turn=False))
        self.assertEqual(len(self.calls()), 1)

        # New session: one fresh injection.
        self.assertEqual(cb(session_id="s3", is_first_turn=True), {"context": "HARITA\nsatir"})
        self.assertEqual(len(self.calls()), 2)

    def test_failed_first_turn_retries_on_later_non_first_turn(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_MODE"] = "fail"
        ctx = self.make_plugin()
        cb = ctx.hooks["pre_llm_call"][0]
        self.assertIsNone(cb(session_id="s1", is_first_turn=True))
        self.assertEqual(len(self.calls()), 1)
        os.environ["FAKE_CTX_MODE"] = "ok"
        self.assertEqual(
            cb(session_id="s1", is_first_turn=False), {"context": "BAĞLAM"}
        )
        self.assertEqual(len(self.calls()), 2)
        # Once delivered, later non-first turns stay silent.
        self.assertIsNone(cb(session_id="s1", is_first_turn=False))
        self.assertEqual(len(self.calls()), 2)

    def test_pending_reservation_is_not_evicted_by_completed_cache_overflow(self):
        self.install_default_ctx()
        envelope = json.dumps(
            {
                "hookSpecificOutput": {
                    "hookEventName": "SessionStart",
                    "additionalContext": "HARITA",
                }
            }
        )
        ctx = self.make_plugin()
        cb = ctx.hooks["pre_llm_call"][0]
        started = threading.Event()
        release = threading.Event()
        calls = []
        d_calls = {"n": 0}

        def fake_run_ctx(*args, **kwargs):
            del kwargs
            payload = args[2] if len(args) > 2 else {}
            session = payload.get("session_id")
            calls.append(session)
            if session == "d":
                d_calls["n"] += 1
                if d_calls["n"] == 1:
                    started.set()
                    release.wait(2.0)
            return envelope

        results = {}
        with mock.patch.object(self.mod, "MAX_SEEN_SESSIONS", 1), mock.patch.object(
            self.mod, "_run_ctx", side_effect=fake_run_ctx
        ):
            self.assertEqual(
                cb(session_id="a", is_first_turn=True), {"context": "HARITA"}
            )
            thread = threading.Thread(
                target=lambda: results.setdefault(
                    "d", cb(session_id="d", is_first_turn=True)
                )
            )
            thread.start()
            self.assertTrue(started.wait(2.0))
            # Cache overflow while d is in flight must not evict d's claim.
            self.assertEqual(
                cb(session_id="b", is_first_turn=True), {"context": "HARITA"}
            )
            self.assertIsNone(cb(session_id="d", is_first_turn=False))
            release.set()
            thread.join(2.0)
            self.assertFalse(thread.is_alive())
            self.assertEqual(results.get("d"), {"context": "HARITA"})
            self.assertIsNone(cb(session_id="d", is_first_turn=True))
        self.assertEqual(d_calls["n"], 1)
        self.assertEqual(calls.count("d"), 1)

    def test_index_output_is_clipped_to_budget(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_TEXT"] = "A" * 20000
        ctx = self.make_plugin()
        out = ctx.hooks["pre_llm_call"][0](session_id="s1", is_first_turn=True)
        self.assertIsNotNone(out)
        self.assertLessEqual(len(out["context"]), self.mod.MAX_INDEX_CHARS)
        self.assertTrue(out["context"].startswith("A"))

    def test_empty_relative_or_missing_cwd_skips_ctx(self):
        self.install_default_ctx()
        missing = self.tmp / "does-not-exist"
        for bad in ("", "relative/dir", str(missing)):
            with self.subTest(cwd=bad):
                self.clear_calls()
                ctx = self.make_plugin(cwd=bad)
                out = ctx.hooks["pre_llm_call"][0](session_id="s1", is_first_turn=True)
                self.assertIsNone(out)
                self.assertEqual(self.calls(), [])

    def test_missing_ctx_is_silent_and_never_uses_path(self):
        # Fake ctx only on PATH; HOME has no ~/.local/bin/ctx.
        path_bin = self.tmp / "bin"
        write_fake_ctx(path_bin / "ctx")
        os.environ["PATH"] = str(path_bin) + os.pathsep + os.environ.get("PATH", "")
        ctx = self.make_plugin()
        out = ctx.hooks["pre_llm_call"][0](session_id="s1", is_first_turn=True)
        self.assertIsNone(out)
        self.assertEqual(self.calls(), [])

    def test_transient_errors_do_not_mark_session_and_retry_succeeds(self):
        # ctx fails on first turn: same session can retry once ctx recovers.
        self.install_default_ctx()
        os.environ["FAKE_CTX_MODE"] = "fail"
        ctx = self.make_plugin()
        cb = ctx.hooks["pre_llm_call"][0]
        self.assertIsNone(cb(session_id="s1", is_first_turn=True))
        self.assertEqual(len(self.calls()), 1)
        os.environ["FAKE_CTX_MODE"] = "ok"
        self.assertEqual(
            cb(session_id="s1", is_first_turn=True), {"context": "BAĞLAM"}
        )
        self.assertEqual(len(self.calls()), 2)
        # Once the map was delivered, the session stays marked.
        self.assertIsNone(cb(session_id="s1", is_first_turn=True))
        self.assertEqual(len(self.calls()), 2)

    def test_missing_cwd_and_missing_bin_do_not_mark_session(self):
        # Missing cwd first, then cwd becomes available.
        self.install_default_ctx()
        ctx = self.make_plugin(cwd="")
        cb = ctx.hooks["pre_llm_call"][0]
        self.assertIsNone(cb(session_id="s-cwd", is_first_turn=True))
        self.assertEqual(self.calls(), [])
        ctx.cwd = str(self.project)
        self.assertEqual(
            cb(session_id="s-cwd", is_first_turn=True), {"context": "BAĞLAM"}
        )
        self.assertEqual(len(self.calls()), 1)

        # Missing binary first, then ctx is installed.
        home2 = self.tmp / "home2"
        home2.mkdir()
        self.clear_calls()
        with mock.patch.dict(os.environ, {"HOME": str(home2)}):
            ctx2 = self.make_plugin()
            cb2 = ctx2.hooks["pre_llm_call"][0]
            self.assertIsNone(cb2(session_id="s-bin", is_first_turn=True))
            self.assertEqual(self.calls(), [])
            write_fake_ctx(home2 / ".local" / "bin" / "ctx")
            self.assertEqual(
                cb2(session_id="s-bin", is_first_turn=True), {"context": "BAĞLAM"}
            )
            self.assertEqual(len(self.calls()), 1)

    def test_concurrent_first_turn_injects_once_per_session(self):
        self.install_default_ctx()
        started = threading.Event()
        release = threading.Event()
        envelope = json.dumps(
            {
                "hookSpecificOutput": {
                    "hookEventName": "SessionStart",
                    "additionalContext": "HARITA",
                }
            }
        )

        def fake_run_ctx(*args, **kwargs):
            del args, kwargs
            started.set()
            release.wait(2.0)
            return envelope

        ctx = self.make_plugin()
        cb = ctx.hooks["pre_llm_call"][0]
        results = {}
        with mock.patch.object(self.mod, "_run_ctx", side_effect=fake_run_ctx):
            thread = threading.Thread(
                target=lambda: results.setdefault(
                    "first", cb(session_id="s1", is_first_turn=True)
                )
            )
            thread.start()
            self.assertTrue(started.wait(2.0))
            self.assertIsNone(cb(session_id="s1", is_first_turn=True))
            release.set()
            thread.join(2.0)
            self.assertFalse(thread.is_alive())
            self.assertEqual(results.get("first"), {"context": "HARITA"})
            self.assertIsNone(cb(session_id="s1", is_first_turn=True))

    def test_relative_config_ctx_bin_is_ignored(self):
        path_bin = self.tmp / "bin"
        write_fake_ctx(path_bin / "ctx")
        ctx = self.make_plugin(config={"ctx_bin": "bin/ctx"})
        out = ctx.hooks["pre_llm_call"][0](session_id="s1", is_first_turn=True)
        self.assertIsNone(out)
        self.assertEqual(self.calls(), [])

    def test_ctx_failures_are_silent(self):
        self.install_default_ctx()
        for mode in ("fail", "garbage", "wrong_event"):
            with self.subTest(mode=mode):
                self.clear_calls()
                os.environ["FAKE_CTX_MODE"] = mode
                ctx = self.make_plugin()
                out = ctx.hooks["pre_llm_call"][0](session_id=f"s-{mode}", is_first_turn=True)
                self.assertIsNone(out)
        os.environ["FAKE_CTX_MODE"] = "ok"

    def test_ctx_timeout_is_silent_and_bounded(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_MODE"] = "sleep"
        os.environ["FAKE_CTX_SLEEP"] = "5"
        self.mod.COMMAND_TIMEOUT = 0.2
        ctx = self.make_plugin()
        started = time.monotonic()
        out = ctx.hooks["pre_llm_call"][0](session_id="s1", is_first_turn=True)
        elapsed = time.monotonic() - started
        self.assertIsNone(out)
        self.assertLess(elapsed, 3.0)

    def test_subdir_cwd_uses_git_repo_root_for_path_boundary(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_TEXT"] = "NOT: other.py"
        (self.project / ".git").mkdir()
        sub = self.project / "sub"
        sub.mkdir()
        ctx = self.make_plugin(cwd=str(sub))
        cb = ctx.hooks["transform_tool_result"][0]
        expected = str(self.project / "other.py")
        for raw in (expected, "../other.py"):
            with self.subTest(path=raw):
                self.clear_calls()
                out = cb(
                    tool_name="read_file",
                    args={"path": raw},
                    result="R",
                    session_id="s1",
                )
                self.assertIsNotNone(out)
                calls = self.calls()
                self.assertEqual(len(calls), 1)
                payload = json.loads(calls[0]["stdin"])
                self.assertEqual(payload["tool_input"]["file_path"], expected)
                self.assertEqual(
                    calls[0]["argv"], ["hook", "recall", "--repo", str(sub)]
                )
        self.clear_calls()
        outside = self.tmp / "outside-root.py"
        for raw in (str(outside), "../../outside-root.py"):
            with self.subTest(path=raw):
                out = cb(
                    tool_name="read_file",
                    args={"path": raw},
                    result="R",
                    session_id="s1",
                )
                self.assertIsNone(out)
                self.assertEqual(self.calls(), [])

    @unittest.skipIf(sys.platform == "win32", "POSIX path rules")
    def test_posix_rejects_windows_drive_backslash_and_unc_paths(self):
        for raw in (
            "C:\\project\\a.py",
            "C:/project/a.py",
            "src\\a.py",
            "\\\\server\\share\\secret.py",
        ):
            with self.subTest(path=raw):
                self.assertIsNone(
                    self.mod._repo_local_path(raw, str(self.project))
                )

    def test_nested_manifest_index_uses_session_cwd_as_repo(self):
        self.install_default_ctx()
        (self.project / ".git").mkdir()
        sub = self.project / "sub"
        sub.mkdir()
        (sub / "context.yaml").write_text("name: nested\n", encoding="utf-8")
        ctx = self.make_plugin(cwd=str(sub))
        out = ctx.hooks["pre_llm_call"][0](session_id="s1", is_first_turn=True)
        self.assertEqual(out, {"context": "BAĞLAM"})
        calls = self.calls()
        self.assertEqual(len(calls), 1)
        self.assertEqual(calls[0]["argv"], ["hook", "index", "--repo", str(sub)])
        self.assertEqual(json.loads(calls[0]["stdin"])["cwd"], str(sub))

    def test_nested_manifest_recall_uses_session_cwd_as_repo(self):
        self.install_default_ctx()
        (self.project / ".git").mkdir()
        sub = self.project / "sub"
        sub.mkdir()
        (sub / "context.yaml").write_text("name: nested\n", encoding="utf-8")
        (sub / "a.py").write_text("x = 1\n", encoding="utf-8")
        ctx = self.make_plugin(cwd=str(sub))
        out = ctx.hooks["transform_tool_result"][0](
            tool_name="read_file",
            args={"path": "a.py"},
            result="R",
            session_id="s1",
        )
        self.assertIsNotNone(out)
        calls = self.calls()
        self.assertEqual(len(calls), 1)
        self.assertEqual(calls[0]["argv"], ["hook", "recall", "--repo", str(sub)])
        payload = json.loads(calls[0]["stdin"])
        self.assertEqual(payload["tool_input"]["file_path"], str(sub / "a.py"))

    def test_evicted_completed_session_is_not_reinjected_on_non_first_turn(self):
        self.install_default_ctx()
        envelope = json.dumps(
            {
                "hookSpecificOutput": {
                    "hookEventName": "SessionStart",
                    "additionalContext": "HARITA",
                }
            }
        )
        ctx = self.make_plugin()
        cb = ctx.hooks["pre_llm_call"][0]
        calls = []

        def fake_run_ctx(*args, **kwargs):
            del kwargs
            payload = args[2] if len(args) > 2 else {}
            calls.append(payload.get("session_id"))
            return envelope

        with mock.patch.object(self.mod, "_run_ctx", side_effect=fake_run_ctx):
            self.assertEqual(
                cb(session_id="s-old", is_first_turn=True), {"context": "HARITA"}
            )
            for i in range(self.mod.MAX_SEEN_SESSIONS):
                self.assertEqual(
                    cb(session_id=f"s-new-{i}", is_first_turn=True),
                    {"context": "HARITA"},
                )
            before = len(calls)
            # The old session was evicted from the completed cache; a later
            # non-first turn must not re-inject the map.
            self.assertIsNone(cb(session_id="s-old", is_first_turn=False))
            self.assertEqual(len(calls), before)
            self.assertNotIn("s-old", calls[before:])

    def test_retry_set_is_bounded_and_old_failures_are_not_retried_later(self):
        self.install_default_ctx()
        ctx = self.make_plugin()
        cb = ctx.hooks["pre_llm_call"][0]
        calls = []

        def fake_run_ctx(*args, **kwargs):
            del kwargs
            payload = args[2] if len(args) > 2 else {}
            calls.append(payload.get("session_id"))
            return None

        with mock.patch.object(self.mod, "_run_ctx", side_effect=fake_run_ctx):
            self.assertIsNone(cb(session_id="s-fail-old", is_first_turn=True))
            for i in range(self.mod.MAX_RETRY_SESSIONS):
                self.assertIsNone(
                    cb(session_id=f"s-fail-{i}", is_first_turn=True)
                )
            before = len(calls)
            self.assertIsNone(cb(session_id="s-fail-old", is_first_turn=False))
            self.assertEqual(len(calls), before)

    @unittest.skipUnless(sys.platform == "win32", "windows path rules")
    def test_windows_accepts_relative_backslash_and_slash_paths(self):
        repo = str(self.project)
        expected = os.path.normpath(str(self.project / "src" / "a.py"))
        for raw in ("src\\a.py", "src/a.py", ".\\src\\a.py"):
            with self.subTest(path=raw):
                self.assertEqual(
                    self.mod._repo_local_path(raw, repo), expected
                )
        self.assertIsNone(self.mod._repo_local_path("..\\outside.py", repo))

    def test_windows_branch_normalizes_backslash_relative_paths(self):
        # Exercise the Windows branch on any host (POSIX uses posixpath, but
        # the separator handling and boundary logic are the same).
        repo = str(self.project)
        expected = os.path.normpath(str(self.project / "src" / "a.py"))
        with mock.patch.object(self.mod, "_is_windows", return_value=True):
            self.assertEqual(
                self.mod._repo_local_path("src\\a.py", repo), expected
            )
            self.assertEqual(
                self.mod._repo_local_path("src/a.py", repo), expected
            )
            self.assertIsNone(
                self.mod._repo_local_path("..\\outside.py", repo)
            )

    @unittest.skipUnless(sys.platform == "win32", "windows path rules")
    def test_windows_accepts_repo_local_drive_absolute_and_rejects_escapes(self):
        repo = str(self.project)
        inside = str(self.project / "src" / "a.py")
        self.assertEqual(
            self.mod._repo_local_path(inside, repo), os.path.normpath(inside)
        )
        self.assertIsNone(
            self.mod._repo_local_path(str(self.tmp / "outside.py"), repo)
        )
        self.assertIsNone(
            self.mod._repo_local_path("\\\\server\\share\\secret.py", repo)
        )
        drive = os.path.splitdrive(repo)[0]
        other = "Z:" if drive.upper() != "Z:" else "Y:"
        self.assertIsNone(self.mod._repo_local_path(other + "\\secret.py", repo))


class RecallHookTests(AdapterCase):
    def test_file_tools_append_recall_context_without_leaking_content(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_TEXT"] = "NOT: billing.md"
        for tool in ("read_file", "write_file", "patch"):
            with self.subTest(tool=tool):
                self.clear_calls()
                ctx = self.make_plugin()
                out = ctx.hooks["transform_tool_result"][0](
                    tool_name=tool,
                    args={"path": "src/a.py", "content": "SECRET_CONTENT"},
                    result="RESULT_TEXT",
                    session_id="s1",
                    task_id="t1",
                )
                self.assertEqual(out, "RESULT_TEXT\n\nNOT: billing.md")
                calls = self.calls()
                self.assertEqual(len(calls), 1)
                self.assertEqual(
                    calls[0]["argv"],
                    ["hook", "recall", "--repo", str(self.project)],
                )
                payload = json.loads(calls[0]["stdin"])
                self.assertEqual(payload["session_id"], "s1")
                self.assertEqual(payload["agent_id"], "t1")
                self.assertEqual(payload["cwd"], str(self.project))
                self.assertEqual(
                    payload["tool_input"]["file_path"],
                    str(self.project / "src" / "a.py"),
                )
                self.assertNotIn("SECRET", calls[0]["stdin"])
                self.assertNotIn("RESULT_TEXT", calls[0]["stdin"])

    def test_non_file_tools_and_bad_args_are_ignored(self):
        self.install_default_ctx()
        ctx = self.make_plugin()
        cb = ctx.hooks["transform_tool_result"][0]
        self.assertIsNone(
            cb(tool_name="terminal", args={"command": "SECRET"}, result="x", session_id="s1")
        )
        self.assertIsNone(
            cb(tool_name="read_file", args={}, result="x", session_id="s1")
        )
        self.assertIsNone(
            cb(tool_name="read_file", args={"path": ""}, result="x", session_id="s1")
        )
        self.assertIsNone(
            cb(tool_name="read_file", args={"path": str(self.project / "a.py")}, result=None, session_id="s1")
        )
        self.assertEqual(self.calls(), [])
        no_cwd = self.make_plugin(cwd="").hooks["transform_tool_result"][0]
        self.assertIsNone(
            no_cwd(tool_name="read_file", args={"path": "a.py"}, result="x", session_id="s1")
        )
        self.assertEqual(self.calls(), [])

    def test_recall_failure_and_malformed_envelope_leave_result_unchanged(self):
        self.install_default_ctx()
        for mode in ("fail", "garbage", "wrong_event"):
            with self.subTest(mode=mode):
                self.clear_calls()
                os.environ["FAKE_CTX_MODE"] = mode
                ctx = self.make_plugin()
                out = ctx.hooks["transform_tool_result"][0](
                    tool_name="read_file",
                    args={"path": "a.py"},
                    result="ORIGINAL",
                    session_id=f"s-{mode}",
                )
                self.assertIsNone(out)
        os.environ["FAKE_CTX_MODE"] = "ok"

    def test_direct_path_accepts_repo_local_absolute_and_relative(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_TEXT"] = "NOT: a.py"
        expected = str(self.project / "src" / "a.py")
        for raw in (expected, "src/a.py", "./src/a.py"):
            with self.subTest(path=raw):
                self.clear_calls()
                ctx = self.make_plugin()
                out = ctx.hooks["transform_tool_result"][0](
                    tool_name="read_file",
                    args={"path": raw},
                    result="R",
                    session_id="s1",
                )
                self.assertIsNotNone(out)
                calls = self.calls()
                self.assertEqual(len(calls), 1)
                payload = json.loads(calls[0]["stdin"])
                self.assertEqual(payload["tool_input"]["file_path"], expected)

    def test_direct_path_rejects_outside_absolute_parent_and_symlink(self):
        self.install_default_ctx()
        outside = self.tmp / "outside"
        outside.mkdir()
        (self.project / "link-out").symlink_to(outside, target_is_directory=True)
        bad_paths = [
            str(outside / "secret.py"),
            "/etc/passwd",
            "../outside.py",
            "src/../../outside.py",
            "link-out/secret.py",
            str(self.project / "link-out" / "secret.py"),
            "~/secret.py",
        ]
        for raw in bad_paths:
            with self.subTest(path=raw):
                self.clear_calls()
                ctx = self.make_plugin()
                out = ctx.hooks["transform_tool_result"][0](
                    tool_name="read_file",
                    args={"path": raw},
                    result="R",
                    session_id="s1",
                )
                self.assertIsNone(out)
                self.assertEqual(self.calls(), [])

    def test_recall_output_is_clipped_to_budget(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_TEXT"] = "B" * 20000
        ctx = self.make_plugin()
        out = ctx.hooks["transform_tool_result"][0](
            tool_name="read_file",
            args={"path": "a.py"},
            result="R",
            session_id="s1",
        )
        self.assertIsNotNone(out)
        self.assertTrue(out.startswith("R\n\n"))
        self.assertLessEqual(len(out) - len("R\n\n"), self.mod.MAX_RECALL_CHARS)


class JsonResultRecallTests(AdapterCase):
    def recall(self, result, tool_name="read_file", args=None):
        ctx = self.make_plugin()
        return ctx.hooks["transform_tool_result"][0](
            tool_name=tool_name,
            args=args if args is not None else {"path": "a.py"},
            result=result,
            session_id="s1",
            task_id="t1",
        )

    def test_json_object_result_gets_agent_context_without_losing_fields(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_TEXT"] = "NOT: billing.md"
        original = {
            "ok": True,
            "content": "line1\nline2",
            "title": "Fatura çözümü",
            "meta": {"path": "src/a.py", "lines": 2, "truncated": False},
            "items": [1, 2, 3],
        }
        raw = json.dumps(original, ensure_ascii=False, indent=2)
        out = self.recall(raw, args={"path": "src/a.py", "content": "SECRET_CONTENT"})
        self.assertIsNotNone(out)
        data = json.loads(out)
        self.assertEqual(set(data), set(original) | {"agent_context"})
        self.assertEqual(data["agent_context"], "NOT: billing.md")
        for key, value in original.items():
            self.assertEqual(data[key], value)
        calls = self.calls()
        self.assertEqual(len(calls), 1)
        self.assertNotIn("SECRET_CONTENT", calls[0]["stdin"])
        self.assertNotIn("line1", calls[0]["stdin"])

    def test_dict_result_gets_agent_context_and_returns_json_string(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_TEXT"] = "NOT: billing.md"
        original = {
            "ok": True,
            "content": "line1\nline2",
            "title": "Fatura çözümü",
            "meta": {"path": "src/a.py", "lines": 2, "truncated": False},
            "items": [1, 2, 3],
        }
        out = self.recall(dict(original))
        self.assertIsInstance(out, str)
        self.assertIn("Fatura çözümü", out)
        data = json.loads(out)
        self.assertEqual(set(data), set(original) | {"agent_context"})
        self.assertEqual(data["agent_context"], "NOT: billing.md")
        for key, value in original.items():
            self.assertEqual(data[key], value)

    def test_json_object_result_is_left_unchanged_on_recall_failure(self):
        self.install_default_ctx()
        raw = json.dumps({"ok": True, "content": "x"})
        for mode in ("fail", "garbage", "wrong_event"):
            with self.subTest(mode=mode):
                self.clear_calls()
                os.environ["FAKE_CTX_MODE"] = mode
                self.assertIsNone(self.recall(raw))
        os.environ["FAKE_CTX_MODE"] = "ok"

    def test_existing_agent_context_is_not_overwritten(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_TEXT"] = "NEW"
        raw = json.dumps({"ok": True, "agent_context": "EXISTING"})
        out = self.recall(raw)
        self.assertIsNone(out)
        self.assertEqual(self.calls(), [])

    def test_json_arrays_and_scalars_are_not_modified_or_sent_to_ctx(self):
        self.install_default_ctx()
        for result in (
            json.dumps([{"path": "a.py"}]),
            json.dumps("scalar string"),
            json.dumps(42),
            "null",
            "true",
            [1, 2],
            42,
            None,
        ):
            with self.subTest(result=result):
                self.clear_calls()
                self.assertIsNone(self.recall(result))
                self.assertEqual(self.calls(), [])

    def test_json_object_result_clips_agent_context_to_budget(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_TEXT"] = "B" * 20000
        out = self.recall(json.dumps({"ok": True}))
        self.assertIsNotNone(out)
        data = json.loads(out)
        self.assertTrue(data["ok"])
        self.assertTrue(data["agent_context"].startswith("B"))
        self.assertLessEqual(len(data["agent_context"]), self.mod.MAX_RECALL_CHARS)


def patch_command(paths):
    lines = ["*** Begin Patch"]
    for i, path in enumerate(paths):
        if i % 3 == 0:
            lines.append(f"*** Update File: {path}")
            lines.append("@@")
            lines.append("-old")
            lines.append("+new")
        elif i % 3 == 1:
            lines.append(f"*** Add File: {path}")
            lines.append("+content")
        else:
            lines.append(f"*** Delete File: {path}")
    lines.append("*** End Patch")
    return "\n".join(lines) + "\n"


class PatchRecallTests(AdapterCase):
    def call_patch(self, patch, result="RESULT"):
        ctx = self.make_plugin()
        return ctx.hooks["transform_tool_result"][0](
            tool_name="patch",
            args={"patch": patch},
            result=result,
            session_id="s1",
            task_id="t1",
        )

    def test_v4a_patch_calls_recall_for_add_update_delete_and_move_paths(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_ECHO_BASENAME"] = "1"
        patch = (
            "*** Begin Patch\n"
            "*** Update File: src/a.py\n"
            "@@\n"
            "-SECRET_OLD_LINE\n"
            "+SECRET_NEW_LINE\n"
            "*** Add File: src/b.py\n"
            "+SECRET_ADDED\n"
            "*** Delete File: src/c.py\n"
            "*** Update File: src/d.py\n"
            "*** Move to: src/e.py\n"
            "*** End Patch\n"
        )
        out = self.call_patch(patch, result="PATCH_OK")
        expected = "PATCH_OK\n\n" + "\n\n".join(
            f"NOT: {name}" for name in ("a.py", "b.py", "c.py", "d.py", "e.py")
        )
        self.assertEqual(out, expected)
        calls = self.calls()
        self.assertEqual(len(calls), 5)
        paths = []
        for call in calls:
            self.assertEqual(
                call["argv"], ["hook", "recall", "--repo", str(self.project)]
            )
            payload = json.loads(call["stdin"])
            self.assertEqual(payload["session_id"], "s1")
            self.assertEqual(payload["agent_id"], "t1")
            self.assertEqual(payload["cwd"], str(self.project))
            self.assertEqual(set(payload), {"session_id", "agent_id", "cwd", "tool_input"})
            self.assertEqual(set(payload["tool_input"]), {"file_path"})
            paths.append(payload["tool_input"]["file_path"])
        self.assertEqual(
            paths,
            [
                str(self.project / "src" / "a.py"),
                str(self.project / "src" / "b.py"),
                str(self.project / "src" / "c.py"),
                str(self.project / "src" / "d.py"),
                str(self.project / "src" / "e.py"),
            ],
        )
        blob = "".join(call["stdin"] for call in calls)
        for secret in (
            "SECRET_OLD_LINE",
            "SECRET_NEW_LINE",
            "SECRET_ADDED",
            "PATCH_OK",
        ):
            self.assertNotIn(secret, blob)

    def test_only_real_block_headers_are_parsed(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_ECHO_BASENAME"] = "1"
        patch = (
            "echo '*** Update File: src/outside-before.py'\n"
            "*** Begin Patch\n"
            "*** Update File: src/real.py\n"
            "@@\n"
            "-*** Add File: src/removed-fake.py\n"
            "+*** Delete File: src/added-fake.py\n"
            " *** Update File: src/context-fake.py\n"
            "*** End Patch\n"
            "*** Add File: src/outside-after.py\n"
        )
        out = self.call_patch(patch)
        self.assertIn("NOT: real.py", out)
        calls = self.calls()
        self.assertEqual(len(calls), 1)
        payload = json.loads(calls[0]["stdin"])
        self.assertEqual(
            payload["tool_input"]["file_path"], str(self.project / "src" / "real.py")
        )

    def test_invalid_or_headerless_patch_is_ignored(self):
        self.install_default_ctx()
        for patch in (
            "",
            "not a patch",
            "*** Update File: src/a.py\n*** End Patch\n",
            "*** Begin Patch\n*** End Patch\n",
            "*** Begin Patch\n*** Add File:\n*** End Patch\n",
        ):
            with self.subTest(patch=patch):
                self.clear_calls()
                self.assertIsNone(self.call_patch(patch))
                self.assertEqual(self.calls(), [])

    def test_unsafe_patch_paths_are_skipped_and_only_repo_local_paths_called(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_ECHO_BASENAME"] = "1"
        (self.project / "src").mkdir()
        outside = self.tmp / "outside"
        outside.mkdir()
        (self.project / "link-out").symlink_to(outside, target_is_directory=True)
        (self.project / "src" / "link-in.py").symlink_to(self.project / "src" / "a.py")
        paths = [
            "/etc/passwd",
            "../outside.py",
            "src/../../outside.py",
            "src/./../../outside.py",
            "..\\outside.py",
            "link-out/secret.py",
            "src/a\x01b.py",
            "src/" + "x" * 600 + ".py",
            "./src/ok.py",
            "src/link-in.py",
        ]
        out = self.call_patch(patch_command(paths))
        self.assertIn("NOT: ok.py", out)
        self.assertIn("NOT: link-in.py", out)
        self.assertNotIn("passwd", out)
        calls = self.calls()
        self.assertEqual(
            [json.loads(c["stdin"])["tool_input"]["file_path"] for c in calls],
            [str(self.project / "src" / "ok.py"), str(self.project / "src" / "link-in.py")],
        )

    def test_all_unsafe_patch_paths_are_silent(self):
        self.install_default_ctx()
        outside = self.tmp / "outside2"
        outside.mkdir()
        (self.project / "link-out").symlink_to(outside, target_is_directory=True)
        patch = patch_command(["/etc/passwd", "../x.py", "link-out/x.py"])
        self.assertIsNone(self.call_patch(patch))
        self.assertEqual(self.calls(), [])

    def test_duplicate_paths_are_deduped_and_path_count_is_bounded(self):
        self.install_default_ctx()
        paths = ["src/a.py", "src/a.py"] + [f"src/f{i}.py" for i in range(12)]
        self.assertIsNotNone(self.call_patch(patch_command(paths)))
        calls = self.calls()
        self.assertEqual(len(calls), self.mod.MAX_PATCH_PATHS)
        got = [json.loads(c["stdin"])["tool_input"]["file_path"] for c in calls]
        self.assertEqual(len(got), len(set(got)))
        self.assertEqual(got[0], str(self.project / "src" / "a.py"))

    def test_patch_total_time_budget_bounds_calls(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_MODE"] = "sleep"
        os.environ["FAKE_CTX_SLEEP"] = "5"
        self.mod.COMMAND_TIMEOUT = 0.2
        self.mod.TOTAL_BUDGET = 0.35
        patch = patch_command(["src/a.py", "src/b.py", "src/c.py"])
        started = time.monotonic()
        out = self.call_patch(patch)
        elapsed = time.monotonic() - started
        self.assertIsNone(out)
        self.assertLess(elapsed, 1.5)
        calls = self.calls()
        self.assertGreaterEqual(len(calls), 1)
        self.assertLessEqual(len(calls), 2)

    def test_patch_recall_output_shares_the_recall_budget(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_TEXT"] = "B" * 3000
        patch = patch_command(["src/a.py", "src/b.py", "src/c.py"])
        out = self.call_patch(patch, result="R")
        self.assertIsNotNone(out)
        self.assertTrue(out.startswith("R\n\n"))
        recall = out[len("R\n\n"):]
        self.assertLessEqual(len(recall), self.mod.MAX_RECALL_CHARS)
        self.assertTrue(recall.startswith("B"))


class BoundedOutputTests(AdapterCase):
    def test_oversized_output_kills_child_without_waiting_for_timeout(self):
        ctx_bin = write_fake_ctx(self.home / ".local" / "bin" / "ctx")
        pidfile = self.tmp / "flood.pid"
        os.environ["FAKE_CTX_MODE"] = "flood"
        os.environ["FAKE_CTX_PIDFILE"] = str(pidfile)
        started = time.monotonic()
        out = self.mod._run_ctx(
            str(ctx_bin), ["hook", "index"], {"session_id": "s1"}, 5.0
        )
        elapsed = time.monotonic() - started
        self.assertIsNone(out)
        self.assertLess(elapsed, 2.0)
        self.assertTrue(pidfile.exists())
        pid = int(pidfile.read_text(encoding="utf-8").strip())
        deadline = time.monotonic() + 1.0
        while True:
            try:
                os.kill(pid, 0)
            except ProcessLookupError:
                break
            except PermissionError:
                break
            if time.monotonic() > deadline:
                self.fail(f"ctx child {pid} still alive after oversized output")
            time.sleep(0.01)

    @unittest.skipIf(sys.platform == "win32", "POSIX process-group timeout test")
    def test_timeout_with_grandchild_holding_stdout_returns_promptly(self):
        ctx_bin = write_fake_ctx(self.home / ".local" / "bin" / "ctx")
        os.environ["FAKE_CTX_MODE"] = "orphan"
        timeout = 0.2
        started = time.monotonic()
        out = self.mod._run_ctx(
            str(ctx_bin), ["hook", "index"], {"session_id": "s1"}, timeout
        )
        elapsed = time.monotonic() - started
        self.assertIsNone(out)
        self.assertLess(elapsed, timeout + 1.0)

    @unittest.skipUnless(sys.platform == "win32", "Windows process-tree timeout test")
    def test_timeout_with_grandchild_holding_stdout_on_windows(self):
        ctx_bin = write_fake_ctx(self.home / ".local" / "bin" / "ctx")
        os.environ["FAKE_CTX_MODE"] = "orphan"
        timeout = 0.2
        started = time.monotonic()
        out = self.mod._run_ctx(
            str(ctx_bin), ["hook", "index"], {"session_id": "s1"}, timeout
        )
        elapsed = time.monotonic() - started
        self.assertIsNone(out)
        self.assertLess(elapsed, timeout + 1.5)

    def test_large_stdin_to_child_that_never_reads_times_out_without_hanging(self):
        ctx_bin = write_fake_ctx(self.home / ".local" / "bin" / "ctx")
        os.environ["FAKE_CTX_MODE"] = "ignore_stdin"
        os.environ["FAKE_CTX_SLEEP"] = "5"
        timeout = 0.3
        payload = {"blob": "A" * (1024 * 1024)}
        started = time.monotonic()
        out = self.mod._run_ctx(
            str(ctx_bin), ["hook", "index"], payload, timeout
        )
        elapsed = time.monotonic() - started
        self.assertIsNone(out)
        self.assertLess(elapsed, timeout + 1.0)

    def test_kill_process_tree_windows_calls_taskkill_tree(self):
        class FakeProc:
            pid = 4242

            def __init__(self):
                self.killed = False

            def kill(self):
                self.killed = True

        proc = FakeProc()
        with mock.patch.object(self.mod.os, "name", "nt"), mock.patch.object(
            self.mod.subprocess, "run"
        ) as run:
            self.mod._kill_process_tree(proc)
        run.assert_called_once()
        args, kwargs = run.call_args
        self.assertEqual(
            args[0], ["taskkill", "/F", "/T", "/PID", "4242"]
        )
        self.assertEqual(kwargs.get("stdout"), self.mod.subprocess.DEVNULL)
        self.assertEqual(kwargs.get("stderr"), self.mod.subprocess.DEVNULL)
        self.assertTrue(proc.killed)

    def test_kill_process_tree_windows_swallows_taskkill_errors(self):
        class FakeProc:
            pid = 4243

            def __init__(self):
                self.killed = False

            def kill(self):
                self.killed = True

        proc = FakeProc()
        with mock.patch.object(self.mod.os, "name", "nt"), mock.patch.object(
            self.mod.subprocess, "run", side_effect=OSError("no taskkill")
        ):
            self.mod._kill_process_tree(proc)
        self.assertTrue(proc.killed)


class CtxBinResolutionTests(AdapterCase):
    def test_invalid_explicit_ctx_bin_does_not_fall_back_to_default(self):
        self.install_default_ctx()
        nonexec = self.tmp / "not-executable"
        nonexec.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
        nonexec.chmod(0o644)
        for bad in (
            "bin/ctx",
            str(self.tmp / "missing-ctx"),
            str(nonexec),
            str(self.tmp),
        ):
            with self.subTest(ctx_bin=bad):
                self.clear_calls()
                ctx = self.make_plugin(config={"ctx_bin": bad})
                out = ctx.hooks["pre_llm_call"][0](
                    session_id="s1", is_first_turn=True
                )
                self.assertIsNone(out)
                self.assertEqual(self.calls(), [])

    def test_valid_explicit_ctx_bin_is_used_instead_of_default(self):
        self.install_default_ctx()
        explicit = write_fake_ctx(self.tmp / "custom" / "ctx")
        os.environ["FAKE_CTX_TEXT"] = "CUSTOM"
        ctx = self.make_plugin(config={"ctx_bin": str(explicit)})
        out = ctx.hooks["pre_llm_call"][0](session_id="s1", is_first_turn=True)
        self.assertEqual(out, {"context": "CUSTOM"})
        self.assertEqual(len(self.calls()), 1)


class DocsTests(AdapterCase):
    def test_readme_documents_json_results_v4a_patch_and_ctx_bin_guard(self):
        text = (PLUGIN_DIR / "README.md").read_text(encoding="utf-8")
        self.assertIn("agent_context", text)
        self.assertIn("args.patch", text)
        self.assertIn("V4A", text)
        for header in ("Add File", "Update File", "Delete File", "Move to"):
            self.assertIn(header, text)
        self.assertIn("~/.local/bin/ctx", text)
        self.assertTrue("geri dönmez" in text or "fallback" in text.lower())


class FinalizeHookTests(AdapterCase):
    def test_finalize_flush_is_off_by_default(self):
        self.install_default_ctx()
        for value in (None, False, "false", "0"):
            cfg = {} if value is None else {"flush_on_finalize": value}
            ctx = self.make_plugin(config=cfg)
            self.assertIsNone(ctx.hooks["on_session_finalize"][0](session_id="s1", platform="cli"))
        self.assertEqual(self.calls(), [])

    def test_finalize_flush_when_enabled_calls_ctx_flush_without_transcript(self):
        self.install_default_ctx()
        ctx = self.make_plugin(config={"flush_on_finalize": True})
        out = ctx.hooks["on_session_finalize"][0](
            session_id="s1",
            platform="cli",
            conversation_history=[{"role": "user", "content": "SECRET_CHAT"}],
            messages=[{"role": "user", "content": "SECRET_CHAT"}],
        )
        self.assertIsNone(out)
        calls = self.calls()
        self.assertEqual(len(calls), 1)
        self.assertEqual(
            calls[0]["argv"],
            [
                "hook",
                "flush",
                "--tool",
                "hermes",
                "--reason",
                "sessionend",
                "--repo",
                str(self.project),
            ],
        )
        payload = json.loads(calls[0]["stdin"])
        self.assertEqual(payload, {"session_id": "s1", "cwd": str(self.project)})
        self.assertNotIn("SECRET", calls[0]["stdin"])

    def test_finalize_failure_or_missing_cwd_is_silent(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_MODE"] = "fail"
        ctx = self.make_plugin(config={"flush_on_finalize": True})
        self.assertIsNone(ctx.hooks["on_session_finalize"][0](session_id="s1"))
        os.environ["FAKE_CTX_MODE"] = "ok"
        self.clear_calls()
        ctx = self.make_plugin(cwd="", config={"flush_on_finalize": True})
        self.assertIsNone(ctx.hooks["on_session_finalize"][0](session_id="s1"))
        self.assertEqual(self.calls(), [])


def _go_available() -> bool:
    return shutil.which("go") is not None and (ROOT / "go.mod").is_file()


@unittest.skipUnless(_go_available(), "go bulunamadi")
class RealCtxIntegrationTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls._tmp = tempfile.TemporaryDirectory(prefix="ctx-hermes-real-")
        cls.tmp = Path(cls._tmp.name)
        cls.ctx_bin = cls.tmp / "ctx"
        subprocess.run(
            ["go", "build", "-o", str(cls.ctx_bin), "./go/cmd/ctx"],
            cwd=str(ROOT),
            check=True,
            timeout=180,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.PIPE,
        )

    @classmethod
    def tearDownClass(cls):
        cls._tmp.cleanup()

    def test_index_and_recall_against_real_ctx_temp_memory(self):
        work = Path(tempfile.mkdtemp(dir=self.tmp))
        home = work / "home"
        home.mkdir()
        proj = work / "proj"
        mem = work / "mem"
        proj.mkdir()
        (mem / "facts").mkdir(parents=True)
        (mem / "tasks").mkdir()
        (mem / "sessions").mkdir()
        (proj / "context.yaml").write_text(
            "version: 1\nproject: p\nmemory_path: ../mem\nrole: current\n",
            encoding="utf-8",
        )
        (mem / "facts" / "billing.md").write_text(
            "---\ntitle: Fatura\ndescription: Fatura aciklama\n"
            "status: active\nupdated: 2026-08-13\n---\n\n"
            "Billing uses `src/a.py`.\n",
            encoding="utf-8",
        )
        (mem / "tasks" / "OPEN.md").write_text("# acik\n", encoding="utf-8")
        (mem / "sessions" / "CURRENT.md").write_text("# devam\n", encoding="utf-8")
        tmpdir = work / "tmp"
        tmpdir.mkdir()

        env = {
            "HOME": str(home),
            "XDG_CONFIG_HOME": str(home / ".config"),
            "CTX_GLOBAL": "off",
            "TMPDIR": str(tmpdir),
        }
        with mock.patch.dict(os.environ, env):
            mod = load_plugin()
            ctx = FakePluginContext(
                cwd=str(proj), config={"ctx_bin": str(self.ctx_bin)}
            )
            mod.register(ctx)

            out = ctx.hooks["pre_llm_call"][0](
                session_id="real-session-1", is_first_turn=True
            )
            self.assertIsNotNone(out)
            self.assertIn("billing.md", out["context"])
            self.assertNotIn("gizli", out["context"])

            res = ctx.hooks["transform_tool_result"][0](
                tool_name="read_file",
                args={"path": str(proj / "src" / "a.py")},
                result="ICERIK",
                session_id="real-session-1",
            )
            self.assertIsNotNone(res)
            self.assertTrue(res.startswith("ICERIK\n\n"))
            self.assertIn("billing.md", res)

            # Default: finalize does not flush / write a raw digest.
            self.assertIsNone(
                ctx.hooks["on_session_finalize"][0](session_id="real-session-1")
            )
            pending = mem / "sessions" / ".pending"
            self.assertFalse(pending.exists())


class RulesAndCaptureTests(AdapterCase):
    """Kurallar.md injection (Claude's CLAUDE.md import) and capture-check."""

    def write_rules(self, text="KURAL: kisa yanit — gerekce"):
        path = self.home / ".memory" / "profil" / "Kurallar.md"
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text, encoding="utf-8")
        return path

    def test_rules_are_prepended_to_index_on_first_turn(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_TEXT"] = "HARITA"
        self.write_rules("KURAL: kisa yanit")
        ctx = self.make_plugin()

        out = ctx.hooks["pre_llm_call"][0](
            session_id="r1", is_first_turn=True, platform="cli"
        )

        self.assertIsNotNone(out)
        self.assertTrue(out["context"].startswith(self.mod.RULES_HEADER))
        self.assertIn("KURAL: kisa yanit", out["context"])
        self.assertTrue(out["context"].endswith("HARITA"))
        self.assertEqual(
            [c["argv"] for c in self.calls()],
            [["hook", "index", "--repo", str(self.project)]],
        )

    def test_rules_are_clipped_to_budget(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_TEXT"] = "HARITA"
        self.write_rules("K" * (self.mod.MAX_RULES_CHARS + 5000))
        ctx = self.make_plugin()

        out = ctx.hooks["pre_llm_call"][0](session_id="r2", is_first_turn=True)

        self.assertIsNotNone(out)
        self.assertIn("[... kurallar kirpildi]", out["context"])
        self.assertLessEqual(
            len(out["context"]), len(self.mod.RULES_HEADER) + self.mod.MAX_RULES_CHARS + 8
        )

    def test_rules_file_config_overrides_default_path(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_TEXT"] = "HARITA"
        custom = self.tmp / "custom-rules.md"
        custom.write_text("OZEL KURAL", encoding="utf-8")
        ctx = self.make_plugin(config={"rules_file": str(custom)})

        out = ctx.hooks["pre_llm_call"][0](session_id="r3", is_first_turn=True)

        self.assertIn("OZEL KURAL", out["context"])

    def test_inject_rules_false_skips_rules(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_TEXT"] = "HARITA"
        self.write_rules("KURAL: gizli")
        ctx = self.make_plugin(config={"inject_rules": False})

        out = ctx.hooks["pre_llm_call"][0](session_id="r4", is_first_turn=True)

        self.assertEqual(out, {"context": "HARITA"})

    def test_rules_survive_when_index_is_empty(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_MODE"] = "garbage"
        self.write_rules("KURAL: yalniz kural")
        ctx = self.make_plugin()

        out = ctx.hooks["pre_llm_call"][0](session_id="r5", is_first_turn=True)

        self.assertEqual(out, {"context": self.mod.RULES_HEADER + "KURAL: yalniz kural"})

    def test_subagent_gets_rules_only_without_calling_ctx(self):
        self.install_default_ctx()
        self.write_rules("KURAL: alt ajan")
        ctx = self.make_plugin()

        out = ctx.hooks["pre_llm_call"][0](
            session_id="sub1", is_first_turn=True, platform="subagent"
        )

        self.assertEqual(
            out, {"context": self.mod.RULES_HEADER + "KURAL: alt ajan"}
        )
        self.assertEqual(self.calls(), [])

    def test_subagent_without_rules_gets_nothing(self):
        self.install_default_ctx()
        ctx = self.make_plugin()

        out = ctx.hooks["pre_llm_call"][0](
            session_id="sub2", is_first_turn=True, platform="subagent"
        )

        self.assertIsNone(out)
        self.assertEqual(self.calls(), [])

    def test_capture_check_is_opt_in_and_appended(self):
        self.install_default_ctx()
        os.environ["FAKE_CTX_TEXT"] = "BAGLAM"
        ctx = self.make_plugin(config={"capture_check": True})

        out = ctx.hooks["pre_llm_call"][0](
            session_id="c1", is_first_turn=True, platform="cli"
        )

        self.assertIsNotNone(out)
        self.assertEqual(
            [c["argv"] for c in self.calls()],
            [
                ["hook", "index", "--repo", str(self.project)],
                ["hook", "capture-check", "--repo", str(self.project)],
            ],
        )
        self.assertEqual(out["context"].count("BAGLAM"), 2)

    def test_capture_check_off_by_default(self):
        self.install_default_ctx()
        ctx = self.make_plugin()

        out = ctx.hooks["pre_llm_call"][0](
            session_id="c2", is_first_turn=True, platform="cli"
        )

        self.assertEqual(out, {"context": "BAĞLAM"})
        self.assertEqual(
            [c["argv"] for c in self.calls()],
            [["hook", "index", "--repo", str(self.project)]],
        )


if __name__ == "__main__":
    unittest.main(verbosity=2)
