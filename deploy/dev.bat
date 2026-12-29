@echo off
setlocal EnableDelayedExpansion
title Dragz - dev (Windows air + Vite)
rem Everything below runs as a Windows host process (scripts\dev.ps1): infra
rem start, migrations, plugin enabling and host-config rendering. Only the
rem postgres/redis containers themselves live in WSL Docker (the Docker Engine
rem is there); dev.ps1 shells into `wsl docker` for those calls only.
rem admin-api and jobs-runner run natively on Windows under air plus the
rem Vite dev server: WorkBuddy / IDE edits on the Windows tree are watched directly.
rem
rem   dev.bat                          auto-assemble all sibling plugin repos
rem                                    (system/server + notice/server + member/server ...)
rem                                    and restart air + Vite; devsync mirrors edits
rem                                    in system/server, system/admin/src and the
rem                                    plugin server trees into staging live (assemble-
rem                                    patched files still need a dev.bat re-run)
rem   dev.bat --raw                    use the sibling system checkout only (no staging)
rem   dev.bat --edition full           assemble the plugins listed in editions/<name>.yaml
rem   dev.bat --plugins notice,member  assemble the listed plugins
rem   dev.bat --down                   stop frontend, Go processes and Docker infra
rem   dev.bat --no-migrate             skip DB migrations when starting infra
rem
rem Assembled trees live in build\.dev-staging\ and are gitignored; their plugins
rem are marked enabled in sys_plugin so RunStartup applies their migrations,
rem menus, tenant settings and scheduled-job seeds.
rem Press Ctrl+C in a console window to stop that service only.
set "BUILD_DIR="
for %%I in ("%~dp0..") do set "BUILD_DIR=%%~fI"
set "ROOT_DIR="
for %%I in ("%~dp0..\..") do set "ROOT_DIR=%%~fI"
set "EDITION="
set "PLUGINS="
set "RAW=0"
set "PASS_ARGS="

if /i "%~1"==":air" goto :air
if /i "%~1"==":vite" goto :vite
if /i "%~1"=="--down" goto :down

:parse
if "%~1"=="" goto :parse_done
if /i "%~1"=="--edition" (
    set "EDITION=%~2"
    shift
    shift
    goto :parse
)
if /i "%~1"=="--plugins" (
    set "PLUGINS=%~2"
    shift
    shift
    goto :parse
)
if /i "%~1"=="--raw" (
    set "RAW=1"
    shift
    goto :parse
)
set "PASS_ARGS=!PASS_ARGS! %~1"
shift
goto :parse

:parse_done
if defined EDITION (
    if not exist "%BUILD_DIR%\editions\%EDITION%.yaml" (
        echo Unknown edition: %EDITION%
        set "RC=1"
        goto :fail
    )
    for /f "usebackq tokens=1,2,3 delims=: " %%A in ("%BUILD_DIR%\editions\%EDITION%.yaml") do (
        if "%%A"=="-" if "%%B"=="id" (
            if defined PLUGINS (
                set "PLUGINS=!PLUGINS!,%%C"
            ) else (
                set "PLUGINS=%%C"
            )
        )
    )
)

rem Default: discover every sibling plugin repo (manifest.json at its root).
if "!RAW!"=="0" if not defined EDITION if not defined PLUGINS (
    for /d %%D in ("%ROOT_DIR%\*") do (
        if /i not "%%~nxD"=="system" if /i not "%%~nxD"=="build" (
            if exist "%%D\manifest.json" (
                if defined PLUGINS (
                    set "PLUGINS=!PLUGINS!,%%~nxD"
                ) else (
                    set "PLUGINS=%%~nxD"
                )
            )
        )
    )
)

rem Stop the previous air / Vite windows before rebuilding the staging tree
rem (dzb staging -force replaces files that air may still be watching).
call :stop_host

if defined PLUGINS (
    set "STAGE_NAME=!PLUGINS:,=-!"
    set "STAGING=%BUILD_DIR%\.dev-staging\!STAGE_NAME!"
    set "DZB=%BUILD_DIR%\bin\dzb.exe"
    if not exist "!DZB!" (
        echo Building dzb ...
        if not exist "%BUILD_DIR%\bin" mkdir "%BUILD_DIR%\bin"
        pushd "%BUILD_DIR%" && go build -o "!DZB!" ./cmd/dzb
        popd
        if not exist "!DZB!" (
            set "RC=1"
            goto :fail
        )
    )
    echo Assembling plugins into !STAGING! ...
    "!DZB!" staging -system "%ROOT_DIR%\system" -workspace "!STAGING!" -build-dir "%BUILD_DIR%" -force
    if errorlevel 1 (
        set "RC=1"
        goto :fail
    )
    for %%P in (!PLUGINS!) do (
        if exist "%ROOT_DIR%\%%P" (
            "!DZB!" assemble -workspace "!STAGING!" -dir "%ROOT_DIR%\%%P" -force
        ) else (
            "!DZB!" assemble -workspace "!STAGING!" -repo "dragzer/%%P" -force
        )
        if errorlevel 1 (
            set "RC=1"
            goto :fail
        )
    )
    "!DZB!" settle -workspace "!STAGING!"
    if errorlevel 1 (
        set "RC=1"
        goto :fail
    )
    set "STACK_WIN=!STAGING!"
    > "%~dp0.dev-enabled-plugins" echo !PLUGINS!
    set "DEVSYNC_PLUGINS=!PLUGINS!"
) else (
    if exist "%~dp0.dev-enabled-plugins" del /q "%~dp0.dev-enabled-plugins" >nul 2>&1
    set "STACK_WIN=%ROOT_DIR%\system"
    set "DEVSYNC_PLUGINS="
)

rem Windows-host orchestration (dev.ps1); the POSIX stack path is derived
rem inside dev.ps1 only where a docker call needs it.
set "STACK_ROOT=!STACK_WIN!"
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0scripts\dev.ps1" !PASS_ARGS!
set "RC=%ERRORLEVEL%"
set "STACK_ROOT="
if not "%RC%"=="0" goto :fail

set "PATH=%USERPROFILE%\go\bin;%PATH%"
where air >nul 2>&1
if errorlevel 1 (
    echo Installing air v1.61.7 ...
    go install github.com/air-verse/air@v1.61.7
    if errorlevel 1 (
        set "RC=1"
        goto :fail
    )
)

set "CGO_ENABLED=0"
if defined DEVSYNC_PLUGINS (
    set "DEVSYNC=%BUILD_DIR%\bin\devsync.exe"
    if not exist "!DEVSYNC!" (
        echo Building devsync ...
        pushd "%BUILD_DIR%" && go build -o "!DEVSYNC!" ./cmd/devsync
        popd
        if not exist "!DEVSYNC!" (
            set "RC=1"
            goto :fail
        )
    )
    start "Dragz devsync (source watcher)" /D "%BUILD_DIR%" "!DEVSYNC!" -root "%ROOT_DIR%" -staging "!STACK_WIN!" -plugins "!DEVSYNC_PLUGINS!"
)
echo Starting admin-api, jobs-runner ^(air^) and admin ^(Vite^)...
start "Dragz admin-api (air)" /D "!STACK_WIN!\server" "%~f0" :air admin-api
start "Dragz jobs-runner (air)" /D "!STACK_WIN!\server" "%~f0" :air jobs-runner
start "Dragz admin (Vite)" /D "!STACK_WIN!\admin" "%~f0" :vite
echo.
echo stack root -^> !STACK_WIN!
echo admin-api   -^> http://127.0.0.1:5280/api/ready
echo jobs-runner -^> http://127.0.0.1:8890/api/ready
echo frontend    -^> http://127.0.0.1:5279   ^(/api proxied to 5280^)
echo stop        -^> dev.bat --down
exit /b 0

:stop_host
taskkill /IM devsync.exe /F >nul 2>&1
taskkill /IM admin-api.exe /F >nul 2>&1
taskkill /IM jobs-runner.exe /F >nul 2>&1
rem Stop only our air instances (identified by the air.win.*.toml config path).
powershell -NoProfile -Command "Get-CimInstance Win32_Process -Filter \"Name='air.exe'\" | Where-Object { $_.CommandLine -like '*air.win.*.toml*' } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }"
rem Stop only this project's Vite node processes, never other node.exe.
for /f "tokens=5" %%P in ('netstat -ano ^| findstr ":5279" ^| findstr "LISTENING"') do taskkill /PID %%P /F >nul 2>&1
powershell -NoProfile -Command "Get-CimInstance Win32_Process -Filter \"Name='node.exe'\" | Where-Object { $_.CommandLine -like '*vite*' -and ($_.CommandLine -like '*%ROOT_DIR%\system\admin*' -or $_.CommandLine -like '*%BUILD_DIR%\.dev-staging\*') } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }"
exit /b 0

:air
set "SVC=%~2"
if /i "%SVC%"=="admin-api" (
    air -c "%~dp0dev\air.win.admin-api.toml"
) else (
    air -c "%~dp0dev\air.win.jobs-runner.toml"
)
set "RC=%ERRORLEVEL%"
echo.
echo %SVC% air exited (exit !RC!). Press any key to close...
pause >nul
exit /b !RC!

:vite
pushd "%CD%"
where pnpm >nul 2>&1
if errorlevel 1 (
    echo Installing pnpm 12 via corepack ...
    corepack enable
    corepack prepare pnpm@12 --activate
    if errorlevel 1 (
        set "RC=1"
        popd
        goto :vite_fail
    )
)
if not exist "node_modules" (
    pnpm install --frozen-lockfile
    if errorlevel 1 (
        set "RC=1"
        popd
        goto :vite_fail
    )
)
pnpm dev
set "RC=!ERRORLEVEL!"
popd
if not "!RC!"=="0" goto :vite_fail
echo.
echo Vite exited (exit !RC!). Press any key to close...
pause >nul
exit /b !RC!

:vite_fail
echo.
echo Vite exited (exit !RC!). Press any key to close...
pause >nul
exit /b !RC!

:down
call :stop_host
if exist "%ROOT_DIR%\system\server\.dev-local" rmdir /s /q "%ROOT_DIR%\system\server\.dev-local" >nul 2>&1
for /d %%S in ("%BUILD_DIR%\.dev-staging\*") do (
    if exist "%%S\server\.dev-local" rmdir /s /q "%%S\server\.dev-local" >nul 2>&1
)
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0scripts\dev.ps1" --down
set "RC=%ERRORLEVEL%"
if not "%RC%"=="0" goto :fail
echo Dev stack stopped ^(infra, air and Vite^).
exit /b 0

:fail
echo.
echo Failed ^(exit !RC!^). Press any key to close...
pause >nul
exit /b !RC!
