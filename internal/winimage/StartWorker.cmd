@echo off
cd /d "%SystemDrive%\DevHub"
start "DevHub Worker" /min "%SystemDrive%\DevHub\devhub-worker.exe" guest
