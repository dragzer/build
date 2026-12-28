@echo off
title Dragz Deploy - local reset
rem Stop the local stack and remove its volumes via WSL bash (deploy/local/reset.sh).
pushd "%~dp0"
wsl bash ./reset.sh %*
set "RC=%ERRORLEVEL%"
popd
if not "%RC%"=="0" (
    echo.
    echo Failed ^(exit %RC%^). Press any key to close...
    pause >nul
)
exit /b %RC%
