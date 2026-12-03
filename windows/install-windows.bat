@echo off
setlocal enabledelayedexpansion

echo ========================================
echo S-UI Next Windows Installer
echo ========================================

REM Check if running as Administrator
net session >nul 2>&1
if %errorLevel% neq 0 (
    echo Error: This script must be run as Administrator
    echo Right-click on this file and select "Run as administrator"
    pause
    exit /b 1
)

cd /d "%~dp0"
REM Set installation directory
set "INSTALL_DIR=C:\Program Files\s-ui-next"
set "SERVICE_NAME=s-ui-next"

echo Installing S-UI Next to: %INSTALL_DIR%

REM Create installation directory
if not exist "%INSTALL_DIR%" mkdir "%INSTALL_DIR%"
if not exist "%INSTALL_DIR%\db" mkdir "%INSTALL_DIR%\db"
if not exist "%INSTALL_DIR%\logs" mkdir "%INSTALL_DIR%\logs"
if not exist "%INSTALL_DIR%\cert" mkdir "%INSTALL_DIR%\cert"

REM Copy files
echo Copying files...
copy "sui.exe" "%INSTALL_DIR%\" >nul
if exist "libcronet.dll" copy "libcronet.dll" "%INSTALL_DIR%\" >nul
copy "s-ui-next-windows.xml" "%INSTALL_DIR%\" >nul
copy "s-ui-next-windows.bat" "%INSTALL_DIR%\" >nul

REM Check if WinSW is available
set "WINSW_PATH=%INSTALL_DIR%\winsw.exe"
set "WINSW_BIN=WinSW-x64.exe"
if /i "%PROCESSOR_ARCHITECTURE%"=="x86" set "WINSW_BIN=WinSW-x86.exe"
if not exist "%WINSW_PATH%" (
    echo Downloading WinSW (%WINSW_BIN%)...
    powershell -NoProfile -Command "[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12; Invoke-WebRequest -UseBasicParsing -Uri 'https://github.com/winsw/winsw/releases/download/v2.12.0/%WINSW_BIN%' -OutFile '%WINSW_PATH%'"
    if exist "%WINSW_PATH%" (
        echo WinSW downloaded successfully
    ) else (
        echo Warning: Failed to download WinSW. Service installation will be skipped.
        echo You can manually download WinSW from: https://github.com/winsw/winsw/releases
    )
)

REM Install Windows Service
if exist "%WINSW_PATH%" (
    echo Installing Windows Service...
    cd /d "%INSTALL_DIR%"
    copy "winsw.exe" "s-ui-next-service.exe" >nul
    copy "s-ui-next-windows.xml" "s-ui-next-service.xml" >nul
        
    REM Install service
    s-ui-next-service.exe install
    if %errorLevel% equ 0 (
        echo Service installed successfully
    ) else (
        echo Warning: Failed to install service. You can install it manually later.
    )
)

REM Run migration
echo Running database migration...
cd /d "%INSTALL_DIR%"
sui.exe migrate
if %errorLevel% equ 0 (
    echo Migration completed successfully
) else (
    echo Warning: Migration failed or database is new
)

REM Get network configuration
echo.
echo ========================================
echo Network Configuration
echo ========================================

REM Get local IP addresses
echo Available IP addresses:
for /f "tokens=2 delims=:" %%i in ('ipconfig ^| findstr /i "IPv4"') do (
    echo   %%i
)

REM Get panel configuration
echo.
set /p panel_port="Enter panel port (default: 2095): "
if "%panel_port%"=="" set "panel_port=2095"

set /p panel_path="Enter panel path (default: /app/): "
if "%panel_path%"=="" set "panel_path=/app/"

set /p sub_port="Enter subscription port (default: 2096): "
if "%sub_port%"=="" set "sub_port=2096"

set /p sub_path="Enter subscription path (default: /sub/): "
if "%sub_path%"=="" set "sub_path=/sub/"

REM Apply settings
echo.
echo Applying settings...
cd /d "%INSTALL_DIR%"
sui.exe setting -port %panel_port% -path "%panel_path%" -subPort %sub_port% -subPath "%sub_path%"

REM Get admin credentials
echo.
echo ========================================
echo Admin Configuration
echo ========================================

set /p admin_username="Enter admin username (default: admin): "
if "%admin_username%"=="" set "admin_username=admin"

REM Prompt for password and set admin credentials directly via PowerShell ProcessStartInfo so cmd.exe and PowerShell 5.1 never mangle special characters (!, ", \, %, ^, &)
echo Setting admin credentials...
powershell -NoProfile -Command "$q = [char]34; function Q($s) { $q + (($s -replace ('(\\*)' + $q), ('$1$1\' + $q)) -replace '(\\+)$', '$1$1') + $q }; $sec = Read-Host 'Enter admin password' -AsSecureString; $bstr = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($sec); try { $pw = [Runtime.InteropServices.Marshal]::PtrToStringAuto($bstr); if ([string]::IsNullOrEmpty($pw)) { Write-Error 'Error: Password cannot be empty'; exit 2 }; $psi = [Diagnostics.ProcessStartInfo]::new((Join-Path $env:INSTALL_DIR 'sui.exe'), ('admin -username ' + (Q $env:admin_username) + ' -password ' + (Q $pw))); $psi.UseShellExecute = $false; $p = [Diagnostics.Process]::Start($psi); $p.WaitForExit(); exit $p.ExitCode } finally { $pw = $null; [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($bstr) }"
if errorlevel 1 (
    echo Error: Failed to configure admin credentials
    pause
    exit /b 1
)

REM Start service
echo Starting S-UI Next service...
net start %SERVICE_NAME%
if %errorLevel% equ 0 (
    echo Service started successfully
) else (
    echo Warning: Failed to start service. You can start it manually later.
)

REM Create desktop shortcut
echo Creating desktop shortcut...
set "DESKTOP=%USERPROFILE%\Desktop"
if exist "%DESKTOP%" (
    powershell -Command "& {$WshShell = New-Object -comObject WScript.Shell; $Shortcut = $WshShell.CreateShortcut('%DESKTOP%\S-UI Next.lnk'); $Shortcut.TargetPath = '%INSTALL_DIR%\s-ui-next-windows.bat'; $Shortcut.WorkingDirectory = '%INSTALL_DIR%'; $Shortcut.Description = 'S-UI Next Control Panel'; $Shortcut.Save()}"
    echo Desktop shortcut created
)

REM Create Start Menu shortcut
echo Creating Start Menu shortcut...
set "START_MENU=%APPDATA%\Microsoft\Windows\Start Menu\Programs"
if exist "%START_MENU%" (
    if not exist "%START_MENU%\S-UI Next" mkdir "%START_MENU%\S-UI Next"
    powershell -Command "& {$WshShell = New-Object -comObject WScript.Shell; $Shortcut = $WshShell.CreateShortcut('%START_MENU%\S-UI Next\S-UI Next Control Panel.lnk'); $Shortcut.TargetPath = '%INSTALL_DIR%\s-ui-next-windows.bat'; $Shortcut.WorkingDirectory = '%INSTALL_DIR%'; $Shortcut.Description = 'S-UI Next Control Panel'; $Shortcut.Save()}"
    echo Start Menu shortcut created
)

REM Set restrictive permissions on sensitive directories (DB, logs, TLS keys) using locale-independent SIDs
echo Setting permissions...
icacls "%INSTALL_DIR%" /grant "*S-1-5-32-545:(OI)(CI)RX" /T >nul
icacls "%INSTALL_DIR%\db" /inheritance:r /grant:r "*S-1-5-18:(OI)(CI)F" "*S-1-5-32-544:(OI)(CI)F" /T >nul
icacls "%INSTALL_DIR%\logs" /inheritance:r /grant:r "*S-1-5-18:(OI)(CI)F" "*S-1-5-32-544:(OI)(CI)F" /T >nul
icacls "%INSTALL_DIR%\cert" /inheritance:r /grant:r "*S-1-5-18:(OI)(CI)F" "*S-1-5-32-544:(OI)(CI)F" /T >nul

REM Create environment variable
echo Setting environment variable...
setx SUI_HOME "%INSTALL_DIR%" /M >nul

REM Show final configuration
echo.
echo ========================================
echo Installation completed successfully!
echo ========================================
echo.
echo S-UI Next has been installed to: %INSTALL_DIR%
echo.
echo Configuration:
echo   Panel Port: %panel_port%
echo   Panel Path: %panel_path%
echo   Subscription Port: %sub_port%
echo   Subscription Path: %sub_path%
echo   Admin Username: %admin_username%
echo.
echo Access URLs:
for /f "tokens=2 delims=:" %%i in ('ipconfig ^| findstr /i "IPv4"') do (
    set "ip=%%i"
    set "ip=!ip: =!"
    echo   Panel: http://!ip!:%panel_port%%panel_path%
    echo   Subscription: http://!ip!:%sub_port%%sub_path%
)
echo.
echo Service name: %SERVICE_NAME%
echo.
echo Useful commands:
echo   net start %SERVICE_NAME%    - Start the service
echo   net stop %SERVICE_NAME%     - Stop the service
echo   sc query %SERVICE_NAME%     - Check service status
echo.
echo You can also use the desktop shortcut or Start Menu item.
echo.
pause
