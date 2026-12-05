package data

import (
	"jufe-algo/app/common/conf"
	redis2 "jufe-algo/app/common/data/redis"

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

// NewData .
func NewData(c *conf.Data) (*Data, func(), error) {
	data := &Data{RDB: redis2.InitRedis(c)}
	//migrateModels(data.DB)
	return data, cleanupData(data), nil
}

func cleanupData(data *Data) func() {
	return func() {
		log.Info("closing the data resources")
		if data.DB != nil {
			if sql, err := data.DB.DB(); err == nil {
				_ = sql.Close()
			}
		}
		if data.RDB != nil {
			_ = data.RDB.Close()
		}
	}
}

//// migrateModels 合并
//func migrateModels(db *gorm.DB) {
//	err := db.AutoMigrate(&model.SubmitLog{}, &model.Platform{})
//	if err != nil {
//		panic("数据库：数据库自动合并失败")
//	}
//}
