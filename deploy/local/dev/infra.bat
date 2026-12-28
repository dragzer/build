@echo off
title Dragz Deploy - dev infra
rem Start/stop local postgres + redis via WSL bash (deploy/local/dev/infra.sh).
rem Optional: set WORKSPACE_DIR to a WSL path (defaults to sibling ../system).
pushd "%~dp0"
wsl bash ./infra.sh %*
set "RC=%ERRORLEVEL%"
popd
if not "%RC%"=="0" (
    echo.
    echo Failed ^(exit %RC%^). Press any key to close...
    pause >nul
)
exit /b %RC%
