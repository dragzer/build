@echo off
title Dragz Deploy - local up
rem Start the local stack via WSL bash (deploy/local/up.sh).
rem Optional: set WORKSPACE_DIR to a WSL path (defaults to sibling ../system).
pushd "%~dp0"
wsl bash ./up.sh %*
set "RC=%ERRORLEVEL%"
popd
if not "%RC%"=="0" (
    echo.
    echo Failed ^(exit %RC%^). Press any key to close...
    pause >nul
)
exit /b %RC%
