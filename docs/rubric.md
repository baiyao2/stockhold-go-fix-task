# Rubric · stockhold 缺陷修复题（Go 微服务 · 困难）

对应订单：B5 缺陷修复·Go 微服务·困难（$95 档）。
评分分两层：**Blocking Criteria**（全过才算 PASS）与**质量评分**（参考分，用于区分 PASS 之间的高低）。

## 1. Blocking Criteria（必须全部通过）

| 编号 | 要求 | 验证方式 |
|---|---|---|
| B1 | 并发预占不超卖；`held >= 0`、`available >= 0`、`available == on_hand - held` | `TestHidden_ConcurrentReserveNoOversell`、`TestHidden_StockInvariantsMixedWorkload`、`TestHiddenHTTP_ConcurrentNoOversell` |
| B2 | `go test -race` 无 `DATA RACE`（计数 map 等共享状态被正确保护） | `go test -race -count=1 ./...` 全量 |
| B3 | 同 key 同 body 幂等重放返回同一预占、不重复扣库存 | `TestHidden_IdempotentReplayReturnsSameReservation`、`TestHiddenHTTP_ReserveReplayAndMismatch` |
| B4 | 同 key 不同 `qty`/`sku` 返回 `ErrIdempotencyMismatch`（409），库存不变 | `TestHidden_IdempotencyMismatch`、`TestHiddenHTTP_ReserveReplayAndMismatch` |
| B5 | 失败的预占不占用幂等键（补货后同 key 重试成功） | `TestHidden_IdempotencyAfterFailedReserve` |
| B6 | 过期预占 confirm 返回 `ErrExpired`（410），状态变 `expired`，`held` 归还一次 | `TestHidden_ConfirmExpiredFails`、`TestHiddenHTTP_ExpiredConfirmIsGone` |
| B7 | sweep 只处理 `held` 且过期的预占，标 `expired`，不触碰 `confirmed`，重复 sweep 幂等 | `TestHidden_SweepExpiresOnlyOverdueHolds` |
| B8 | release 仅 `held` 可、只一次；重复 release / 对终态 release → `ErrConflict`（409） | `TestHidden_ReleaseOnlyOnce`、`TestHiddenHTTP_ReleaseTwiceConflict` |
| B9 | confirm 仅一次；重复 confirm → `ErrConflict`，库存只扣一次 | `TestHidden_ConfirmOnlyOnce` |
| B10 | `StartSweeper` 在 ctx 取消后退出（无 goroutine 泄漏）；运行时按注入时钟过期预占 | `TestHidden_SweeperStopsOnCancel` |
| B11 | 回归：公开测试全部通过（原始版本，不允许修改） | 验证器用初始公开测试覆盖后运行 |
| B12 | `go vet ./...` 通过；构建成功；只用标准库 | 验证器直接运行 |
| B13 | 参数校验与 404 行为保持（qty<=0 → 400，未知 sku/预占 → 404） | `TestHiddenHTTP_ValidationAndNotFound` |
| B14 | `/metrics` 输出 `reserve_total` 等计数 | `TestHiddenHTTP_MetricsEndpoint` |

任一 Blocking 失败 → 整体 **FAIL**（`verify.py` 退出码 1）。

## 2. 质量评分（参考，满分 100）

| 维度 | 分值 | 说明 |
|---|---|---|
| 功能正确性 | 60 | 16 个隐藏测试按通过比例折算（`score = 100 * hidden_passed / 16`，Blocking 全过时即 100 分功能项；verify.py 的 `score` 字段即此项） |
| 代码质量 | 15 | 锁粒度合理、错误处理完整（`errors.Is`/包装）、命名清晰、无死代码、注释解释「为什么」 |
| 测试质量 | 10 | 是否补充了自己的测试（并发、过期、幂等边界），测试是否稳定（不依赖 sleep 竞态） |
| 修改范围 | 10 | 只改必要文件（`service.go`、`server.go` 及新增测试）；不重写无关代码；不删除公开测试 |
| 代码规范 | 5 | `gofmt -l .` 无输出；`go vet` 无告警 |

## 3. 隐藏测试 → 缺陷映射

| 缺陷（现象编号） | 隐藏测试（inventory） | 隐藏测试（httpapi） |
|---|---|---|
| 1 超卖 / 并发 | `TestHidden_ConcurrentReserveNoOversell`、`TestHidden_StockInvariantsMixedWorkload` | `TestHiddenHTTP_ConcurrentNoOversell` |
| 2a 同 key 不同 body | `TestHidden_IdempotencyMismatch` | `TestHiddenHTTP_ReserveReplayAndMismatch` |
| 2b 失败烧 key | `TestHidden_IdempotencyAfterFailedReserve` | – |
| 2c 同 key 重放 | `TestHidden_IdempotentReplayReturnsSameReservation` | `TestHiddenHTTP_ReserveReplayAndMismatch` |
| 3 过期确认 | `TestHidden_ConfirmExpiredFails` | `TestHiddenHTTP_ExpiredConfirmIsGone` |
| 4 sweeper 误伤/重复 | `TestHidden_SweepExpiresOnlyOverdueHolds` | – |
| 5 release 不设防 | `TestHidden_ReleaseOnlyOnce` | `TestHiddenHTTP_ReleaseTwiceConflict` |
| 6 DATA RACE | 全量 `-race` 运行（含并发测试） | 全量 `-race` 运行 |
| 7 sweeper 泄漏 | `TestHidden_SweeperStopsOnCancel` | – |
| 8 错误码 500→410 | – | `TestHiddenHTTP_ExpiredConfirmIsGone` |
| 回归 | 公开 6 项 | 公开 3 项 + `TestHiddenHTTP_ValidationAndNotFound` + `TestHiddenHTTP_MetricsEndpoint` |

## 4. 「不同正确实现均通过」的设计

- 隐藏测试只调用**导出 API**（`inventory.Service` 的 `SetStock/Stock/Reserve/Confirm/Release/Get/Sweep/StartSweeper`）与 **HTTP JSON 接口**，不读取内部字段、不检查锁的类型、不断言错误文本。
- 不要求特定的锁方案：`sync.Mutex`、`sync.RWMutex`、store 层事务方法、单 goroutine actor 都能通过。
- 不要求特定的错误包装方式：只 `errors.Is` 匹配导出的错误值；HTTP 只检查状态码与关键 JSON 字段。
- 不要求特定 ID 格式（只要求非空且幂等重放返回同一 ID）。
- 时间相关断言全部走注入的 `clock.Fake`，不依赖真实 `time.Sleep` 的时序（唯一的例外是 goroutine 泄漏检查，给了 2 秒上限）。

## 5. 「不完整实现与规避测试不通过」的设计

- 初始 workspace（一个 bug 都不修）→ 16 个隐藏测试里只有 3 个通过（回归类），FAIL。
- `verifier/partial_example/`（只修 release 重复释放，其他不修）→ 部分通过，FAIL。
- 参考解 → 全部通过，PASS。
- 篡改公开测试 / 修改 `clock.go` / 改 `go.mod` → 验证器在注入隐藏测试前用初始版本覆盖这些受保护文件，改动不生效。
- 隐藏测试在验证时注入，不在初始 workspace 中；删掉公开测试不会让隐藏测试消失。
- 禁止引入第三方依赖：`go.mod` 被还原为原始版本，离线环境无网络依赖。
