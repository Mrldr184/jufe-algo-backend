package data

import (
	"context"
	"fmt"
	"time"

	"cwxu-algo/app/common/utils"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"
)

// cacheClient 是 GetCacheDalWithTTL 需要的最小 Redis 能力集合。
// 生产环境传 *redis.Client；单测可传内存实现，避免依赖真实 Redis。
type cacheClient interface {
	Get(ctx context.Context, key string) *redis.StringCmd
	Set(ctx context.Context, key string, value interface{}, expiration time.Duration) *redis.StatusCmd
	Del(ctx context.Context, keys ...string) *redis.IntCmd
}

// cacheFlights 按缓存键合并并发回源（singleflight），防止热点缓存过期瞬间击穿 DB（API-02/03）。
var cacheFlights singleflight.Group

// cacheDalResult 是 singleflight 的返回载体（不能直接用泛型做包级 map，兜一层 struct）。
type cacheDalResult[T any] struct {
	data *T
	hit  bool
}

// GetCacheDal 通用带Redis缓存的Dal查询操作层
//
// 泛型参数:
//   - T any 一般要传入一个model结构体
//
// 参数:
//   - ctx context 上下文
//   - rdb *redis.Client Redis客户端
//   - cacheKey string Redis缓存键
//   - dbFunc 数据库兜底策略查询
//
// 返回值:
//   - *T 返回的查询结果
//   - bool 是否命中缓存
//   - error 错误信息
func GetCacheDal[T any](
	ctx context.Context,
	rdb *redis.Client,
	cacheKey string,
	dbFunc func(data *T) error,
) (*T, bool, error) {
	return GetCacheDalWithTTL(ctx, rdb, cacheKey, 48*time.Hour, dbFunc)
}

// GetCacheDalWithTTL 读缓存 → 未命中则回源 DB 并写回有限 TTL。
//
// 3 批起的查询优化（docs/06 §5.1 第 6 点）：
//   - 缓存未命中按 cacheKey 走 singleflight：并发请求只允许一个回源，其余等待同一结果；
//   - gob 解码失败视为脏缓存：删除该 key 后回源重建，而不是把解析错误抛给接口；
//   - DB 出错直接返回 err，绝不吞错写"假 0"缓存；写缓存失败只降级记录，不影响本次返回。
func GetCacheDalWithTTL[T any](
	ctx context.Context,
	rdb *redis.Client,
	cacheKey string,
	ttl time.Duration,
	dbFunc func(data *T) error,
) (*T, bool, error) {
	return getCacheDalWithStore[T](ctx, rdb, cacheKey, ttl, dbFunc)
}

// getCacheDalWithStore 是 GetCacheDalWithTTL 的实现，参数收敛为最小接口以便单测。
func getCacheDalWithStore[T any](
	ctx context.Context,
	rdb cacheClient,
	cacheKey string,
	ttl time.Duration,
	dbFunc func(data *T) error,
) (*T, bool, error) {
	if rdb == nil {
		// 无缓存客户端时退化为直查（调用方装配异常也不应 panic）。
		var data T
		if err := dbFunc(&data); err != nil {
			return nil, false, err
		}
		return &data, false, nil
	}
	// 红线：缓存必须有限 TTL，0 或负值一律收敛到 1 分钟，避免出现永久缓存。
	if ttl <= 0 {
		ttl = time.Minute
	}
	// 快路径：命中缓存直接返回，不进入 singleflight。
	if data, hit := readCacheDal[T](ctx, rdb, cacheKey); hit {
		return data, true, nil
	}

	result, err, _ := cacheFlights.Do(cacheKey, func() (interface{}, error) {
		// 双检：等锁期间 leader 可能已回填缓存，避免重复回源。
		if data, hit := readCacheDal[T](ctx, rdb, cacheKey); hit {
			return cacheDalResult[T]{data: data, hit: true}, nil
		}
		var data T
		if err := dbFunc(&data); err != nil {
			return nil, err // 禁止吞错改写成假 0 缓存
		}
		encoded, err := utils.GobEncoder(&data)
		if err != nil {
			return nil, fmt.Errorf("缓存编码失败: %w", err)
		}
		if err := rdb.Set(ctx, cacheKey, encoded, ttl).Err(); err != nil {
			log.Warnf("GetCacheDalWithTTL: 写入缓存 %s 失败（已降级为直查）: %v", cacheKey, err)
		}
		return cacheDalResult[T]{data: &data}, nil
	})
	if err != nil {
		return nil, false, err
	}
	entry, ok := result.(cacheDalResult[T])
	if !ok || entry.data == nil {
		return nil, false, fmt.Errorf("缓存回源结果异常: %s", cacheKey)
	}
	return entry.data, entry.hit, nil
}

// readCacheDal 读并解码缓存；任何失败都按未命中处理（Redis 报错降级、脏缓存删除后回源）。
func readCacheDal[T any](ctx context.Context, rdb cacheClient, cacheKey string) (*T, bool) {
	raw, err := rdb.Get(ctx, cacheKey).Result()
	if err != nil {
		return nil, false
	}
	var data T
	if err := utils.GobDecoder([]byte(raw), &data); err != nil {
		// 脏缓存（旧格式 / gob 损坏）：删掉再回源，否则每次请求都会解析失败。
		log.Warnf("GetCacheDalWithTTL: 缓存解析失败，删除脏 key %s: %v", cacheKey, err)
		_ = rdb.Del(ctx, cacheKey).Err()
		return nil, false
	}
	return &data, true
}

// UpdateCacheDal 通用带Redis缓存的Dal更新操作层
//
// 参数:
//   - ctx context 上下文
//   - rdb *redis.Client Redis客户端
//   - cacheKey string Redis缓存键
//   - dbFunc 数据库更新策略
//
// 返回值:
//   - error 错误信息
func UpdateCacheDal(
	ctx context.Context,
	rdb *redis.Client,
	cacheKey string,
	dbFunc func() error,
) error {
	err := dbFunc()
	if err != nil {
		return err
	}
	// 更新成功后把Redis缓存删了；rdb 为 nil（单测/集成测试或降级装配）时跳过，
	// 与 GetCacheDalWithTTL 的降级口径一致，避免空指针把已提交的密码更新打崩。
	if rdb != nil {
		_ = rdb.Del(ctx, cacheKey)
	}
	return nil
}
