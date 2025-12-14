# **[项目名称]**

- 项目周期：**[起始年月] – [结束年月]**
- 所属团队/角色：**[团队名称 / 角色]**

## 技术栈
- 前端：`[框架/语言]`（示例：React、TypeScript、Vite）
- 后端：`[框架/语言]`（示例：Go、Echo、sqlc）
- 数据库：`[数据库]`（示例：PostgreSQL）
- 缓存与过滤：`[组件]`（示例：Redis、RedisBloom Cuckoo Filter）
- DevOps/观测：`[工具]`（示例：Docker、Prometheus、Grafana）

## 项目职责（个人贡献）
- 负责 **[模块或组件]** 的设计与实现（示例：依赖容器、HTTP 服务、清理任务）。
- 设计并实现 **一致性与防穿透策略**：缓存 TTL 对齐、负缓存、CF.EXISTS/CF.DELETE。
- 优化 **高并发读写链路**：缓存降级数据库、读路径过期即时删除、速率限制。
- 完成 **工程化与治理**：架构反模式治理（上帝对象拆分）、优雅关闭、日志与指标。
- 交付 **性能优化成果**：基准测试、监控指标落地与持续优化。

## 技术亮点
- 组件化架构与依赖注入：`Container/HTTPServer/CleanupRunner` 分层解耦，提升可测试性。
- Cuckoo Filter 防穿透：`CF.EXISTS/CF.ADD/CF.DELETE` 支持删除，避免永久污染。
- 缓存 TTL 对齐：`min(cacheTTL, expiredAt-now)` 保证数据过期与缓存一致。
- 优雅关闭与稳定回收：取消任务→关闭 HTTP→等待 goroutine→关闭资源。
- 观测与治理：`/metrics` 指标、日志降噪（跳过 Prometheus 抓取）。

## 项目成果（量化指标）
- 平均延迟：从 **[X ms]** 降至 **[Y ms]**（**[-Z%]**）。
- 峰值 QPS：从 **[X]** 提升至 **[Y]**（**[+Z%]**）。
- 缓存命中率：从 **[X%]** 提升至 **[Y%]**（**[+Zpp]**）。
- 资源回收时间：从 **[X s]** 降至 **[Y s]**（**[-Z%]**）。

## 代码片段引用（按需替换）
- CF 初始化（`application/app.go:26–38`）
```go
// 初始化 Cuckoo Filter（误判率 1%，容量 100 万）
if err := a.container.Redis.Client().Do(ctx, "CF.RESERVE", "shortcodes_cf", 0.01, 1000000).Err(); err != nil {
    a.container.Logger.Warn("CF.RESERVE 初始化失败或已存在，忽略继续")
}
```
- 读路径存在性判定与过期删除（`internal/service/url.go:219–257`）
```go
if exists, err := s.checkCuckooFilter(ctx, shortCode); err == nil && !exists {
    return "", errors.New("short code not found")
}
if url.ExpiredAt.Before(time.Now()) {
    _ = s.cache.DeleteURL(ctx, shortCode)
    s.deleteFromCuckooFilter(ctx, shortCode)
}
```

> 请将以上占位符（如 `[项目名称]`、`[X%]` 等）替换为真实数据与内容，保持排版简洁专业。

