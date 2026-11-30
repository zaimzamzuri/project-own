@echo off
rem Builds OwnDesktop.exe (Project OWN Desktop) with the C# compiler that ships
rem with Windows (.NET Framework 4). No SDK needed. Close the app first.
rem The program is written to %TEMP% first and copied here, because Windows
rem Security may block new programs from writing into Documents.
cd /d "%~dp0"
set CSC=%WINDIR%\Microsoft.NET\Framework64\v4.0.30319\csc.exe
if not exist "%CSC%" set CSC=%WINDIR%\Microsoft.NET\Framework\v4.0.30319\csc.exe
set REFS=/r:System.dll /r:System.Core.dll /r:System.Drawing.dll /r:System.Windows.Forms.dll
set OUT=%TEMP%\OwnDesktop-build.exe
if not exist app.ico (
  "%CSC%" /nologo /target:winexe /optimize+ /out:"%OUT%" %REFS% OwnDesktop.cs || goto failed
  "%OUT%" --make-icon "%TEMP%\OwnDesktop-app.ico"
  copy /y "%TEMP%\OwnDesktop-app.ico" "%~dp0app.ico" >nul
)
"%CSC%" /nologo /target:winexe /optimize+ /out:"%OUT%" /win32icon:app.ico %REFS% OwnDesktop.cs || goto failed
copy /y "%OUT%" "%~dp0OwnDesktop.exe" >nul || goto failed
echo Built OwnDesktop.exe
exit /b 0
:failed
echo Build failed.
exit /b 1
