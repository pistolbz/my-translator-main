@echo off
setlocal
rem Build MyTranslator_vX.X.exe vao thu muc ..\releases\ bang Go thuan (khong can CGO/Node). Can Go 1.23+.
cd /d "%~dp0"

set "VERSION=%~1"
if "%VERSION%"=="" (
    for /f "tokens=2 delims==" %%A in ('findstr /r /c:"appVersion *= *" updater.go') do (
        set "VERSION=%%~A"
    )
)
set "VERSION=%VERSION: =%"
set "VERSION=%VERSION:"=%"
if "%VERSION:~0,1%"=="v" set "VERSION=%VERSION:~1%"
if "%VERSION:~0,1%"=="V" set "VERSION=%VERSION:~1%"
if "%VERSION%"=="" set "VERSION=0.1.0"

set "OUT_DIR=%~dp0..\releases"
if not exist "%OUT_DIR%" mkdir "%OUT_DIR%"
set "OUT_FILE=%OUT_DIR%\MyTranslator_v%VERSION%.exe"

set CGO_ENABLED=0
go mod tidy
if errorlevel 1 exit /b %errorlevel%
go build -tags desktop,production -ldflags "-w -s -H windowsgui -X main.appVersion=%VERSION%" -o "%OUT_FILE%" .
if errorlevel 1 exit /b %errorlevel%
echo Da build thanh cong: %OUT_FILE%
