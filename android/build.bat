@echo off
setlocal
rem Build APK release va chep sang ..\releases\MyTranslator_vX.X.apk. Can JDK 17+ va Android SDK.
cd /d "%~dp0"

set "VERSION=%~1"
if "%VERSION%"=="" (
    for /f "tokens=2 delims==" %%A in ('findstr /r /c:"versionName *= *" app\build.gradle.kts') do (
        set "VERSION=%%~A"
    )
)
set "VERSION=%VERSION: =%"
set "VERSION=%VERSION:"=%"
if "%VERSION:~0,1%"=="v" set "VERSION=%VERSION:~1%"
if "%VERSION:~0,1%"=="V" set "VERSION=%VERSION:~1%"
if "%VERSION%"=="" set "VERSION=0.1.0"

call gradlew.bat assembleRelease
if errorlevel 1 exit /b %errorlevel%

set "SRC_APK=app\build\outputs\apk\release\app-release.apk"
if not exist "%SRC_APK%" (
    echo Khong tim thay file APK: %SRC_APK%
    exit /b 1
)

set "OUT_DIR=%~dp0..\releases"
if not exist "%OUT_DIR%" mkdir "%OUT_DIR%"
set "OUT_FILE=%OUT_DIR%\MyTranslator_v%VERSION%.apk"
copy /y "%SRC_APK%" "%OUT_FILE%" >nul
if errorlevel 1 exit /b %errorlevel%
echo Da build thanh cong: %OUT_FILE%
