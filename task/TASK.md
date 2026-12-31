# 任务：修复 stockhold 库存预占微服务的并发与状态机缺陷

> 类型：缺陷修复（Go 微服务）· 难度：困难 · 预计用时：60–120 分钟
> 环境：Go 1.27+（仅标准库，零第三方依赖，离线可跑）

## 背景

`stockhold` 是一个用 Go 写的库存预占微服务，给订单系统提供库存占用能力：

- `POST /v1/reservations` 预占库存（held），支持 `Idempotency-Key` 幂等键和 TTL；
- `POST /v1/reservations/{id}/confirm` 确认预占 → 成交并扣减 `on_hand`；
- `POST /v1/reservations/{id}/release` 取消预占 → 归还 `held`；
- 后台 sweeper 定期把过期的 held 预占标记为 `expired` 并归还库存；
- `GET /v1/stock/{sku}` 返回 `on_hand / held / available`（`available = on_hand - held`）。

代码在 `workspace/`。当前版本能编译、能启动，公开测试全部通过，但线上和压测里暴露了一组缺陷。

## 运行

```bash
cd workspace
go vet ./...
go test ./...            # 公开测试（当前全部通过）
go test -race ./...      # 竞态检测
go run ./cmd/stockhold -addr :8080
```

## 用户报告的现象

1. **超卖**：`on_hand = 5` 的 SKU 同时收到 40 个预占请求（各 1 件），成功数超过 5，`available` 变成负数。
2. **幂等键误用**：
   - 同一 `Idempotency-Key` 换了 `qty` 重试，接口返回了第一次的预占，而不是报冲突（409）。
   - 第一次预占因库存不足失败（409）后补货，用同一个 `Idempotency-Key` 重试却得到 404，key 像是被「烧掉」了。
3. **过期预占仍能确认**：TTL 10 秒的预占过了 11 秒调用 confirm 仍然成功，库存被扣。
4. **sweeper 误伤已确认订单**：后台 sweeper 把已确认（confirmed）的预占改成了 `released`，并且再次扣 `held`，导致 `held` 变负、`available` 虚增；同一批过期数据扫两次会扣两次。
5. **release 不设防**：重复 release，或对已确认的预占 release，都返回 200，并且每次都再扣一次 `held`。
6. **数据竞争**：并发下 `go test -race` 报 `DATA RACE`（服务内部计数 map 被并发写）。
7. **goroutine 泄漏**：`StartSweeper(ctx, interval)` 在 ctx 取消后不退出；服务关闭/测试结束时后台 goroutine 残留。
8. **错误码**：过期预占 confirm 返回 500，而不是 410 Gone。

## 要求

修复以上全部缺陷，保持现有 HTTP API 与导出 API 的签名和契约不变（见 `workspace/README.md`）。

- **状态机**：`held → confirmed | released | expired`，终态不可再转移。
  - `confirm`：仅 `held` 可确认；若已过期（`ExpiresAt <= clock.Now()`）→ 标记 `expired`、归还 `held` 一次、返回 `ErrExpired`（HTTP 410 Gone）。
  - `release`：仅 `held` 可释放一次；重复 release 或对终态 release → `ErrConflict`（HTTP 409）。
  - `sweep`：只处理 `held` 且已过期的预占，标记 `expired` 并归还 `held` 一次；重复 sweep 幂等；不得触碰 `confirmed`。
- **幂等**：
  - 同 key 同请求体 → 返回同一预占（第二次 `created=false`，HTTP 200），不重复扣库存；
  - 同 key 不同请求体（`sku` 或 `qty` 不同）→ `ErrIdempotencyMismatch`（HTTP 409）；
  - 失败的预占不得占用 key：补货后用同一 key 重试应成功。
- **并发**：任何并发组合下不超卖、`held`/`available` 不为负，`available == on_hand - held`；`go test -race` 无 `DATA RACE`。
- **时钟**：业务判断只用注入的 `clock.Clock`，不要直接调用 `time.Now()`。
- **sweeper**：`StartSweeper(ctx, interval)` 必须在 ctx 取消后退出；运行时按注入时钟过期预占。
- **不得修改**：`go.mod`、`internal/clock/clock.go`、公开测试文件 `internal/inventory/service_test.go`、`internal/httpapi/server_test.go`（验证器会用原始版本覆盖它们）。
- **允许修改**：`internal/inventory/service.go`、`internal/httpapi/server.go` 及新增文件/测试；可重构实现，只要导出 API 与 HTTP 行为不变。
- **不得引入第三方依赖**（只用标准库）。

## 交付

- 修改后的工作区文件（或 `patch.diff`）。
- 验收方式：验证器把提交覆盖到初始工作区 → 还原受保护文件 → 注入隐藏测试 → 运行 `go vet ./...` 和 `go test -race -count=1 ./...`，全部通过才 PASS；部分修复、空提交、篡改公开测试均 FAIL。

## 提示

- 并发：service 的「读 → 判断 → 写」序列需要串行化；计数 map 也是共享状态。
- 幂等：注意「失败不留痕」与「同 key 不同 body」两条边界。
- 状态机：终态保护、过期边界用 `!ExpiresAt.After(now)`。
- sweeper：`select` 同时监听 `ctx.Done()` 与 ticker，`Sweep` 传 ctx。
- HTTP 层：`statusFor` 需要把 `ErrExpired` 映射到 410。
