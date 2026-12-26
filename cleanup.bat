@echo off
setlocal DisableDelayedExpansion
set "PEERFOLD_ACTION=maintain"
"%~dp0scripts\manage.bat" %*
