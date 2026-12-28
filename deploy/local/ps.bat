@echo off
title Dragz Deploy - local ps
rem Show local stack status via WSL bash (deploy/local/ps.sh).
pushd "%~dp0"
wsl bash ./ps.sh %*
set "RC=%ERRORLEVEL%"
popd
if not "%RC%"=="0" (
    echo.
    echo Failed ^(exit %RC%^). Press any key to close...
    pause >nul
)
exit /b %RC%
