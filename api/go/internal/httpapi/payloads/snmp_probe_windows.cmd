@echo off
setlocal EnableExtensions
set "PROBE="
if exist "%ProgramFiles%\TacticalAgent\qdt-snmp-probe.exe" set "PROBE=%ProgramFiles%\TacticalAgent\qdt-snmp-probe.exe"
if not defined PROBE if exist "%ProgramFiles(x86)%\TacticalAgent\qdt-snmp-probe.exe" set "PROBE=%ProgramFiles(x86)%\TacticalAgent\qdt-snmp-probe.exe"
if not defined PROBE (
  echo native SNMP binary unavailable
  exit /b 1
)
"%PROBE%" %*
exit /b %ERRORLEVEL%
