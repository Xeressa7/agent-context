@echo off
REM ctx - agent context tool (Windows cmd/PowerShell wrapper)
REM
REM Single entry point: the caller does not know which implementation runs.
REM The live install (ctx install; it updates itself) comes first; without one,
REM or with CTX_DEV=1, the checkout's own bin/ctx.exe runs.
REM
REM ASCII ONLY, DELIBERATELY. cmd reads a .bat file in the OEM codepage, not
REM UTF-8; a typographic dash or a Turkish letter in a REM line gets decoded
REM into something cmd tries to EXECUTE ("'context' is not recognized ..." on
REM every single call). Same trap as the .ps1 one already recorded in memory.
REM Turkish belongs in bin/ctx (sh) and the docs, never here.
setlocal
set "CTX_EXE=%~dp0ctx.exe"
set "LIVE_BASE=%XDG_DATA_HOME%"
if not defined XDG_DATA_HOME set "LIVE_BASE=%USERPROFILE%\.local\share"
set "LIVE_EXE=%LIVE_BASE%\agent-memory\bin\ctx.exe"
if not "%CTX_DEV%"=="1" if exist "%LIVE_EXE%" set "CTX_EXE=%LIVE_EXE%"

if not exist "%CTX_EXE%" (
  echo HATA: ctx.exe bulunamadi ^(go build -o bin/ctx.exe ./go/cmd/ctx^). 1>&2
  exit /b 127
)

"%CTX_EXE%" %*
exit /b %errorlevel%
