@echo off
setlocal enabledelayedexpansion

echo Building S-UI Next for Windows...

cd /d "%~dp0\.."

REM Check if Go is installed
go version >nul 2>&1
if errorlevel 1 (
    echo Error: Go is not installed or not in PATH
    echo Please install Go from https://golang.org/dl/
    pause
    exit /b 1
)

REM Check if Node.js is installed
node --version >nul 2>&1
if errorlevel 1 (
    echo Error: Node.js is not installed or not in PATH
    echo Please install Node.js from https://nodejs.org/
    pause
    exit /b 1
)

echo Building frontend...
cd frontend
call npm ci
if errorlevel 1 (
    echo Error: Failed to install frontend dependencies
    pause
    exit /b 1
)

call npm run build
if errorlevel 1 (
    echo Error: Failed to build frontend
    pause
    exit /b 1
)

cd ..

echo Creating web/html directory...
if not exist "web\html" mkdir "web\html"

echo Copying frontend build files...
xcopy "frontend\dist\*" "web\html\" /E /Y /Q

echo Building backend...
set CGO_ENABLED=1
set GOOS=windows
set GOARCH=amd64

go build -ldflags="-w -s -checklinkname=0" -tags "with_quic,with_grpc,with_utls,with_acme,with_gvisor,badlinkname,tfogo_checklinkname0,with_tailscale" -o sui.exe main.go
if errorlevel 1 (
    echo Error: Failed to build backend. Ensure a MinGW-w64 C compiler ^(gcc^) is installed and in PATH because SQLite requires CGO_ENABLED=1.
    pause
    exit /b 1
)
echo Built with CGO

echo Build completed successfully!
echo Output: sui.exe
pause
