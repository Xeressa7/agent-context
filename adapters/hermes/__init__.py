"""Thin Hermes Agent adapter for the agent-context `ctx` CLI.

Hook signatures are verified against the installed Hermes sources
(hermes_cli/plugins.py VALID_HOOKS, agent/turn_context.py, tools/calls.py,
hermes_cli/lifecycle.py) and the official plugin-hooks docs:

- pre_llm_call: first turn of a session only; injects the user's rules
  (Kurallar.md, the counterpart of Claude Code's ~/.claude/CLAUDE.md import)
  and, for main sessions, runs `ctx hook index` with the session cwd and
  returns {"context": ...} so Hermes injects the map. Subagents get the rules
  only. Optional `ctx hook capture-check` appends the pending-capture warning.
  The native on_session_start hook is observer-only and cannot inject.
- transform_tool_result: after read_file/write_file/patch; runs
  `ctx hook recall` and appends the recalled note list to the tool result.
  post_tool_call is observer-only (its return is ignored), hence the transform.
- on_session_finalize: real session end (on_session_end is per-turn); opt-in
  via flush_on_finalize, default off, because it writes a raw session digest.

No shell, no PATH lookup, no model calls. Only session id, task id, cwd and
the touched file path are forwarded to ctx; prompts, conversation history and
tool results never leave the process. Every failure path is silent.
"""

from __future__ import annotations

import json
import ntpath
import os
import re
import signal
import subprocess
import sys
import threading
import time
from collections import OrderedDict
from pathlib import Path
from typing import Any, Optional

PLUGIN_ID = "agent-context"

FILE_TOOLS = frozenset({"read_file", "write_file", "patch"})
INDEX_EVENT = "SessionStart"
RECALL_EVENT = "PostToolUse"

# Caps mirror the CLI envelope: the map is <= 9000 chars; recall is a short
# note list and never gets to dominate a tool result.
MAX_INDEX_CHARS = 9000
MAX_RECALL_CHARS = 4000
# The user's rules (Kurallar.md) are the Hermes counterpart of Claude Code's
# ~/.claude/CLAUDE.md import: read fresh every first turn, main sessions and
# subagents alike (see rules.go upstream for the rationale).
MAX_RULES_CHARS = 6000
# capture-check is the pending-digest nudge, never a payload.
MAX_CAPTURE_CHARS = 2000
MAX_OUTPUT_BYTES = 200_000
MAX_SEEN_SESSIONS = 512
MAX_RETRY_SESSIONS = 512

# Deliberately short: hooks sit on the turn/tool path. Flush is opt-in and
# may run `hermes sessions export` inside ctx, so it gets a longer budget.
COMMAND_TIMEOUT = 5.0
FLUSH_TIMEOUT = 30.0
# Shared budget across all recall calls for one patch.
TOTAL_BUDGET = 6.0

MAX_PATCH_PATHS = 8
MAX_PATH_CHARS = 512

BEGIN_PATCH = "*** Begin Patch"
END_PATCH = "*** End Patch"
PATCH_HEADER = re.compile(r"^\*\*\* (Add File|Update File|Delete File|Move to): (.*)$")

RULES_HEADER = (
    "KULLANICI KURALLARI (agent-context `profil/Kurallar.md` — her oturumda "
    "ve alt ajanlarda gecerli):\n"
)


def _get_config(plugin_ctx: Any, key: str, default: Any = None) -> Any:
    try:
        getter = getattr(plugin_ctx, "get_config", None)
        if callable(getter):
            return getter(key, default)
    except Exception:
        pass
    return default


def _as_bool(value: Any) -> bool:
    if isinstance(value, bool):
        return value
    if isinstance(value, str):
        return value.strip().lower() in {"1", "true", "yes", "on"}
    return False


def _is_executable(path: Path) -> bool:
    try:
        return path.is_file() and os.access(str(path), os.X_OK)
    except OSError:
        return False


def _resolve_ctx_bin(plugin_ctx: Any) -> Optional[str]:
    """Absolute executable only: configured setting, else ~/.local/bin/ctx.

    PATH is never consulted: a hook running in the gateway must not pick up an
    unrelated ctx from a different directory. A non-empty explicit ctx_bin is
    authoritative: if it is relative, missing or not executable, skip the call
    instead of silently falling back to the default binary.
    """
    try:
        raw = _get_config(plugin_ctx, "ctx_bin", "")
        if raw is not None and not isinstance(raw, str):
            return None
        if isinstance(raw, str) and raw.strip():
            configured = Path(os.path.expanduser(raw.strip()))
            if configured.is_absolute() and _is_executable(configured):
                return str(configured)
            return None
        default = Path.home() / ".local" / "bin" / "ctx"
        if _is_executable(default):
            return str(default)
    except Exception:
        pass
    return None


def _session_cwd(plugin_ctx: Any) -> str:
    """The session's own directory, never the gateway process cwd.

    ctx treats an empty start dir as its own working directory, so a missing
    or unusable session cwd must skip the call rather than fall back.
    """
    try:
        reader = getattr(plugin_ctx, "session_cwd", None)
        if not callable(reader):
            return ""
        cwd = reader()
        if not isinstance(cwd, str):
            return ""
        cwd = cwd.strip()
        if not cwd or not os.path.isabs(cwd) or not os.path.isdir(cwd):
            return ""
        return cwd
    except Exception:
        return ""


def _is_windows() -> bool:
    return os.name == "nt" or sys.platform == "win32"


def _repo_root(cwd: str) -> str:
    """Walk up from the session cwd to the enclosing .git root, else cwd."""
    try:
        current = os.path.abspath(cwd)
        while True:
            git_marker = os.path.join(current, ".git")
            if os.path.isdir(git_marker) or os.path.isfile(git_marker):
                return current
            parent = os.path.dirname(current)
            if parent == current:
                break
            current = parent
    except Exception:
        pass
    return cwd


def _contained_abs_path(raw: str, repo: str) -> Optional[str]:
    """Accept an absolute path only when it resolves inside repo."""
    try:
        candidate = os.path.normpath(raw)
        repo_abs = os.path.abspath(repo)
        if os.path.commonpath([repo_abs, candidate]) != repo_abs:
            return None
        repo_real = os.path.realpath(repo_abs)
        cand_real = os.path.realpath(candidate)
        if os.path.commonpath([repo_real, cand_real]) != repo_real:
            return None
        if cand_real == repo_real:
            return None
        return candidate
    except Exception:
        return None


def _repo_local_path(
    raw_path: str, repo: str, cwd: Optional[str] = None
) -> Optional[str]:
    """Normalize a tool path to an absolute repo-local path, or None when unsafe.

    Relative paths resolve against the session cwd and must stay inside the
    repository root (``repo``); absolute paths are accepted only when they
    resolve inside repo. POSIX rejects backslash/drive-prefixed paths; Windows
    accepts repo-local drive-absolute paths and rejects UNC/other-drive paths.
    """
    try:
        if not isinstance(raw_path, str):
            return None
        raw = raw_path.strip()
        if not raw or len(raw) > MAX_PATH_CHARS:
            return None
        if any(ord(ch) < 32 or ord(ch) == 127 for ch in raw):
            return None
        base = cwd if isinstance(cwd, str) and cwd else repo
        if _is_windows():
            if raw.startswith("~"):
                return None
            if raw.startswith("\\\\") or raw.startswith("//"):
                return None
            if raw.startswith(("/", "\\")):
                return None
            if re.match(r"^[A-Za-z]:", raw) and not re.match(r"^[A-Za-z]:[\\/]", raw):
                return None
            raw = ntpath.normpath(raw)
            if os.path.isabs(raw) or ntpath.isabs(raw):
                if any(part == ".." for part in re.split(r"[\\/]+", raw)):
                    return None
                return _contained_abs_path(raw, repo)
            return _safe_repo_path(raw, base, repo)
        if "\\" in raw or raw.startswith("~") or re.match(r"^[A-Za-z]:", raw):
            return None
        if not os.path.isabs(raw):
            return _safe_repo_path(raw, base, repo)
        if any(part == ".." for part in raw.split("/")):
            return None
        return _contained_abs_path(raw, repo)
    except Exception:
        return None


def _kill_process_tree(proc: subprocess.Popen) -> None:
    """Kill the child and anything it spawned that keeps our pipes open."""
    try:
        if os.name == "nt":
            try:
                subprocess.run(
                    ["taskkill", "/F", "/T", "/PID", str(proc.pid)],
                    stdout=subprocess.DEVNULL,
                    stderr=subprocess.DEVNULL,
                    check=False,
                    timeout=5,
                )
            except Exception:
                pass
            try:
                proc.kill()
            except Exception:
                pass
            return
        try:
            os.killpg(os.getpgid(proc.pid), signal.SIGKILL)
        except Exception:
            try:
                proc.kill()
            except Exception:
                pass
    except Exception:
        pass


def _reap_process(
    proc: subprocess.Popen,
    reader: Optional[threading.Thread],
    writer: Optional[threading.Thread],
) -> None:
    """Kill if still running, close pipes and briefly join daemon I/O threads."""
    try:
        if proc.poll() is None:
            _kill_process_tree(proc)
    except Exception:
        pass
    for thread in (reader, writer):
        if thread is not None and thread is not threading.current_thread():
            try:
                thread.join(0.25)
            except Exception:
                pass
    try:
        if proc.stdin is not None and not proc.stdin.closed:
            if writer is None or not writer.is_alive():
                proc.stdin.close()
    except Exception:
        pass
    try:
        if proc.stdout is not None and not proc.stdout.closed:
            if reader is None or not reader.is_alive():
                proc.stdout.close()
    except Exception:
        pass
    try:
        if proc.poll() is None:
            proc.wait(timeout=0.5)
    except Exception:
        pass


def _run_ctx(
    bin_path: str,
    args: list[str],
    payload: dict[str, Any],
    timeout: float,
) -> Optional[str]:
    """Run ctx directly (no shell). Any failure, timeout or nonzero exit is None.

    The child gets its own process group so a timeout kills descendants that
    inherited stdout; reading is bounded by the same deadline via a daemon
    reader thread so an inherited pipe can never block the hook.
    """
    proc: Optional[subprocess.Popen] = None
    reader: Optional[threading.Thread] = None
    writer: Optional[threading.Thread] = None
    try:
        if timeout <= 0:
            return None
        data = json.dumps(payload, ensure_ascii=False).encode("utf-8")
        popen_kwargs: dict[str, Any] = {}
        if os.name == "nt":
            flags = getattr(subprocess, "CREATE_NEW_PROCESS_GROUP", 0)
            if flags:
                popen_kwargs["creationflags"] = flags
        else:
            popen_kwargs["start_new_session"] = True
        deadline = time.monotonic() + timeout
        proc = subprocess.Popen(
            [bin_path, *args],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.DEVNULL,
            shell=False,
            close_fds=True,
            **popen_kwargs,
        )
        chunks: list[bytes] = []

        def _read_stdout() -> None:
            try:
                if proc is not None and proc.stdout is not None:
                    chunks.append(proc.stdout.read(MAX_OUTPUT_BYTES + 1))
            except Exception:
                pass

        def _write_stdin() -> None:
            try:
                if proc is not None and proc.stdin is not None:
                    try:
                        proc.stdin.write(data)
                        proc.stdin.flush()
                    except Exception:
                        pass
            finally:
                try:
                    if proc is not None and proc.stdin is not None:
                        proc.stdin.close()
                except Exception:
                    pass

        reader = threading.Thread(target=_read_stdout, daemon=True)
        writer = threading.Thread(target=_write_stdin, daemon=True)
        reader.start()
        writer.start()
        reader.join(max(0.0, deadline - time.monotonic()))
        if reader.is_alive():
            _kill_process_tree(proc)
            _reap_process(proc, reader, writer)
            return None
        out = chunks[0] if chunks else b""
        if not out or len(out) > MAX_OUTPUT_BYTES:
            _kill_process_tree(proc)
            _reap_process(proc, reader, writer)
            return None
        try:
            returncode = proc.wait(timeout=max(0.001, deadline - time.monotonic()))
        except Exception:
            _kill_process_tree(proc)
            _reap_process(proc, reader, writer)
            return None
        if returncode != 0:
            return None
        return out.decode("utf-8")
    except Exception:
        if proc is not None:
            _kill_process_tree(proc)
            _reap_process(proc, reader, writer)
        return None
    finally:
        if proc is not None:
            _reap_process(proc, reader, writer)


def _envelope_context(stdout: Optional[str], expected_event: str) -> Optional[str]:
    if not stdout:
        return None
    try:
        data = json.loads(stdout)
        if not isinstance(data, dict):
            return None
        inner = data.get("hookSpecificOutput")
        if not isinstance(inner, dict):
            return None
        if inner.get("hookEventName") != expected_event:
            return None
        text = inner.get("additionalContext")
        if not isinstance(text, str):
            return None
        text = text.strip()
        return text or None
    except Exception:
        return None


def _clip(text: str, limit: int, marker: str) -> str:
    if len(text) <= limit:
        return text
    if limit <= len(marker):
        return text[:limit]
    return text[: limit - len(marker)] + marker


def _rules_file(plugin_ctx: Any) -> Optional[Path]:
    """Absolute rules path: configured rules_file, else ~/.memory/profil/Kurallar.md."""
    try:
        raw = _get_config(plugin_ctx, "rules_file", "")
        if isinstance(raw, str) and raw.strip():
            candidate = Path(os.path.expanduser(raw.strip()))
            return candidate if candidate.is_absolute() else None
        return Path.home() / ".memory" / "profil" / "Kurallar.md"
    except Exception:
        return None


def _rules_context(plugin_ctx: Any) -> Optional[str]:
    """The user's always-on rules as first-turn context, or None when absent."""
    try:
        if not _as_bool(_get_config(plugin_ctx, "inject_rules", True)):
            return None
        path = _rules_file(plugin_ctx)
        if path is None or not path.is_file():
            return None
        text = path.read_text(encoding="utf-8", errors="replace").strip()
        if not text:
            return None
        text = _clip(text, MAX_RULES_CHARS, "\n[... kurallar kirpildi]")
        return RULES_HEADER + text
    except Exception:
        return None


def _safe_repo_path(raw: str, base: str, root: Optional[str] = None) -> Optional[str]:
    """Resolve a relative path against base, bounded by the repo root."""
    try:
        if not isinstance(raw, str):
            return None
        raw = raw.strip()
        if not raw or len(raw) > MAX_PATH_CHARS:
            return None
        if any(ord(ch) < 32 or ord(ch) == 127 for ch in raw):
            return None
        if _is_windows():
            if raw.startswith(("/", "\\")) or raw.startswith("~"):
                return None
            if re.match(r"^[A-Za-z]:", raw):
                return None
            parts = [p for p in raw.replace("\\", "/").split("/") if p not in ("", ".")]
        else:
            if "\\" in raw:
                return None
            if raw.startswith("/") or raw.startswith("~"):
                return None
            if os.path.isabs(raw):
                return None
            if re.match(r"^[A-Za-z]:", raw):
                return None
            parts = [p for p in raw.split("/") if p not in ("", ".")]
        if not parts:
            return None
        root_abs = os.path.abspath(root if root is not None else base)
        base_abs = os.path.abspath(base)
        candidate = os.path.normpath(os.path.join(base_abs, *parts))
        if os.path.commonpath([root_abs, candidate]) != root_abs:
            return None
        root_real = os.path.realpath(root_abs)
        cand_real = os.path.realpath(candidate)
        if os.path.commonpath([root_real, cand_real]) != root_real:
            return None
        if cand_real == root_real:
            return None
        return candidate
    except Exception:
        return None


def _extract_patch_paths(patch: str, repo: str, cwd: Optional[str] = None) -> list[str]:
    """Real V4A patch headers inside a Begin/End block, deduped and bounded."""
    paths: list[str] = []
    seen: set[str] = set()
    in_patch = False
    for line in patch.splitlines():
        if line == BEGIN_PATCH:
            in_patch = True
            continue
        if line == END_PATCH:
            in_patch = False
            continue
        if not in_patch:
            continue
        match = PATCH_HEADER.match(line)
        if not match:
            continue
        safe = _repo_local_path(match.group(2), repo, cwd)
        if not safe or safe in seen:
            continue
        seen.add(safe)
        paths.append(safe)
        if len(paths) >= MAX_PATCH_PATHS:
            break
    return paths


def _tool_file_paths(
    tool_name: str, args: dict[str, Any], repo: str, cwd: Optional[str] = None
) -> list[str]:
    """File paths to recall for: V4A patch headers or a direct path argument."""
    if tool_name == "patch":
        patch = args.get("patch")
        if isinstance(patch, str) and patch.strip():
            return _extract_patch_paths(patch, repo, cwd)
    raw_path = args.get("path")
    if not isinstance(raw_path, str) or not raw_path.strip():
        return []
    file_path = _repo_local_path(raw_path, repo, cwd)
    return [file_path] if file_path else []


def _classify_result(result: Any) -> tuple[Optional[str], Any]:
    """Classify a tool result without modifying it.

    Returns (mode, data): "text" for plain text, "json" for a JSON object
    string, "dict" for an object, or (None, None) when the result must stay
    untouched (JSON arrays/scalars, unsupported types, existing agent_context).
    """
    if isinstance(result, str):
        try:
            parsed = json.loads(result)
        except Exception:
            return ("text", None)
        if isinstance(parsed, dict):
            if "agent_context" in parsed:
                return (None, None)
            return ("json", parsed)
        return (None, None)
    if isinstance(result, dict):
        if "agent_context" in result:
            return (None, None)
        return ("dict", dict(result))
    return (None, None)


def register(ctx) -> None:
    injected: "OrderedDict[str, bool]" = OrderedDict()
    retry: "OrderedDict[str, bool]" = OrderedDict()
    pending_sessions: set[str] = set()
    seen_lock = threading.Lock()

    def _claim_session(session: str, is_first_turn: bool) -> bool:
        """Reserve a session for injection when eligible.

        Injected sessions are bounded; advanced sessions are retried only when
        they are in the bounded retry set, so an evicted old session is never
        re-injected on a later non-first turn. Pending reservations live outside
        both bounded caches and are never evicted by cache pressure.
        """
        if not session:
            return bool(is_first_turn)
        with seen_lock:
            if session in injected or session in pending_sessions:
                return False
            if not is_first_turn and session not in retry:
                return False
            pending_sessions.add(session)
            return True

    def _finish_session(session: str, succeeded: bool) -> None:
        """Mark a claimed session delivered, or eligible for retry on failure."""
        if not session:
            return
        with seen_lock:
            pending_sessions.discard(session)
            if succeeded:
                retry.pop(session, None)
                injected[session] = True
                injected.move_to_end(session)
                while len(injected) > MAX_SEEN_SESSIONS:
                    injected.popitem(last=False)
            else:
                retry[session] = True
                retry.move_to_end(session)
                while len(retry) > MAX_RETRY_SESSIONS:
                    retry.popitem(last=False)

    def _on_pre_llm_call(
        session_id: str = "",
        is_first_turn: bool = False,
        platform: str = "",
        **_: Any,
    ) -> Optional[dict[str, str]]:
        try:
            session = session_id if isinstance(session_id, str) else ""
            if not _claim_session(session, bool(is_first_turn)):
                return None
            succeeded = False
            try:
                cwd = _session_cwd(ctx)
                if not cwd:
                    return None
                bin_path = _resolve_ctx_bin(ctx)
                if not bin_path:
                    return None
                rules = _rules_context(ctx)
                # Subagents get the rules only. Claude parity: the map is the
                # lead's tool and would cost every child ~9k chars.
                if (platform or "").strip().lower() == "subagent":
                    if not rules:
                        return None
                    succeeded = True
                    return {"context": rules}
                parts: list[str] = []
                if rules:
                    parts.append(rules)
                payload = {
                    "session_id": session,
                    "cwd": cwd,
                    "source": "startup",
                }
                stdout = _run_ctx(
                    bin_path,
                    ["hook", "index", "--repo", cwd],
                    payload,
                    COMMAND_TIMEOUT,
                )
                text = _envelope_context(stdout, INDEX_EVENT)
                if text:
                    parts.append(
                        _clip(text, MAX_INDEX_CHARS, "\n[... ctx haritasi kirpildi]")
                    )
                if _as_bool(_get_config(ctx, "capture_check", False)):
                    capture_out = _run_ctx(
                        bin_path,
                        ["hook", "capture-check", "--repo", cwd],
                        payload,
                        COMMAND_TIMEOUT,
                    )
                    capture = _envelope_context(capture_out, INDEX_EVENT)
                    if capture:
                        parts.append(
                            _clip(
                                capture,
                                MAX_CAPTURE_CHARS,
                                "\n[... kapanis uyarisi kirpildi]",
                            )
                        )
                if not parts:
                    return None
                succeeded = True
                return {"context": "\n\n".join(parts)}
            finally:
                _finish_session(session, succeeded)
        except Exception:
            return None

    def _on_transform_tool_result(
        tool_name: str = "",
        args: Any = None,
        result: Any = None,
        session_id: str = "",
        task_id: str = "",
        **_: Any,
    ) -> Any:
        try:
            if tool_name not in FILE_TOOLS:
                return None
            mode, parsed = _classify_result(result)
            if mode is None:
                return None
            if not isinstance(args, dict):
                return None
            cwd = _session_cwd(ctx)
            if not cwd:
                return None
            repo = _repo_root(cwd)
            bin_path = _resolve_ctx_bin(ctx)
            if not bin_path:
                return None
            paths = _tool_file_paths(tool_name, args, repo, cwd)
            if not paths:
                return None
            session = session_id if isinstance(session_id, str) else ""
            task = task_id if isinstance(task_id, str) else ""
            deadline = time.monotonic() + TOTAL_BUDGET
            parts: list[str] = []
            total = 0
            for file_path in paths:
                remaining = deadline - time.monotonic()
                if remaining <= 0.01:
                    break
                timeout = min(COMMAND_TIMEOUT, remaining)
                payload = {
                    "session_id": session,
                    "agent_id": task,
                    "cwd": cwd,
                    "tool_input": {"file_path": file_path},
                }
                stdout = _run_ctx(
                    bin_path,
                    ["hook", "recall", "--repo", cwd],
                    payload,
                    timeout,
                )
                text = _envelope_context(stdout, RECALL_EVENT)
                if not text:
                    continue
                parts.append(text)
                total += len(text) + (2 if len(parts) > 1 else 0)
                if total >= MAX_RECALL_CHARS:
                    break
            if not parts:
                return None
            recall = _clip(
                "\n\n".join(parts), MAX_RECALL_CHARS, "\n[... ctx notu kirpildi]"
            )
            if mode == "text":
                return result + "\n\n" + recall
            parsed["agent_context"] = recall
            return json.dumps(parsed, ensure_ascii=False)
        except Exception:
            return None

    def _on_session_finalize(
        session_id: str = "",
        **_: Any,
    ) -> None:
        try:
            if not _as_bool(_get_config(ctx, "flush_on_finalize", False)):
                return None
            session = session_id if isinstance(session_id, str) else ""
            if not session.strip():
                return None
            cwd = _session_cwd(ctx)
            if not cwd:
                return None
            bin_path = _resolve_ctx_bin(ctx)
            if not bin_path:
                return None
            payload = {"session_id": session, "cwd": cwd}
            _run_ctx(
                bin_path,
                [
                    "hook",
                    "flush",
                    "--tool",
                    "hermes",
                    "--reason",
                    "sessionend",
                    "--repo",
                    cwd,
                ],
                payload,
                FLUSH_TIMEOUT,
            )
            return None
        except Exception:
            return None

    ctx.register_hook("pre_llm_call", _on_pre_llm_call)
    ctx.register_hook("transform_tool_result", _on_transform_tool_result)
    ctx.register_hook("on_session_finalize", _on_session_finalize)
