package redis

import (
	"context"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// RingStore 基于 Redis List 的瞬态会话消息环，用于匿名会话多轮上下文（TTL 自动过期）。
// 实现 chat.service.ringStore 接口（消费方定义，ISP），通过 run_mcp 注入到 chat 域。
type RingStore struct {
	cli *goredis.Client
}

// NewRingStore 构造 RingStore。
func NewRingStore(cli *goredis.Client) *RingStore {
	return &RingStore{cli: cli}
}

// Append 在同一事务内追加消息、更新全会话引用集合并同步会话过期时间。
func (r *RingStore) Append(ctx context.Context, key, deptKey, value string, sources []string,
	limit int64, ttl time.Duration) error {
	_, err := r.cli.TxPipelined(ctx, func(pipe goredis.Pipeliner) error {
		pipe.RPush(ctx, key, value)
		pipe.LTrim(ctx, key, -limit, -1)
		if len(sources) > 0 {
			pipe.SAdd(ctx, key+":sources", sources)
		}
		pipe.Expire(ctx, key, ttl)
		pipe.Expire(ctx, key+":sources", ttl)
		pipe.Expire(ctx, deptKey, ttl)
		return nil
	})
	return err
}

// Sources 获取全会话引用标识，不读取历史消息。
func (r *RingStore) Sources(ctx context.Context, key string) ([]string, error) {
	return r.cli.SMembers(ctx, key+":sources").Result()
}

// LRange 读取环区间 [start, stop] 的值；负数表示从尾部偏移（如 -1 为最后一个元素）。
func (r *RingStore) LRange(ctx context.Context, key string, start, stop int64) ([]string, error) {
	return r.cli.LRange(ctx, key, start, stop).Result()
}

// Del 删除环（匿名会话删除时清除服务端瞬态上下文）。
func (r *RingStore) Del(ctx context.Context, keys ...string) error {
	return r.cli.Del(ctx, keys...).Err()
}
