@echo off
title Dragz Deploy - local down
rem Stop the local stack via WSL bash (deploy/local/down.sh).
pushd "%~dp0"
wsl bash ./down.sh %*
set "RC=%ERRORLEVEL%"
popd
if not "%RC%"=="0" (
    echo.
    echo Failed ^(exit %RC%^). Press any key to close...
    pause >nul
)
exit /b %RC%
