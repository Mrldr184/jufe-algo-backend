package event

// asynq.go 提供 asynq（Redis 队列）的连接与客户端构造，2A 起替代 rabbit_mq.go。
// 统一走 RedisClientOpt：显式复用 1A 单进程里的同一个 Redis（DB 0），不引入 redigo。

import (
	"cwxu-algo/app/common/conf"

	"github.com/hibiken/asynq"
)

// RedisOptFromConf 把进程内唯一的 Redis 配置映射成 asynq 连接参数。
// 与 app/common/data/redis.InitRedis 保持同一地址 / 密码 / DB（0），
// 保证队列与业务缓存落在同一个 Redis，便于统一监控 maxmemory 与告警。
func RedisOptFromConf(data *conf.Data) asynq.RedisClientOpt {
	opt := asynq.RedisClientOpt{DB: 0}
	if data == nil || data.Redis == nil {
		return opt
	}
	opt.Addr = data.Redis.Addr
	opt.Password = data.Redis.Password
	if network := data.Redis.Network; network != "" {
		opt.Network = network
	}
	return opt
}

// NewAsynqClient 构造任务投递客户端（生产者）；Close 由持有方负责。
func NewAsynqClient(redisOpt asynq.RedisClientOpt) *asynq.Client {
	return asynq.NewClient(redisOpt)
}

// NewAsynqInspector 构造队列观测器（health / 运维查询）；Close 由持有方负责。
func NewAsynqInspector(redisOpt asynq.RedisClientOpt) *asynq.Inspector {
	return asynq.NewInspector(redisOpt)
}
