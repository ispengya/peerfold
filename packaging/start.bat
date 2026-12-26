@echo off
setlocal DisableDelayedExpansion
chcp 65001 >nul
"%~dp0peerfold.exe"
if errorlevel 1 pause
exit /b %errorlevel%
