@echo off
title Dragz Deploy - local logs
rem Tail logs from the local stack via WSL bash (deploy/local/logs.sh).
pushd "%~dp0"
wsl bash ./logs.sh %*
set "RC=%ERRORLEVEL%"
popd
if not "%RC%"=="0" (
    echo.
    echo Failed ^(exit %RC%^). Press any key to close...
    pause >nul
)
exit /b %RC%
