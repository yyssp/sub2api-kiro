package service

import (
	"context"
	"time"
)

// KiroCacheRemoteEntry 是缓存模拟 tracker 写入远端存储的单个前缀条目。
// Tokens 保留写入时的缓存目标值，跨节点命中必须沿用该值。
type KiroCacheRemoteEntry struct {
	Fingerprint [32]byte
	Tokens      int
	TTL         time.Duration
}

// KiroCacheRemoteValue separates an entry's renewable lifetime from its remaining Redis lifetime.
type KiroCacheRemoteValue struct {
	Tokens       int
	TTL          time.Duration
	RemainingTTL time.Duration
}

// KiroCacheEmulationRemoteStore shares prefix state across instances; errors fail open.
// Redis TTL governs liveness and writes overwrite the stored token value.
type KiroCacheEmulationRemoteStore interface {
	LookupAlive(ctx context.Context, accountKey uint64, fingerprints [][32]byte) (map[[32]byte]KiroCacheRemoteValue, error)
	StoreEntries(ctx context.Context, accountKey uint64, entries []KiroCacheRemoteEntry) error
	RefreshEntry(ctx context.Context, accountKey uint64, fingerprint [32]byte, ttl time.Duration) error
}

func refreshKiroCacheRemote(remote KiroCacheEmulationRemoteStore, key uint64, entry KiroCacheRemoteEntry) {
	kiroCacheEmulationAsyncDispatch(func() {
		ctx, cancel := context.WithTimeout(context.Background(), kiroCacheEmulationRemoteWriteTimeout)
		defer cancel()
		_ = remote.RefreshEntry(ctx, key, entry.Fingerprint, entry.TTL)
	})
}

// kiroCacheEmulationAsyncDispatch 把远端写入派发到后台执行，默认 go 关键字。
// 测试可替换为同步执行，保证断言前写入已落地。
var kiroCacheEmulationAsyncDispatch = func(fn func()) { go fn() }

// kiroCacheEmulationRemoteWriteTimeout 是远端写入的后台超时，独立于请求
// context（commit 发生在响应路径上，不应被客户端取消传播）。
const kiroCacheEmulationRemoteWriteTimeout = 1500 * time.Millisecond

// kiroCacheEmulationRemoteStore 返回注入的远端共享存储；未配置（默认关闭）
// 返回 nil，tracker 按纯内存模式工作。
func (s *GatewayService) kiroCacheEmulationRemoteStore() KiroCacheEmulationRemoteStore {
	if s == nil {
		return nil
	}
	return s.kiroCacheEmulationRemote
}
