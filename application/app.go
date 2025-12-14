package application

import (
    "context"
    "os"
    "os/signal"
    "sync"
    "syscall"
    "time"
)

type Application struct {
    container *Container
    server    *HTTPServer
    cleanup   *CleanupRunner
    ctx       context.Context
    cancel    context.CancelFunc
    wg        sync.WaitGroup
}

func (a *Application) Init(filePath string) error {
    c, err := BuildContainer(filePath)
    if err != nil {
        return err
    }
    a.container = c
    a.server = NewHTTPServer(c)
    a.cleanup = NewCleanupRunner(c.Cfg.App.CleanupInterval, c.URLService)

    // 使用 RedisBloom 的 Cuckoo Filter 进行短码存在性快速判定
    // 初始化过滤器：CF.RESERVE shortcodes_cf 0.01 1000000（误判率 1%，容量 100 万）
    // 若过滤器已存在则忽略错误，保持服务可用
    {
        ctx := context.Background()
        if err := a.container.Redis.Client().Do(ctx, "CF.RESERVE", "shortcodes_cf", 0.01, 1000000).Err(); err != nil {
            a.container.Logger.Warn("CF.RESERVE 初始化失败或已存在，忽略继续", )
        } else {
            a.container.Logger.Info("Cuckoo Filter 初始化成功", )
        }
    }
    return nil
}

// Run / startServer / Cleanup / Shutdown 保持不变（无需修改）
func (a *Application) Run() {
    ctx, cancel := context.WithCancel(context.Background())
    a.ctx = ctx
    a.cancel = cancel

    a.wg.Add(1)
    go func() { defer a.wg.Done(); _ = a.server.e.Start(a.container.Cfg.Server.Addr) }()
    a.wg.Add(1)
    go func() { defer a.wg.Done(); a.cleanup.Run(ctx) }()
    a.Shutdown()
}

func (a *Application) Cleanup(ctx context.Context) {}
func (a *Application) Shutdown() {
    quit := make(chan os.Signal, 1)
    signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
    <-quit

    a.container.Logger.Info("正在关闭服务...")

    // 1. 取消所有后台任务（包括 Cleanup）
    a.cancel()

    // 2. 先关闭 HTTP 服务以便 server goroutine 退出
    ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
    defer cancel()
    _ = a.server.e.Shutdown(ctx)

    // 3. ⭐ 等待所有后台 goroutine 完全退出（特别是 Cleanup 与 Server）
    done := make(chan struct{})
    go func() {
        a.wg.Wait()
        close(done)
    }()

    select {
    case <-done:
        a.container.Logger.Info("所有后台任务已安全退出")
    case <-time.After(10 * time.Second): // 可根据需要调整超时
        a.container.Logger.Warn("等待后台任务退出超时，强制继续关闭")
    }

    // 4. 关闭 Redis 和 DB（此时可确保没有并发访问）
    _ = a.container.Redis.Close()
    _ = a.container.DB.Close()
    a.container.Logger.Info("服务已优雅关闭")
}

// initBloomFilter 确保 Redis 中存在名为 "shortcodes_bf" 的 Bloom Filter
// 使用配置中的容量和误判率（若未配置，则使用合理默认值）
// func (a *Application) initBloomFilter(ctx context.Context) error {
// 	// 从配置读取 Bloom 参数（建议后续加到 config.App 下）
// 	capacity := int64(1_000_000) // 默认支持 100 万短码
// 	errorRate := 0.01            // 默认 1% 误判率

// 	// 可选：未来可扩展为 a.cfg.App.BloomCapacity / BloomErrorRate

// 	// 尝试创建 Bloom Filter
// 	err := a.redisClient.Client().Do(ctx, "BF.RESERVE", "shortcodes_bf", errorRate, capacity).Err()
// 	if err != nil {
// 		// 如果已存在，属于正常情况，忽略
// 		if strings.Contains(err.Error(), "item exists") {
// 			a.logger.Info("Bloom filter 'shortcodes_bf' 已存在，跳过创建")
// 			return nil
// 		}
// 		// 其他错误（如命令不存在）需上报
// 		if strings.Contains(err.Error(), "unknown command") ||
// 			strings.Contains(err.Error(), "module not loaded") {
// 			a.logger.Warn("Redis 未加载 RedisBloom 模块，Bloom Filter 功能将降级")
// 			return nil // 降级：不影响启动，URLService 会 fallback 到缓存层
// 		}
// 		return err
// 	}

// 	a.logger.Info("✅ Bloom filter 'shortcodes_bf' 创建成功",
// 		zap.Int64("capacity", capacity),
// 		zap.Float64("error_rate", errorRate))
// 	return nil
// }
