package data

import (
	"cwxu-algo/app/common/conf"
	gorm2 "cwxu-algo/app/common/data/gorm"
	"cwxu-algo/app/common/data/migrate"
	redis2 "cwxu-algo/app/common/data/redis"
	"cwxu-algo/app/core_data/internal/data/migrations"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/google/wire"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// ProviderSet is data providers.
var ProviderSet = wire.NewSet(NewData, NewDataDB, NewDataRDB)

// NewDataDB 从 Data 中提取 DB
func NewDataDB(data *Data) *gorm.DB {
	return data.DB
}

// NewDataRDB 从 Data 中提取 RDB
func NewDataRDB(data *Data) *redis.Client {
	return data.RDB
}

// Data .
type Data struct {
	DB  *gorm.DB
	RDB *redis.Client
}

// NewData .
func NewData(c *conf.Data) (*Data, func(), error) {
	db := gorm2.InitGorm(c)
	sqlDB, err := db.DB()
	if err != nil {
		return nil, nil, err
	}
	if err := migrate.RunUp(sqlDB, migrations.FS); err != nil {
		_ = sqlDB.Close()
		return nil, nil, err
	}
	rdb := redis2.InitRedis(c)

	cleanup := func() {
		log.Info("closing the data resources")
		_ = sqlDB.Close()
	}
	return &Data{DB: db, RDB: rdb}, cleanup, nil
}
