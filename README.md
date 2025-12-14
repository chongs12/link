# Shortlink 短链接服务

## 项目概述
短链接服务旨在为业务系统提供高性能、可观测、可扩展的短链接生成与跳转能力。项目采用清晰的三组件架构（依赖容器、HTTP 服务、清理任务），通过依赖注入统一管理配置与资源，降低耦合、提升可测试性。请求链路内置速率限制与请求日志，并以 Cuckoo Filter（RedisBloom）进行“存在性快速判定”，有效防止缓存与数据库穿透。在缓存层，针对条目到期时间设置对齐的 TTL，结合负缓存与周期性清理，保证数据的新鲜度与一致性。服务支持优雅关闭，按照取消任务→关闭 HTTP→等待 goroutine→关闭资源的顺序执行，确保零数据损坏与稳定回收。整体方案兼顾高性能与工程可维护性，适用于高并发、对实时性与稳定性有要求的场景。

## 核心功能模块
- HTTP 接入层：基于 `Echo   回声` 提供 REST 接口（创建短链、跳转、指标暴露）。
- 业务服务层：`URLService` 负责短码生成、存储、查询与一致性控制。
- 缓存与过滤层：`Redis` 缓存（TTL 与条目过期对齐）、`RedisBloom Cuckoo Filter` 防穿透。
- 数据访问层：基于 `sqlc` 的强类型 `repo   回购`，统一过期过滤（`expired_at > NOW()   expired_at > NOW（）`）。
- 运维与治理：速率限制、请求日志、`/metrics` 指标、优雅关停与资源回收。

## 技术架构图
```
[Client]   (客户端)
   |
   v
[Echo(HTTP)] -- RequestLogger/RateLimiter --> [URLHandler][回声（HTTP）] -- 请求记录器/速率限制器 --> [URL 处理程序]
   |                                            |
   |                                            v竖线（|）下方的“v”字符在中文中通常不
   |                                      [URLService]|                                      [URL服务]
   |                                   /       |       \
   |                                  v        v        v|                                  下        下        下
   |                         [Redis Cuckoo]  [Redis Cache]  [PostgreSQL]|                         [Redis 布谷鸟算法]  [Redis 缓存]  [PostgreSQL]
   |                             (EXISTS/ADD/DELETE)   (TTL对齐)
   |
   v
[Metrics]  [/metrics]   [指标]  [/指标]

[CleanupRunner] -> 定期删过期DB -> 扫描/删除无效缓存 -> CF.DELETE[CleanupRunner] -> Periodically delete expired DB -> Scan/Delete invalid cache -> CF.DELETE
```

## 关键技术亮点
- 组件化架构与依赖注入：`Application` 拆分为 `Container/HTTPServer/CleanupRunner`，提升内聚与可测试性。Component-based architecture and dependency injection: The `Application   应用程序` is split into `Container/HTTPServer/CleanupRunner`, enhancing cohesion and testability.
- Cuckoo Filter 防穿透：以 `CF.EXISTS/CF.ADD/CF.DELETE` 替代 Bloom，支持过期删除避免永久污染。Cuckoo Filter anti-penetration: Replace Bloom with `CF.EXISTS/CF.ADD/CF.DELETE`, supporting expiration deletion to avoid permanent contamination.
- 缓存 TTL 对齐：`SetURL` 以 `min(cacheTTL, expiredAt-now)` 写入，保证缓存与业务过期一致。Cache TTL alignment: `SetURL` writes with `min(cacheTTL, expiredAt - now)` to ensure that the cache expiration is consistent with the business expiration.
- 优雅关闭顺序：取消任务→关闭 HTTP→等待 goroutine→关闭 Redis/DB，保证稳定回收。
- 低噪日志：`/metrics` 抓取与特定 UA 跳过请求日志，节省 IO 与提升可读性。

## 性能优化措施
- 读路径优先缓存命中，失败降级数据库；命中过期即时删除并返回“expired”。
- 过滤层快速判定：`CF.EXISTS` 在第一步拦截不存在短码，减少缓存/DB穿透。
- 负缓存与短 TTL：对不存在短码写入负缓存，缩短重复查询开销。
- 清理任务增量扫描：`SCAN` 批量处理键，配合活跃集合删除无效缓存与 CF 项。
- 速率限制与请求日志跳过指标路径，减少无效处理与日志 IO。

## 创新性解决方案
- Cuckoo Filter 替代 Bloom，支持删除 `CF.DELETE`，在过期/清理时及时移除，避免误判积累。
- 短码生成冲突重试与轻微抖动（Jitter），在高并发下保证唯一性与稳定性。
- 一致性防线：缓存错误降级 DB、DB 路径二次过期校验、TTL 对齐与负缓存协同。
- 架构反模式治理：移除“上帝对象”，以容器化依赖与职责分层提升可维护性。

## 代码片段与位置引用
- CF 初始化：`application/app.go:26–38`
```go
// 初始化 Cuckoo Filter（误判率 1%，容量 100 万）
// 错误忽略以保证服务可用
if err := a.container.Redis.Client().Do(ctx, "CF.RESERVE", "shortcodes_cf", 0.01, 1000000).Err(); err != nil {
    a.container.Logger.Warn("CF.RESERVE 初始化失败或已存在，忽略继续")
}
```
- 读路径存在性判定与过期删除：`internal/service/url.go:219–257`
```go
// 1) 用 CF.EXISTS 排除不存在，避免穿透
if exists, err := s.checkCuckooFilter(ctx, shortCode); err == nil && !exists {
    return "", errors.New("short code not found")
}
// 2) 缓存命中过期：删除缓存 + CF.DELETE
a := url.ExpiredAt.Before(time.Now())
if a { _ = s.cache.DeleteURL(ctx, shortCode); s.deleteFromCuckooFilter(ctx, shortCode) }
```

---

# 运行与观测
- 启动：`go run ./cmd/...   执行命令/cmd/…` 或按项目入口配置启动。
- 指标：访问 `GET /metrics   GET /指标`（已跳过请求日志）。
- 配置：在 `config   配置` 目录维护应用、数据库与缓存参数。

