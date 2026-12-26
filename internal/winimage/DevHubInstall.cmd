@echo off
setlocal
set "homeDir=%SystemDrive%\DevHub"
if not exist "%homeDir%" mkdir "%homeDir%"
copy /Y "%~dp0devhub-worker.exe" "%homeDir%\devhub-worker.exe" || exit /b 1
copy /Y "%~dp0StartWorker.cmd" "%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup\DevHub Worker.cmd" || exit /b 1
netsh advfirewall firewall add rule name="DevHub Worker" dir=in action=allow program="%homeDir%\devhub-worker.exe" protocol=TCP localport=17671 profile=any
powercfg /change standby-timeout-ac 0
powercfg /change monitor-timeout-ac 0
if exist "%~dp0ActivateEvaluation.cmd" (
  copy /Y "%~dp0ActivateEvaluation.cmd" "%SystemRoot%\DevHubActivateEvaluation.cmd" && schtasks.exe /Create /TN DevHub-ActivateEvaluation /SC ONLOGON /RL HIGHEST /IT /TR "%SystemRoot%\DevHubActivateEvaluation.cmd" /F
  if errorlevel 1 >"%homeDir%\activation.txt" echo done-failed
)
call "%~dp0StartWorker.cmd"
