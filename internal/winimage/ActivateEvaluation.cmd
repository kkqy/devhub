@echo off
setlocal
set "result=%SystemDrive%\DevHub\activation.txt"
schtasks.exe /Delete /TN DevHub-ActivateEvaluation /F || goto failed
powershell.exe -NoLogo -NoProfile -NonInteractive -Command ^
  "$ErrorActionPreference='Stop';" ^
  "function ReadEvaluation { Get-CimInstance -ClassName SoftwareLicensingProduct -Filter 'PartialProductKey IS NOT NULL' | Where-Object { $_.Name -in 'Windows(R), EnterpriseSEval edition','Windows(R), EnterpriseEval edition' } };" ^
  "$p=ReadEvaluation; if (!$p) { exit 1 };" ^
  "if ($p.LicenseStatus -ne 1) { Invoke-CimMethod -InputObject $p -MethodName Activate | Out-Null; $p=ReadEvaluation };" ^
  "if ($p.LicenseStatus -ne 1) { exit 1 }; exit 0"
if errorlevel 1 goto failed
>"%result%" echo done-activated
goto done
:failed
>"%result%" echo done-failed
:done
del "%~f0"
