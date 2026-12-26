@echo off
setlocal DisableDelayedExpansion
chcp 65001 >nul
set "peerfold_bootstrap_pause=1"
:scan
if "%~1"=="" goto scanned
if /i "%~1"=="--no-pause" set "peerfold_bootstrap_pause="
shift /1
goto scan
:scanned
set "peerfold_action=%PEERFOLD_ACTION%"
set "PEERFOLD_PAUSE=1"
set "peerfold_attempts=0"
:temporary
set /a peerfold_attempts+=1 >nul
if %peerfold_attempts% gtr 10 goto failed_temp
set "peerfold_temp=%TEMP%\peerfold-manage-%RANDOM%-%RANDOM%"
mkdir "%peerfold_temp%" >nul 2>nul
if errorlevel 1 goto temporary
set "peerfold_installed=%LOCALAPPDATA%\Programs\Peerfold\peerfold-manage.exe"
if not defined LOCALAPPDATA set "peerfold_installed=%USERPROFILE%\AppData\Local\Programs\Peerfold\peerfold-manage.exe"
if not "%peerfold_action%"=="maintain" goto build
if not exist "%peerfold_installed%" goto build
copy /b "%peerfold_installed%" "%peerfold_temp%\peerfold-manage.exe" >nul
if errorlevel 1 goto failed
"%peerfold_temp%\peerfold-manage.exe" maintain %*
set "peerfold_exit=%errorlevel%"
set "peerfold_bootstrap_pause="
goto finish
:build
where go >nul 2>nul
if errorlevel 1 goto missing_go
pushd "%~dp0.."
if errorlevel 1 goto failed
set "CGO_ENABLED=0"
set "GOFLAGS="
set "GOOS="
set "GOARCH="
go build -o "%peerfold_temp%\peerfold-manage.exe" ./tools/manage
set "peerfold_exit=%errorlevel%"
if not "%peerfold_exit%"=="0" goto build_failed
"%peerfold_temp%\peerfold-manage.exe" %peerfold_action% %* --source "%CD%"
set "peerfold_exit=%errorlevel%"
set "peerfold_bootstrap_pause="
popd
goto finish
:build_failed
popd
echo Could not build the management tool. Check the Go version required by go.mod.
goto finish
:missing_go
echo Go is required for source installation. Install it from https://go.dev/dl/
echo Then reopen this window and run setup.bat again.
set "peerfold_exit=3"
goto finish
:failed_temp
echo Cannot create the temporary management directory.
if defined peerfold_bootstrap_pause pause
exit /b 1
:failed
echo Could not prepare the management tool.
set "peerfold_exit=1"
:finish
if exist "%peerfold_temp%\peerfold-manage.exe" del /q "%peerfold_temp%\peerfold-manage.exe" >nul 2>nul
if exist "%peerfold_temp%" rmdir "%peerfold_temp%" >nul 2>nul
if defined peerfold_bootstrap_pause pause
exit /b %peerfold_exit%
