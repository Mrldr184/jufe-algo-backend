package data

import (
	"cwxu-algo/app/common/conf"
	gorm2 "cwxu-algo/app/common/data/gorm"
	redis2 "cwxu-algo/app/common/data/redis"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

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

// NewData 打开单库 algo 的 GORM 连接与 Redis 连接。
//
// 第 1A 批起迁移由 cmd/server 统一调用 migrate.RunUp(ctx, sqlDB, migrations.FS) 执行一次，
// 模块内部不再各自跑迁移，也不再有第二个数据库连接。
func NewData(c *conf.Data) (*Data, func(), error) {
	db := gorm2.InitGorm(c)
	sqlDB, err := db.DB()
	if err != nil {
		return nil, nil, err
	}
	rdb := redis2.InitRedis(c)

	cleanup := func() {
		log.Info("closing the data resources")
		_ = sqlDB.Close()
		_ = rdb.Close()
	}
	return &Data{DB: db, RDB: rdb}, cleanup, nil
}
