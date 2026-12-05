package gorm

import (
	"time"

	"jufe-algo/app/common/conf"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// 单进程模块化单体（第 1A 批）全站只保留一套连接池：
// 25 个连接远低于 PostgreSQL max_connections=60，同时给运维留足人工排障余量。
const (
	maxOpenConns    = 25
	maxIdleConns    = 8
	connMaxLifetime = 30 * time.Minute
	connMaxIdleTime = 5 * time.Minute
)

// InitGorm 初始化单库（algo）GORM 连接，并显式配置底层 *sql.DB 连接池。
//
// 第 1A 批起 user / core_data 两个模块共用同一个 PostgreSQL 库与同一套连接池，
// 本函数只应被 cmd/server 调用一次，得到的 *gorm.DB 注入各模块。
func InitGorm(conf *conf.Data) *gorm.DB {
	var db *gorm.DB
	var err error
	switch conf.Database.Driver {
	case "postgres":
		db, err = gorm.Open(postgres.Open(conf.Database.Source))
		if err != nil {
			panic("数据库：postgres数据库连接失败" + err.Error())
		}
	}
	if db == nil {
		panic("数据库：数据库连接失败")
	}

	sqlDB, err := db.DB()
	if err != nil {
		panic("数据库：获取底层连接失败" + err.Error())
	}
	// 显式限制连接池，避免高并发下打满 PostgreSQL max_connections。
	sqlDB.SetMaxOpenConns(maxOpenConns)
	sqlDB.SetMaxIdleConns(maxIdleConns)
	sqlDB.SetConnMaxLifetime(connMaxLifetime)
	sqlDB.SetConnMaxIdleTime(connMaxIdleTime)

	return db
}
