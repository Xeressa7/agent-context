#!/usr/bin/env python3
"""Thin Codex CLI hook bridge for the agent-context `ctx` CLI.

Contract verified against https://developers.openai.com/codex/hooks/:
- SessionStart receives one JSON object on stdin and can return JSON
  hookSpecificOutput.additionalContext; ctx hook index supplies the map.
- PostToolUse receives tool_name (apply_patch, matched as Edit|Write) and
  tool_input.command (the patch text); ctx hook recall supplies notes for
  each safe repo-local file path from real apply_patch headers.

No shell, no PATH lookup for ctx (only $HOME/.local/bin/ctx), no model calls,
no file writes, no logs and no raw session flush. Only session_id, cwd,
source and file paths are forwarded to ctx; user messages, patch/code,
tool_response and transcript_path never leave this process. Every failure
path is silent with exit code 0.
"""

from __future__ import annotations

import json
import os
import re
import subprocess
import sys
import time
from pathlib import Path
from typing import Any, Optional

INDEX_EVENT = "SessionStart"
RECALL_EVENT = "PostToolUse"
FILE_TOOL_NAMES = frozenset({"apply_patch", "Edit", "Write"})
START_SOURCES = frozenset({"startup", "resume", "clear", "compact", "fork"})

# Caps mirror the CLI envelope: the map is <= 9000 chars; recall is a short
# note list and never gets to dominate a tool result.
MAX_INDEX_CHARS = 9000
MAX_RECALL_CHARS = 4000
MAX_OUTPUT_BYTES = 200_000
MAX_STDIN_BYTES = 4 * 1024 * 1024

# Deliberately short: hooks sit on the tool path. The shared total budget
# stops a patch touching many files from multiplying the per-call timeout.
COMMAND_TIMEOUT = 5.0
TOTAL_BUDGET = 6.0

MAX_PATCH_PATHS = 8
MAX_PATH_CHARS = 512

BEGIN_PATCH = "*** Begin Patch"
END_PATCH = "*** End Patch"
PATCH_HEADER = re.compile(r"^\*\*\* (Add File|Update File|Delete File|Move to): (.*)$")


def _is_executable(path: Path) -> bool:
    try:
        return path.is_file() and os.access(str(path), os.X_OK)
    except OSError:
        return False


def _resolve_ctx_bin() -> Optional[str]:
    """Absolute executable only: $HOME/.local/bin/ctx; PATH is never used."""
    try:
        path = Path.home() / ".local" / "bin" / "ctx"
        if path.is_absolute() and _is_executable(path):
            return str(path)
    except Exception:
        pass
    return None


def _session_cwd(payload: dict[str, Any]) -> str:
    """The session's own directory, never the hook process cwd fallback."""
    try:
        cwd = payload.get("cwd")
        if not isinstance(cwd, str):
            return ""
        cwd = cwd.strip()
        if not cwd or not os.path.isabs(cwd) or not os.path.isdir(cwd):
            return ""
        return os.path.normpath(cwd)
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
        if timeout <= 0:
            return None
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


def _extract_patch_paths(command: str, repo: str) -> list[str]:
    """Real apply_patch headers inside a Begin/End block, deduped and bounded."""
    paths: list[str] = []
    seen: set[str] = set()
    in_patch = False
    for line in command.splitlines():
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


def handle_session_start(payload: dict[str, Any]) -> Optional[str]:
    try:
        repo = _session_cwd(payload)
        if not repo:
            return None
        bin_path = _resolve_ctx_bin()
        if not bin_path:
            return None
        session_id = payload.get("session_id")
        if not isinstance(session_id, str):
            session_id = ""
        source = payload.get("source")
        if not isinstance(source, str) or source not in START_SOURCES:
            source = ""
        ctx_payload = {
            "session_id": session_id,
            "cwd": repo,
            "source": source,
        }
        timeout = min(COMMAND_TIMEOUT, TOTAL_BUDGET)
        stdout = _run_ctx(
            bin_path,
            ["hook", "index", "--repo", repo],
            ctx_payload,
            timeout,
        )
        text = _envelope_context(stdout, INDEX_EVENT)
        if not text:
            return None
        return _clip(text, MAX_INDEX_CHARS, "\n[... ctx haritasi kirpildi]")
    except Exception:
        return None


def handle_post_tool_use(payload: dict[str, Any]) -> Optional[str]:
    try:
        if payload.get("tool_name") not in FILE_TOOL_NAMES:
            return None
        tool_input = payload.get("tool_input")
        if not isinstance(tool_input, dict):
            return None
        command = tool_input.get("command")
        if not isinstance(command, str) or not command.strip():
            return None
        repo = _session_cwd(payload)
        if not repo:
            return None
        bin_path = _resolve_ctx_bin()
        if not bin_path:
            return None
        paths = _extract_patch_paths(command, repo)
        if not paths:
            return None
        session_id = payload.get("session_id")
        if not isinstance(session_id, str):
            session_id = ""
        deadline = time.monotonic() + TOTAL_BUDGET
        parts: list[str] = []
        total = 0
        for path in paths:
            remaining = deadline - time.monotonic()
            if remaining <= 0.01:
                break
            timeout = min(COMMAND_TIMEOUT, remaining)
            ctx_payload = {
                "session_id": session_id,
                "cwd": repo,
                "tool_input": {"file_path": path},
            }
            stdout = _run_ctx(
                bin_path,
                ["hook", "recall", "--repo", repo],
                ctx_payload,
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
        return _clip("\n\n".join(parts), MAX_RECALL_CHARS, "\n[... ctx notu kirpildi]")
    except Exception:
        return None


def main() -> int:
    try:
        if sys.stdin.isatty():
            return 0
        raw = sys.stdin.buffer.read(MAX_STDIN_BYTES + 1)
        if not raw or len(raw) > MAX_STDIN_BYTES:
            return 0
        payload = json.loads(raw.decode("utf-8"))
        if not isinstance(payload, dict):
            return 0
        event = payload.get("hook_event_name")
        if event == INDEX_EVENT:
            text = handle_session_start(payload)
        elif event == RECALL_EVENT:
            text = handle_post_tool_use(payload)
        else:
            return 0
        if not text:
            return 0
        output = {
            "hookSpecificOutput": {
                "hookEventName": event,
                "additionalContext": text,
            }
        }
        line = (json.dumps(output, ensure_ascii=False) + "\n").encode("utf-8")
        sys.stdout.buffer.write(line)
        try:
            sys.stdout.buffer.flush()
        except Exception:
            pass
        return 0
    except BaseException:
        return 0


if __name__ == "__main__":
    raise SystemExit(main())
