"""Tests for the thin Codex CLI adapter under adapters/codex/.

All tests are local and temporary: fake ctx executables record argv/stdin, or
the real Go binary is built into a temp dir (GOMAXPROCS=1, go build -p 1) and
run against a temp memory with CTX_GLOBAL=off and a temp HOME. Nothing under
~/.codex or the personal memory is touched.
"""

from __future__ import annotations

import ast
import importlib.util
import json
import os
import shutil
import subprocess
import sys
import tempfile
import time
import unittest
from pathlib import Path
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
ADAPTER_DIR = ROOT / "adapters" / "codex"
BRIDGE = ADAPTER_DIR / "agent_context.py"
HOOKS_JSON = ADAPTER_DIR / "hooks.json"
README = ADAPTER_DIR / "README.md"


def load_bridge():
    spec = importlib.util.spec_from_file_location("codex_ctx_bridge_under_test", BRIDGE)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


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
if mode == "huge":
    sys.stdout.write("X" * int(os.environ.get("FAKE_CTX_HUGE", "200500")))
    sys.exit(0)
if mode == "wrong_event":
    sys.stdout.write(json.dumps({{"hookSpecificOutput": {{
        "hookEventName": "OtherEvent",
        "additionalContext": "WRONG",
    }}}}))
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
text = os.environ.get("FAKE_CTX_TEXT")
if text is None:
    text = "BAĞLAM"
    if event == "PostToolUse":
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


def patch_command(paths: list[str]) -> str:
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


class AdapterCase(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory(prefix="ctx-codex-test-")
        self.addCleanup(self._tmp.cleanup)
        self.tmp = Path(self._tmp.name)
        self.home = self.tmp / "home"
        self.home.mkdir()
        self.project = self.tmp / "project"
        (self.project / "src").mkdir(parents=True)
        self.elsewhere = self.tmp / "elsewhere"
        self.elsewhere.mkdir()
        self.log = self.tmp / "calls.jsonl"
        self.mod = load_bridge()
        self.env = {
            "HOME": str(self.home),
            "FAKE_CTX_LOG": str(self.log),
            "FAKE_CTX_MODE": "ok",
        }

    def install_default_ctx(self):
        return write_fake_ctx(self.home / ".local" / "bin" / "ctx")

    def clear_calls(self):
        if self.log.exists():
            self.log.unlink()

    def calls(self):
        if not self.log.exists():
            return []
        return [
            json.loads(line)
            for line in self.log.read_text(encoding="utf-8").splitlines()
            if line.strip()
        ]

    def run_bridge(self, payload=None, *, raw=None, env=None, timeout=15):
        data = raw if raw is not None else json.dumps(payload, ensure_ascii=False).encode("utf-8")
        if isinstance(data, str):
            data = data.encode("utf-8")
        full_env = os.environ.copy()
        # Keep the test's PATH independent from the real ~/.local/bin; the
        # bridge must resolve ctx only from HOME/.local/bin/ctx.
        full_env["PATH"] = str(self.tmp / "path-bin") + os.pathsep + full_env.get("PATH", "")
        full_env.update(self.env)
        if env:
            full_env.update(env)
        return subprocess.run(
            [sys.executable, str(BRIDGE)],
            input=data,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            cwd=str(self.elsewhere),
            env=full_env,
            timeout=timeout,
            check=False,
        )

    def assert_silent_ok(self, proc):
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(proc.stdout, b"")
        self.assertEqual(proc.stderr, b"")

    def session_payload(self, **overrides):
        payload = {
            "session_id": "s1",
            "transcript_path": str(self.tmp / "transcript.jsonl"),
            "cwd": str(self.project),
            "hook_event_name": "SessionStart",
            "source": "startup",
            "model": "test-model",
            "permission_mode": "default",
            "prompt": "SECRET_USER_PROMPT",
        }
        payload.update(overrides)
        return payload

    def post_payload(self, command=None, **overrides):
        if command is None:
            command = patch_command(["src/a.py"])
        payload = {
            "session_id": "s1",
            "transcript_path": str(self.tmp / "transcript.jsonl"),
            "cwd": str(self.project),
            "hook_event_name": "PostToolUse",
            "tool_name": "apply_patch",
            "tool_use_id": "call-1",
            "turn_id": "turn-1",
            "tool_input": {"command": command},
            "tool_response": "SECRET_TOOL_RESPONSE",
            "model": "test-model",
            "permission_mode": "default",
        }
        payload.update(overrides)
        return payload

    def json_output(self, proc):
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(proc.stderr, b"")
        data = json.loads(proc.stdout.decode("utf-8"))
        self.assertIsInstance(data, dict)
        self.assertEqual(set(data), {"hookSpecificOutput"})
        inner = data["hookSpecificOutput"]
        self.assertIsInstance(inner, dict)
        return inner


class ManifestAndDocsTests(AdapterCase):
    def test_manifest_binds_only_start_index_and_apply_patch_recall(self):
        data = json.loads(HOOKS_JSON.read_text(encoding="utf-8"))
        self.assertIn("description", data)
        hooks = data["hooks"]
        self.assertEqual(set(hooks), {"SessionStart", "PostToolUse"})

        start_groups = hooks["SessionStart"]
        self.assertEqual(len(start_groups), 1)
        start = start_groups[0]
        self.assertRegex(start["matcher"], r"startup")
        self.assertEqual(len(start["hooks"]), 1)
        start_handler = start["hooks"][0]
        self.assertEqual(start_handler["type"], "command")
        self.assertIn("agent_context.py", start_handler["command"])
        self.assertIn(".codex/hooks/agent_context.py", start_handler["command"])
        self.assertGreater(start_handler.get("timeout", 0), 0)
        self.assertLessEqual(start_handler.get("timeout", 0), 20)
        self.assertNotIn("async", start_handler)

        post_groups = hooks["PostToolUse"]
        self.assertEqual(len(post_groups), 1)
        post = post_groups[0]
        self.assertEqual(post["matcher"], "Edit|Write")
        self.assertEqual(len(post["hooks"]), 1)
        post_handler = post["hooks"][0]
        self.assertEqual(post_handler["type"], "command")
        self.assertIn("agent_context.py", post_handler["command"])
        self.assertGreater(post_handler.get("timeout", 0), 0)
        self.assertLessEqual(post_handler.get("timeout", 0), 20)
        self.assertNotIn("async", post_handler)

        raw = HOOKS_JSON.read_text(encoding="utf-8")
        for forbidden in (
            "SessionEnd",
            "PreCompact",
            "UserPromptSubmit",
            "dangerously-bypass-hook-trust",
        ):
            self.assertNotIn(forbidden, raw)

    def test_readme_covers_copy_install_and_hooks_trust(self):
        text = README.read_text(encoding="utf-8")
        self.assertIn("hooks.json", text)
        self.assertIn("agent_context.py", text)
        self.assertIn("/hooks", text)
        self.assertIn("~/.local/bin/ctx", text)
        lowered = text.lower()
        self.assertTrue("trust" in lowered or "güven" in lowered)
        self.assertTrue("flush" in lowered)

    def test_bridge_imports_only_stdlib(self):
        tree = ast.parse(BRIDGE.read_text(encoding="utf-8"))
        roots = set()
        for node in ast.walk(tree):
            if isinstance(node, ast.Import):
                roots.update(alias.name.split(".")[0] for alias in node.names)
            elif isinstance(node, ast.ImportFrom):
                if node.module:
                    roots.add(node.module.split(".")[0])
        allowed = set(sys.stdlib_module_names) | {"__future__"}
        self.assertTrue(roots <= allowed, roots - allowed)


class SessionStartTests(AdapterCase):
    def test_start_calls_ctx_hook_index_with_session_cwd_and_minimal_payload(self):
        self.install_default_ctx()
        proc = self.run_bridge(self.session_payload())
        inner = self.json_output(proc)
        self.assertEqual(inner["hookEventName"], "SessionStart")
        self.assertEqual(inner["additionalContext"], "BAĞLAM")
        calls = self.calls()
        self.assertEqual(len(calls), 1)
        self.assertEqual(
            calls[0]["argv"], ["hook", "index", "--repo", str(self.project)]
        )
        # Hook process cwd was elsewhere; ctx gets the session cwd from stdin.
        self.assertEqual(calls[0]["cwd"], str(self.elsewhere))
        payload = json.loads(calls[0]["stdin"])
        self.assertEqual(
            payload,
            {"session_id": "s1", "cwd": str(self.project), "source": "startup"},
        )
        blob = calls[0]["stdin"] + json.dumps(calls[0]["argv"])
        for secret in (
            "SECRET_USER_PROMPT",
            "SECRET",
            "transcript.jsonl",
            "test-model",
        ):
            self.assertNotIn(secret, blob)

    def test_sources_are_forwarded_verbatim(self):
        self.install_default_ctx()
        for source in ("startup", "resume", "clear", "compact", "fork"):
            with self.subTest(source=source):
                self.clear_calls()
                proc = self.run_bridge(self.session_payload(source=source))
                inner = self.json_output(proc)
                self.assertEqual(inner["hookEventName"], "SessionStart")
                payload = json.loads(self.calls()[0]["stdin"])
                self.assertEqual(payload["source"], source)

    def test_empty_relative_or_missing_cwd_skips_ctx(self):
        self.install_default_ctx()
        missing = self.tmp / "does-not-exist"
        for bad in ("", "relative/dir", str(missing)):
            with self.subTest(cwd=bad):
                self.clear_calls()
                proc = self.run_bridge(self.session_payload(cwd=bad))
                self.assert_silent_ok(proc)
                self.assertEqual(self.calls(), [])

    def test_missing_ctx_is_silent_and_never_uses_path(self):
        path_bin = self.tmp / "path-bin"
        write_fake_ctx(path_bin / "ctx")
        proc = self.run_bridge(self.session_payload())
        self.assert_silent_ok(proc)
        self.assertEqual(self.calls(), [])

    def test_ctx_failures_and_malformed_envelopes_are_silent(self):
        self.install_default_ctx()
        for mode in ("fail", "garbage", "wrong_event", "huge"):
            with self.subTest(mode=mode):
                self.clear_calls()
                proc = self.run_bridge(self.session_payload(), env={"FAKE_CTX_MODE": mode})
                self.assert_silent_ok(proc)

    def test_index_output_is_clipped_to_budget(self):
        self.install_default_ctx()
        proc = self.run_bridge(
            self.session_payload(), env={"FAKE_CTX_TEXT": "A" * 20000}
        )
        inner = self.json_output(proc)
        self.assertLessEqual(len(inner["additionalContext"]), self.mod.MAX_INDEX_CHARS)
        self.assertTrue(inner["additionalContext"].startswith("A"))

    def test_nested_manifest_index_uses_session_cwd_as_repo(self):
        self.install_default_ctx()
        (self.project / ".git").mkdir()
        sub = self.project / "sub"
        sub.mkdir()
        (sub / "context.yaml").write_text("name: nested\n", encoding="utf-8")
        proc = self.run_bridge(self.session_payload(cwd=str(sub)))
        inner = self.json_output(proc)
        self.assertEqual(inner["hookEventName"], "SessionStart")
        self.assertEqual(inner["additionalContext"], "BAĞLAM")
        calls = self.calls()
        self.assertEqual(len(calls), 1)
        self.assertEqual(calls[0]["argv"], ["hook", "index", "--repo", str(sub)])
        self.assertEqual(json.loads(calls[0]["stdin"])["cwd"], str(sub))

    def test_timeout_is_short_and_total_recall_budget_is_enforced(self):
        self.install_default_ctx()
        slow_env = dict(self.env, FAKE_CTX_MODE="sleep", FAKE_CTX_SLEEP="5")
        with mock.patch.dict(os.environ, slow_env, clear=False):
            self.mod.COMMAND_TIMEOUT = 0.2
            self.mod.TOTAL_BUDGET = 0.35
            started = time.monotonic()
            out = self.mod.handle_session_start(self.session_payload())
            elapsed = time.monotonic() - started
        self.assertIsNone(out)
        self.assertLess(elapsed, 1.5)

        self.clear_calls()
        command = patch_command(["src/a.py", "src/b.py", "src/c.py"])
        with mock.patch.dict(os.environ, slow_env, clear=False):
            self.mod.COMMAND_TIMEOUT = 0.2
            self.mod.TOTAL_BUDGET = 0.35
            started = time.monotonic()
            out = self.mod.handle_post_tool_use(self.post_payload(command))
            elapsed = time.monotonic() - started
        self.assertIsNone(out)
        self.assertLess(elapsed, 1.5)
        # Calls stop once the shared total budget is spent.
        self.assertLessEqual(len(self.calls()), 2)


class BoundedOutputTests(AdapterCase):
    def test_oversized_output_kills_child_without_waiting_for_timeout(self):
        ctx_bin = write_fake_ctx(self.home / ".local" / "bin" / "ctx")
        pidfile = self.tmp / "flood.pid"
        env = dict(self.env, FAKE_CTX_MODE="flood", FAKE_CTX_PIDFILE=str(pidfile))
        with mock.patch.dict(os.environ, env, clear=False):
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
        env = dict(self.env, FAKE_CTX_MODE="orphan")
        timeout = 0.2
        with mock.patch.dict(os.environ, env, clear=False):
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
        env = dict(self.env, FAKE_CTX_MODE="orphan")
        timeout = 0.2
        with mock.patch.dict(os.environ, env, clear=False):
            started = time.monotonic()
            out = self.mod._run_ctx(
                str(ctx_bin), ["hook", "index"], {"session_id": "s1"}, timeout
            )
            elapsed = time.monotonic() - started
        self.assertIsNone(out)
        self.assertLess(elapsed, timeout + 1.5)

    def test_large_stdin_to_child_that_never_reads_times_out_without_hanging(self):
        ctx_bin = write_fake_ctx(self.home / ".local" / "bin" / "ctx")
        env = dict(
            self.env,
            FAKE_CTX_MODE="ignore_stdin",
            FAKE_CTX_SLEEP="5",
        )
        timeout = 0.3
        payload = {"blob": "A" * (1024 * 1024)}
        with mock.patch.dict(os.environ, env, clear=False):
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


class PostToolUseRecallTests(AdapterCase):
    def test_real_patch_headers_call_recall_and_merge_into_one_json_context(self):
        self.install_default_ctx()
        command = (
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
        proc = self.run_bridge(self.post_payload(command))
        inner = self.json_output(proc)
        self.assertEqual(inner["hookEventName"], "PostToolUse")
        context = inner["additionalContext"]
        for name in ("a.py", "b.py", "c.py", "d.py", "e.py"):
            self.assertIn(f"NOT: {name}", context)

        calls = self.calls()
        self.assertEqual(len(calls), 5)
        paths = []
        for call in calls:
            self.assertEqual(
                call["argv"], ["hook", "recall", "--repo", str(self.project)]
            )
            payload = json.loads(call["stdin"])
            self.assertEqual(payload["session_id"], "s1")
            self.assertEqual(payload["cwd"], str(self.project))
            self.assertEqual(set(payload), {"session_id", "cwd", "tool_input"})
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
        blob = "".join(c["stdin"] for c in calls)
        for secret in (
            "SECRET_USER_PROMPT",
            "SECRET_TOOL_RESPONSE",
            "SECRET_OLD_LINE",
            "SECRET_NEW_LINE",
            "SECRET_ADDED",
            "transcript.jsonl",
            "test-model",
        ):
            self.assertNotIn(secret, blob)

    def test_only_real_patch_header_lines_are_parsed(self):
        self.install_default_ctx()
        command = (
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
        proc = self.run_bridge(self.post_payload(command))
        inner = self.json_output(proc)
        self.assertIn("NOT: real.py", inner["additionalContext"])
        calls = self.calls()
        self.assertEqual(len(calls), 1)
        payload = json.loads(calls[0]["stdin"])
        self.assertEqual(
            payload["tool_input"]["file_path"], str(self.project / "src" / "real.py")
        )

    def test_invalid_or_headerless_patch_is_ignored(self):
        self.install_default_ctx()
        for command in (
            "",
            "not a patch",
            "*** Update File: src/a.py\n*** End Patch\n",
            "*** Begin Patch\n*** End Patch\n",
            "*** Begin Patch\n*** Add File:\n*** End Patch\n",
        ):
            with self.subTest(command=command):
                self.clear_calls()
                proc = self.run_bridge(self.post_payload(command))
                self.assert_silent_ok(proc)
                self.assertEqual(self.calls(), [])

    def test_unsafe_paths_are_skipped_and_only_repo_local_paths_called(self):
        self.install_default_ctx()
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
        command = patch_command(paths)
        proc = self.run_bridge(self.post_payload(command))
        inner = self.json_output(proc)
        self.assertIn("NOT: ok.py", inner["additionalContext"])
        self.assertIn("NOT: link-in.py", inner["additionalContext"])
        calls = self.calls()
        self.assertEqual(
            [json.loads(c["stdin"])["tool_input"]["file_path"] for c in calls],
            [str(self.project / "src" / "ok.py"), str(self.project / "src" / "link-in.py")],
        )

    def test_repo_local_absolute_path_accepted_and_unsafe_paths_rejected(self):
        self.install_default_ctx()
        outside = self.tmp / "outside-abs"
        outside.mkdir()
        (self.project / "link-out").symlink_to(outside, target_is_directory=True)
        inside_abs = str(self.project / "src" / "abs.py")
        paths = [
            inside_abs,
            str(outside / "secret.py"),
            "/etc/passwd",
            "../outside.py",
            "src/../../outside.py",
            "link-out/secret.py",
            str(self.project / "link-out" / "secret.py"),
            "~/secret.py",
        ]
        proc = self.run_bridge(self.post_payload(patch_command(paths)))
        inner = self.json_output(proc)
        self.assertIn("NOT: abs.py", inner["additionalContext"])
        calls = self.calls()
        self.assertEqual(
            [json.loads(c["stdin"])["tool_input"]["file_path"] for c in calls],
            [inside_abs],
        )
        self.assertNotIn("secret.py", inner["additionalContext"])
        self.assertNotIn("passwd", inner["additionalContext"])

    def test_subdir_cwd_uses_git_repo_root_for_path_boundary(self):
        self.install_default_ctx()
        (self.project / ".git").mkdir()
        sub = self.project / "sub"
        sub.mkdir()
        expected = str(self.project / "other.py")
        for raw in (expected, "../other.py"):
            with self.subTest(path=raw):
                self.clear_calls()
                proc = self.run_bridge(
                    self.post_payload(
                        patch_command([raw]), cwd=str(sub)
                    )
                )
                inner = self.json_output(proc)
                self.assertIn("NOT: other.py", inner["additionalContext"])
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
                proc = self.run_bridge(
                    self.post_payload(patch_command([raw]), cwd=str(sub))
                )
                self.assert_silent_ok(proc)
                self.assertEqual(self.calls(), [])

    def test_nested_manifest_recall_uses_session_cwd_as_repo(self):
        self.install_default_ctx()
        (self.project / ".git").mkdir()
        sub = self.project / "sub"
        sub.mkdir()
        (sub / "context.yaml").write_text("name: nested\n", encoding="utf-8")
        (sub / "a.py").write_text("x = 1\n", encoding="utf-8")
        proc = self.run_bridge(
            self.post_payload(patch_command(["a.py"]), cwd=str(sub))
        )
        inner = self.json_output(proc)
        self.assertIn("NOT: a.py", inner["additionalContext"])
        calls = self.calls()
        self.assertEqual(len(calls), 1)
        self.assertEqual(calls[0]["argv"], ["hook", "recall", "--repo", str(sub)])
        payload = json.loads(calls[0]["stdin"])
        self.assertEqual(payload["tool_input"]["file_path"], str(sub / "a.py"))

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

    def test_all_unsafe_paths_are_silent(self):
        self.install_default_ctx()
        outside = self.tmp / "outside2"
        outside.mkdir()
        (self.project / "link-out").symlink_to(outside, target_is_directory=True)
        command = patch_command(["/etc/passwd", "../x.py", "link-out/x.py"])
        proc = self.run_bridge(self.post_payload(command))
        self.assert_silent_ok(proc)
        self.assertEqual(self.calls(), [])

    def test_duplicate_paths_are_deduped_and_path_count_is_bounded(self):
        self.install_default_ctx()
        paths = ["src/a.py", "src/a.py"] + [f"src/f{i}.py" for i in range(12)]
        proc = self.run_bridge(self.post_payload(patch_command(paths)))
        self.json_output(proc)
        calls = self.calls()
        self.assertEqual(len(calls), self.mod.MAX_PATCH_PATHS)
        got = [json.loads(c["stdin"])["tool_input"]["file_path"] for c in calls]
        self.assertEqual(len(got), len(set(got)))
        self.assertEqual(got[0], str(self.project / "src" / "a.py"))

    def test_non_apply_patch_tools_and_bad_inputs_are_ignored(self):
        self.install_default_ctx()
        command = patch_command(["src/a.py"])
        for tool in ("Bash", "Read", "Write", "Edit", "", None):
            with self.subTest(tool=tool):
                self.clear_calls()
                proc = self.run_bridge(self.post_payload(command, tool_name=tool))
                # Write/Edit aliases are accepted by the adapter; the manifest
                # matcher already limits Codex to Edit|Write.
                if tool in ("Write", "Edit"):
                    self.json_output(proc)
                else:
                    self.assert_silent_ok(proc)
                    self.assertEqual(self.calls(), [])
        for bad_input in (None, "text", [], {}, {"command": ""}, {"command": 12}):
            with self.subTest(bad_input=bad_input):
                self.clear_calls()
                proc = self.run_bridge(self.post_payload(command, tool_input=bad_input))
                self.assert_silent_ok(proc)
                self.assertEqual(self.calls(), [])

    def test_recall_output_is_clipped_to_shared_budget(self):
        self.install_default_ctx()
        verbose = "B" * 3000
        proc = self.run_bridge(
            self.post_payload(patch_command(["src/a.py", "src/b.py", "src/c.py"])),
            env={"FAKE_CTX_TEXT": verbose},
        )
        inner = self.json_output(proc)
        text = inner["additionalContext"]
        self.assertLessEqual(len(text), self.mod.MAX_RECALL_CHARS)
        self.assertTrue(text.startswith("B"))

    def test_recall_failures_are_silent(self):
        self.install_default_ctx()
        for mode in ("fail", "garbage", "wrong_event", "huge"):
            with self.subTest(mode=mode):
                self.clear_calls()
                proc = self.run_bridge(self.post_payload(), env={"FAKE_CTX_MODE": mode})
                self.assert_silent_ok(proc)

    def test_no_flush_or_user_prompt_hooks(self):
        self.install_default_ctx()
        payloads = [
            {"session_id": "s1", "cwd": str(self.project), "hook_event_name": "SessionEnd",
             "reason": "other", "transcript_path": str(self.tmp / "transcript.jsonl")},
            {"session_id": "s1", "cwd": str(self.project), "hook_event_name": "PreCompact",
             "trigger": "auto", "transcript_path": str(self.tmp / "transcript.jsonl")},
            {"session_id": "s1", "cwd": str(self.project), "hook_event_name": "UserPromptSubmit",
             "prompt": "SECRET_USER_PROMPT"},
        ]
        for payload in payloads:
            with self.subTest(event=payload["hook_event_name"]):
                self.clear_calls()
                proc = self.run_bridge(payload)
                self.assert_silent_ok(proc)
                self.assertEqual(self.calls(), [])

    def test_malformed_or_oversized_stdin_is_silent(self):
        self.install_default_ctx()
        for raw in (b"", b"not json", b"[]", b'"text"', b"{}", b'{"hook_event_name": 7}'):
            with self.subTest(raw=raw):
                self.clear_calls()
                proc = self.run_bridge(raw=raw)
                self.assert_silent_ok(proc)
                self.assertEqual(self.calls(), [])
        huge = json.dumps(self.session_payload()).encode("utf-8")
        huge = huge + b" " * (self.mod.MAX_STDIN_BYTES + 10)
        proc = self.run_bridge(raw=huge, timeout=20)
        self.assert_silent_ok(proc)
        self.assertEqual(self.calls(), [])

    def test_bridge_does_not_write_files(self):
        self.install_default_ctx()
        before = sorted(str(p) for p in self.tmp.rglob("*") if p.is_file())
        proc = self.run_bridge(self.session_payload())
        self.json_output(proc)
        proc2 = self.run_bridge(self.post_payload())
        self.json_output(proc2)
        after = sorted(str(p) for p in self.tmp.rglob("*") if p.is_file())
        added = set(after) - set(before)
        # Only the fake ctx call log may be added by the test double.
        self.assertTrue(added <= {str(self.log)}, added)


def _go_available() -> bool:
    return shutil.which("go") is not None and (ROOT / "go.mod").is_file()


@unittest.skipUnless(_go_available(), "go bulunamadi")
class RealCtxIntegrationTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls._tmp = tempfile.TemporaryDirectory(prefix="ctx-codex-real-")
        cls.tmp = Path(cls._tmp.name)
        cls.ctx_bin = cls.tmp / "ctx"
        env = os.environ.copy()
        env["GOMAXPROCS"] = "1"
        subprocess.run(
            ["go", "build", "-p", "1", "-o", str(cls.ctx_bin), "./go/cmd/ctx"],
            cwd=str(ROOT),
            env=env,
            check=True,
            timeout=240,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.PIPE,
        )

    @classmethod
    def tearDownClass(cls):
        cls._tmp.cleanup()

    def test_index_and_recall_against_real_ctx_temp_home_and_memory(self):
        work = Path(tempfile.mkdtemp(dir=self.tmp))
        home = work / "home"
        home.mkdir()
        proj = work / "proj"
        mem = work / "mem"
        (proj / "src").mkdir(parents=True)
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
        pending = mem / "sessions" / ".pending"
        tmpdir = work / "tmp"
        tmpdir.mkdir()
        ctx_bin = home / ".local" / "bin" / "ctx"
        ctx_bin.parent.mkdir(parents=True)
        shutil.copy2(self.ctx_bin, ctx_bin)
        ctx_bin.chmod(0o755)

        env = os.environ.copy()
        env.update(
            {
                "HOME": str(home),
                "XDG_CONFIG_HOME": str(home / ".config"),
                "CTX_GLOBAL": "off",
                "TMPDIR": str(tmpdir),
            }
        )

        def run(payload):
            return subprocess.run(
                [sys.executable, str(BRIDGE)],
                input=json.dumps(payload).encode("utf-8"),
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                cwd=str(work),
                env=env,
                timeout=30,
                check=False,
            )

        start = run(
            {
                "session_id": "real-session-1",
                "cwd": str(proj),
                "hook_event_name": "SessionStart",
                "source": "startup",
                "transcript_path": str(work / "transcript.jsonl"),
                "prompt": "SECRET_USER_PROMPT",
            }
        )
        self.assertEqual(start.returncode, 0, start.stderr)
        start_data = json.loads(start.stdout.decode("utf-8"))
        start_ctx = start_data["hookSpecificOutput"]["additionalContext"]
        self.assertIn("billing.md", start_ctx)
        self.assertNotIn("SECRET", start_ctx)

        patch = (
            "*** Begin Patch\n"
            "*** Update File: src/a.py\n"
            "@@\n"
            "-SECRET_OLD\n"
            "+SECRET_NEW\n"
            "*** End Patch\n"
        )
        recall = run(
            {
                "session_id": "real-session-1",
                "cwd": str(proj),
                "hook_event_name": "PostToolUse",
                "tool_name": "apply_patch",
                "tool_input": {"command": patch},
                "tool_response": "SECRET_TOOL_RESPONSE",
                "transcript_path": str(work / "transcript.jsonl"),
            }
        )
        self.assertEqual(recall.returncode, 0, recall.stderr)
        recall_text = recall.stdout.decode("utf-8")
        recall_data = json.loads(recall_text)
        recall_ctx = recall_data["hookSpecificOutput"]["additionalContext"]
        self.assertIn("billing.md", recall_ctx)
        self.assertNotIn("SECRET", recall_text)
        self.assertNotIn("SECRET", start.stdout.decode("utf-8"))

        # Same note already shown for this session: ctx stays silent.
        again = run(
            {
                "session_id": "real-session-1",
                "cwd": str(proj),
                "hook_event_name": "PostToolUse",
                "tool_name": "apply_patch",
                "tool_input": {"command": patch},
            }
        )
        self.assertEqual(again.returncode, 0, again.stderr)
        self.assertEqual(again.stdout, b"")

        # No raw flush: SessionEnd/PreCompact are not bound by the bridge.
        for event, extra in (("SessionEnd", {"reason": "other"}), ("PreCompact", {"trigger": "auto"})):
            out = run(
                {
                    "session_id": "real-session-1",
                    "cwd": str(proj),
                    "hook_event_name": event,
                    "transcript_path": str(work / "transcript.jsonl"),
                    **extra,
                }
            )
            self.assertEqual(out.returncode, 0, out.stderr)
            self.assertEqual(out.stdout, b"")
        self.assertFalse(pending.exists())


if __name__ == "__main__":
    unittest.main(verbosity=2)
