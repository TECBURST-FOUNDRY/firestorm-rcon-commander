@echo off
title Firestorm RCON Commander
cd /d "%~dp0"
echo Starting the commander for phone access...
rcon-commander.exe -lan
echo.
echo The commander has stopped.
pause
