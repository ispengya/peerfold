@echo off
setlocal DisableDelayedExpansion
set "PEERFOLD_ACTION=install"
"%~dp0scripts\manage.bat" %*
