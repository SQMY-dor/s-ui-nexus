package database

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/felixbennettio/s-ui-next/config"
	"github.com/felixbennettio/s-ui-next/database/model"
	"golang.org/x/crypto/bcrypt"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var (
	dbMu sync.RWMutex
	db   *gorm.DB
)

func initUser() error {
	var count int64
	err := db.Model(&model.User{}).Count(&count).Error
	if err != nil {
		return err
	}
	if count == 0 {
		username := strings.TrimSpace(os.Getenv("SUI_ADMIN_USER"))
		if username == "" {
			username = "admin"
		}
		rawPassword := os.Getenv("SUI_ADMIN_PASS")
		if rawPassword == "" {
			rawPassword = "admin"
		}
		password, err := bcrypt.GenerateFromPassword([]byte(rawPassword), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		user := &model.User{
			Username: username,
			Password: string(password),
		}
		return db.Create(user).Error
	}
	return nil
}

func OpenDB(dbPath string) error {
	dbMu.Lock()
	defer dbMu.Unlock()
	return openDBLocked(dbPath)
}

func openDBLocked(dbPath string) error {
	dir := filepath.Dir(dbPath)
	err := os.MkdirAll(dir, 0o750)
	if err != nil {
		return err
	}

	var gormLogger logger.Interface

	if config.IsDebug() {
		gormLogger = logger.Default
	} else {
		gormLogger = logger.Discard
	}

	c := &gorm.Config{
		Logger: gormLogger,
	}
	sep := "?"
	if strings.Contains(dbPath, "?") {
		sep = "&"
	}
	// _cache_size=-200 caps each connection's page cache at ~200 KiB
	// (default is ~2 MiB), reducing memory amplification if a connection
	// escapes the pool.
	dsn := dbPath + sep + "_busy_timeout=10000&_journal_mode=WAL&_cache_size=-200&_txlock=immediate"
	openedDB, err := gorm.Open(sqlite.Open(dsn), c)
	if err != nil {
		return err
	}

	sqlDB, err := openedDB.DB()
	if err != nil {
		return err
	}
	sqlDB.SetMaxOpenConns(25)
	sqlDB.SetMaxIdleConns(2)
	sqlDB.SetConnMaxLifetime(time.Hour)
	sqlDB.SetConnMaxIdleTime(5 * time.Minute)

	if config.IsDebug() {
		openedDB = openedDB.Debug()
	}
	db = openedDB
	return nil
}

func InitDB(dbPath string) error {
	dbMu.Lock()
	defer dbMu.Unlock()
	return initDBLocked(dbPath)
}

func initDBLocked(dbPath string) error {
	err := openDBLocked(dbPath)
	if err != nil {
		return err
	}

	// Default Outbounds
	if !db.Migrator().HasTable(&model.Outbound{}) {
		if err = db.Migrator().CreateTable(&model.Outbound{}); err != nil {
			return err
		}
		defaultOutbound := []model.Outbound{
			{Type: "direct", Tag: "direct", Options: json.RawMessage(`{}`)},
		}
		if err = db.Create(&defaultOutbound).Error; err != nil {
			return err
		}
	}

	// Per-inbound traffic cap (ported from shenaba/2s-ui): decided before
	// AutoMigrate adds the counter columns.
	seedTraffic := needsInboundTrafficSeed(db)

	err = db.AutoMigrate(
		&model.Setting{},
		&model.Tls{},
		&model.Inbound{},
		&model.Outbound{},
		&model.Service{},
		&model.Endpoint{},
		&model.ManagedRouteRule{},
		&model.User{},
		&model.PasskeyCredential{},
		&model.Tokens{},
		&model.Stats{},
		&model.Client{},
		&model.Changes{},
		&model.Node{},
	)
	if err != nil {
		return err
	}
	// auto-https (ported from shenaba/2s-ui): certs table
	if err = migrateCertTables(db); err != nil {
		return err
	}
	// Per-inbound traffic cap: seed the new up/down counters from the stats
	// history, once (the columns' absence was the marker).
	if seedTraffic {
		if err = seedInboundTraffic(db); err != nil {
			return err
		}
	}
	err = initUser()
	if err != nil {
		return err
	}

	return nil
}

func GetDB() *gorm.DB {
	dbMu.RLock()
	defer dbMu.RUnlock()
	return db
}

func IsNotFound(err error) bool {
	return err == gorm.ErrRecordNotFound
}
