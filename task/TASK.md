# 任务：修复 stockhold 库存预占微服务的并发与状态机缺陷

> 类型：缺陷修复（Go 微服务）· 难度：困难（8 类耦合缺陷，跨 `inventory` 状态机/幂等/并发/时钟/sweeper 与 `httpapi` 错误码两层；仅标准库）
> 环境：Go 1.27+（仅标准库，零第三方依赖，离线可跑）

## 背景

`stockhold` 是一个用 Go 写的库存预占微服务，给订单系统提供库存占用能力：

- `POST /v1/reservations` 预占库存（held），支持 `Idempotency-Key` 幂等键和 TTL；
- `POST /v1/reservations/{id}/confirm` 确认预占 → 成交并扣减 `on_hand`；
- `POST /v1/reservations/{id}/release` 取消预占 → 归还 `held`；
- 后台 sweeper 定期把过期的 held 预占标记为 `expired` 并归还库存；
- `GET /v1/stock/{sku}` 返回 `on_hand / held / available`（`available = on_hand - held`）。

代码在 `workspace/`。当前版本能编译、能启动，公开测试全部通过，但线上和压测里暴露了一组缺陷。你的任务是把它修到满足下面的行为契约，并保证公开测试与未公开的验收测试全部通过。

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

## 目标行为（验收契约）

保持现有 HTTP API 与导出 API 的签名和契约不变（见 `workspace/README.md`），并满足：

- **状态机**：`held → confirmed | released | expired`，终态不可再转移；对终态的 confirm/release 一律返回 `ErrConflict`（HTTP 409）。
  - `confirm`：仅 `held` 可确认；若已过期（`!ExpiresAt.After(now)`，即 `now >= ExpiresAt`）→ 标记 `expired`、归还 `held` 一次、返回 `ErrExpired`（HTTP 410 Gone）；未过期则 `held -= qty`、`on_hand -= qty`、标记 `confirmed`。
  - `release`：仅 `held` 可释放一次，返回 `released` 并归还 `held` 一次；重复 release 或对终态 release → `ErrConflict`（HTTP 409）。**对已过期但尚未被 sweep 的 `held` 预占调用 release，按普通 release 处理（返回 `released`，HTTP 200）**，不返回 410。
  - `sweep`：只处理 `held` 且已过期的预占，标记 `expired` 并归还 `held` 一次；重复 sweep 幂等；不得触碰 `confirmed` / `released` / 已是 `expired` 的预占。
- **幂等**：
  - 同 key 同请求体（同 `sku`、同 `qty`）→ 返回同一预占（第二次 `created=false`，HTTP 200），不重复扣库存；预占进入终态后重放仍返回同一预占；
  - 同 key 不同请求体（`sku` 或 `qty` 不同）→ `ErrIdempotencyMismatch`（HTTP 409），库存不变；
  - 失败的预占（库存不足、参数非法、未知 SKU）不得占用 key：补货后用同一 key 重试应成功；
  - 并发下同一 key 的多次重放只创建一个预占，所有调用拿到同一个预占 ID，`held` 只扣一次。
- **并发**：任何并发组合下不超卖、`held`/`available` 不为负，`available == on_hand - held`；同一预占并发 confirm/release 只有一个成功，其余 `ErrConflict`；`go test -race` 无 `DATA RACE`。
- **库存调整**：`SetStock(sku, onHand)` 不允许把 `on_hand` 调到低于当前 `held`，否则返回 `ErrConflict`（HTTP 409）且库存不变；`onHand == held` 合法。
- **时钟**：业务判断（过期、TTL）只用注入的 `clock.Clock`，不要直接调用 `time.Now()`。
- **sweeper**：`StartSweeper(ctx, interval)` 必须在 ctx 取消后退出；`interval <= 0` 时使用默认间隔（如 1 秒）；运行时按注入时钟过期预占。
- **不得修改**：`go.mod`、`internal/clock/clock.go`、公开测试文件 `internal/inventory/service_test.go`、`internal/httpapi/server_test.go`（验收时这些文件会被还原为初始版本）。
- **允许修改**：`internal/inventory/service.go`、`internal/httpapi/server.go` 及新增文件/测试；可重构实现，只要导出 API 与 HTTP 行为不变。
- **不得引入第三方依赖**（只用标准库）。

## 交付

- 修改后的工作区文件，或一个 unified diff（`patch.diff`，路径相对 `workspace/` 根目录，如 `internal/inventory/service.go`）；两者任选其一。
- 验收：自动验证器运行 `go vet ./...` 与 `go test -race -count=1 ./...`，并包含未公开的边界与并发测试；全部通过才算完成，部分修复、空提交、篡改受保护文件均不通过。
