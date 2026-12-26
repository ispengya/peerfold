@echo off
setlocal DisableDelayedExpansion
chcp 65001 >nul
"%~dp0peerfold-manage.exe" install --bundle "%~dp0." --pause %*
exit /b %errorlevel%
