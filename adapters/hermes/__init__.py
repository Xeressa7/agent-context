"""Thin Hermes Agent adapter for the agent-context `ctx` CLI.

Hook signatures are verified against the installed Hermes sources
(hermes_cli/plugins.py VALID_HOOKS, agent/turn_context.py, tools/calls.py,
hermes_cli/lifecycle.py) and the official plugin-hooks docs:

- pre_llm_call: first turn of a session only; runs `ctx hook index` with the
  session cwd, returns {"context": ...} so Hermes injects the map. The native
  on_session_start hook is observer-only and cannot inject.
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
import os
import re
import subprocess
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
MAX_OUTPUT_BYTES = 200_000
MAX_SEEN_SESSIONS = 512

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


def _absolute_file_path(raw_path: str, cwd: str) -> str:
    try:
        path = os.path.expanduser(raw_path.strip())
        if not os.path.isabs(path):
            path = os.path.join(cwd, path)
        return os.path.normpath(path)
    except Exception:
        return ""


def _run_ctx(
    bin_path: str,
    args: list[str],
    payload: dict[str, Any],
    timeout: float,
) -> Optional[str]:
    """Run ctx directly (no shell). Any failure, timeout or nonzero exit is None."""
    try:
        data = json.dumps(payload, ensure_ascii=False).encode("utf-8")
        completed = subprocess.run(
            [bin_path, *args],
            input=data,
            stdout=subprocess.PIPE,
            stderr=subprocess.DEVNULL,
            timeout=timeout,
            check=False,
            shell=False,
            close_fds=True,
        )
        if completed.returncode != 0:
            return None
        out = completed.stdout or b""
        if not out or len(out) > MAX_OUTPUT_BYTES:
            return None
        return out.decode("utf-8")
    except Exception:
        return None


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


def _safe_repo_path(raw: str, repo: str) -> Optional[str]:
    """Return a normalized repo-local file path, or None when unsafe."""
    try:
        if not isinstance(raw, str):
            return None
        raw = raw.strip()
        if not raw or len(raw) > MAX_PATH_CHARS:
            return None
        if any(ord(ch) < 32 or ord(ch) == 127 for ch in raw):
            return None
        if "\\" in raw:
            return None
        if raw.startswith("/") or raw.startswith("~"):
            return None
        if os.path.isabs(raw):
            return None
        if re.match(r"^[A-Za-z]:", raw):
            return None
        parts = [p for p in raw.split("/") if p not in ("", ".")]
        if not parts or any(p == ".." for p in parts):
            return None
        repo_abs = os.path.abspath(repo)
        candidate = os.path.normpath(os.path.join(repo_abs, *parts))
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


def _extract_patch_paths(patch: str, repo: str) -> list[str]:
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
        safe = _safe_repo_path(match.group(2), repo)
        if not safe or safe in seen:
            continue
        seen.add(safe)
        paths.append(safe)
        if len(paths) >= MAX_PATCH_PATHS:
            break
    return paths


def _tool_file_paths(tool_name: str, args: dict[str, Any], repo: str) -> list[str]:
    """File paths to recall for: V4A patch headers or a direct path argument."""
    if tool_name == "patch":
        patch = args.get("patch")
        if isinstance(patch, str) and patch.strip():
            return _extract_patch_paths(patch, repo)
    raw_path = args.get("path")
    if not isinstance(raw_path, str) or not raw_path.strip():
        return []
    file_path = _absolute_file_path(raw_path, repo)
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
    seen_sessions: "OrderedDict[str, bool]" = OrderedDict()
    seen_lock = threading.Lock()

    def _mark_session(session: str) -> bool:
        """True when this session has not been seen yet (and record it)."""
        if not session:
            return True
        with seen_lock:
            if session in seen_sessions:
                return False
            seen_sessions[session] = True
            while len(seen_sessions) > MAX_SEEN_SESSIONS:
                seen_sessions.popitem(last=False)
            return True

    def _on_pre_llm_call(
        session_id: str = "",
        is_first_turn: bool = False,
        **_: Any,
    ) -> Optional[dict[str, str]]:
        try:
            if not is_first_turn:
                return None
            session = session_id if isinstance(session_id, str) else ""
            if not _mark_session(session):
                return None
            cwd = _session_cwd(ctx)
            if not cwd:
                return None
            bin_path = _resolve_ctx_bin(ctx)
            if not bin_path:
                return None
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
            if not text:
                return None
            text = _clip(text, MAX_INDEX_CHARS, "\n[... ctx haritasi kirpildi]")
            return {"context": text}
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
            bin_path = _resolve_ctx_bin(ctx)
            if not bin_path:
                return None
            paths = _tool_file_paths(tool_name, args, cwd)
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
            if mode == "json":
                return json.dumps(parsed, ensure_ascii=False)
            return parsed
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
