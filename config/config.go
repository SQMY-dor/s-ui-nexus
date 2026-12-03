package config

import (
	_ "embed"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

//go:embed version
var version string

//go:embed name
var name string

type LogLevel string

const (
	Debug LogLevel = "debug"
	Info  LogLevel = "info"
	Warn  LogLevel = "warn"
	Error LogLevel = "error"
)

func GetVersion() string {
	return strings.TrimSpace(version)
}

func GetName() string {
	return strings.TrimSpace(name)
}

func GetLogLevel() LogLevel {
	if IsDebug() {
		return Debug
	}
	logLevel := strings.ToLower(strings.TrimSpace(os.Getenv("SUI_LOG_LEVEL")))
	switch LogLevel(logLevel) {
	case Debug, Info, Warn, Error:
		return LogLevel(logLevel)
	default:
		return Info
	}
}

func IsDebug() bool {
	return os.Getenv("SUI_DEBUG") == "true"
}

func GetDBFolderPath() string {
	dbFolderPath := os.Getenv("SUI_DB_FOLDER")
	if dbFolderPath == "" {
		exePath, err := os.Executable()
		if err != nil {
			exePath = os.Args[0]
		}
		dir, err := filepath.Abs(filepath.Dir(exePath))
		if err != nil {
			// Cross-platform fallback path
			if runtime.GOOS == "windows" {
				return "C:\\Program Files\\s-ui-next\\db"
			}
			return "/usr/local/s-ui-next/db"
		}
		dbFolderPath = filepath.Join(dir, "db")
	}
	return dbFolderPath
}

func GetDBPath() string {
	dbFolder := GetDBFolderPath()
	dbPath := filepath.Join(dbFolder, GetName()+".db")
	if _, err := os.Stat(dbPath); err == nil {
		return dbPath
	}
	legacyPath := filepath.Join(dbFolder, "s-ui.db")
	if GetName() != "s-ui" {
		if _, err := os.Stat(legacyPath); err == nil {
			return legacyPath
		}
	}
	return dbPath
}
