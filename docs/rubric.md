# Rubric · stockhold 缺陷修复题（Go 微服务 · 困难）

对应订单：B5 缺陷修复·Go 微服务·困难（$95 档）。2026-12-31 经独立评审修订（见 `docs/review.md`）。
评分分两层：**Blocking Criteria**（全过才算 PASS）与**质量评分**（满分 100，区分 PASS 之间的高低）。

## 0. 给被测模型的材料（防背题）

- 做题者**只应拿到** `task/TASK.md` 与 `workspace/`；`verifier/`（含隐藏测试与参考解）、`solution/`、`docs/` 不得提供给被测模型。
- 隐藏测试不在初始 workspace 中，只在验收时注入；`task/TASK.md` 与 `workspace/` 不出现隐藏测试名，也不给出具体改法。

## 1. Blocking Criteria（必须全部通过）

| 编号 | 要求 | 验证方式（隐藏测试 / 检查） |
|---|---|---|
| B1 | 并发预占不超卖；`held >= 0`、`available >= 0`、`available == on_hand - held` | `TestHidden_ConcurrentReserveNoOversell`、`TestHidden_StockInvariantsMixedWorkload`、`TestHiddenHTTP_ConcurrentNoOversell` |
| B2 | `go test -race` 无 `DATA RACE`（计数 map 等共享状态被正确保护）；**-race 必须实际启用**，找不到 gcc 时验证器直接判 FAIL 并报错 | `go test -race -count=1 ./...` 全量；`race_enabled == true and race_detected == false` |
| B3 | 同 key 同 body 幂等重放返回同一预占、不重复扣库存（预占进入终态后重放同样成立） | `TestHidden_IdempotentReplayReturnsSameReservation`、`TestHiddenHTTP_ReserveReplayAndMismatch` |
| B4 | 同 key 不同 `qty`/`sku` 返回 `ErrIdempotencyMismatch`（409），库存不变 | `TestHidden_IdempotencyMismatch`、`TestHiddenHTTP_ReserveReplayAndMismatch` |
| B5 | 失败的预占不占用幂等键（补货后同 key 重试成功） | `TestHidden_IdempotencyAfterFailedReserve` |
| B6 | 并发同 key 重放只创建一个预占，所有调用拿到同一 ID，`held` 只扣一次 | `TestHidden_ConcurrentSameKeyCreatesOnce`、`TestHiddenHTTP_ConcurrentSameKey` |
| B7 | 过期预占 confirm 返回 `ErrExpired`（410），状态变 `expired`，`held` 归还一次 | `TestHidden_ConfirmExpiredFails`、`TestHiddenHTTP_ExpiredConfirmIsGone` |
| B8 | 过期边界与注入时钟：`now == ExpiresAt` 即过期；业务判断只跟随注入的 `clock.Fake`（不跟随墙钟） | `TestHidden_ExpiryExactBoundary`、`TestHidden_UsesInjectedClockNotWallClock` |
| B9 | sweep 只处理 `held` 且过期的预占，标 `expired`，不触碰 `confirmed`，重复 sweep 幂等 | `TestHidden_SweepExpiresOnlyOverdueHolds` |
| B10 | release 仅 `held` 可、只一次；重复 release / 对终态 release → `ErrConflict`（409）；对已过期但未 sweep 的 `held` release 正常返回 `released` | `TestHidden_ReleaseOnlyOnce`、`TestHidden_TerminalStateGuards`、`TestHidden_ReleaseOverdueHeldAllowed`、`TestHiddenHTTP_ReleaseTwiceConflict`、`TestHiddenHTTP_ReleaseConfirmedConflict` |
| B11 | confirm 仅一次；重复 confirm → `ErrConflict`，库存只扣一次 | `TestHidden_ConfirmOnlyOnce` |
| B12 | 同一预占并发 confirm/release 只有一个成功，其余 `ErrConflict`，库存一致 | `TestHidden_ConcurrentTerminalTransitions` |
| B13 | `StartSweeper` 在 ctx 取消后退出（无 goroutine 泄漏）；运行时按注入时钟过期预占 | `TestHidden_SweeperStopsOnCancel` |
| B14 | `SetStock` 不允许把 `on_hand` 调到低于当前 `held`（`ErrConflict`，库存不变）；等于 `held` 合法 | `TestHidden_SetStockBelowHeldConflicts` |
| B15 | 回归：公开测试 9 项全部通过（原始版本，不允许修改） | 验证器用初始公开测试覆盖后运行 |
| B16 | `go vet ./...` 通过；构建成功；只用标准库；`go.mod`/`clock.go`/公开测试未被篡改（验证器还原） | 验证器直接运行 + 受保护文件还原 |

任一 Blocking 失败 → 整体 **FAIL**（`verify.py` 退出码 1）。

## 2. 质量评分（满分 100）

| 维度 | 分值 | 说明与计算 |
|---|---|---|
| 功能正确性 | 60 | `60 × hidden_passed / 25`；`verify.py` 输出 `functional_points`（0–60）与 `score`（功能项百分比 0–100 = `100 × hidden_passed / 25`）；公开测试或 vet 失败时 `score` 封顶 50、`functional_points` 封顶 30 |
| 代码质量 | 15 | 人工评审：锁粒度合理、错误处理完整（`errors.Is`/包装）、命名清晰、无死代码、注释解释「为什么」 |
| 测试质量 | 10 | 人工评审：是否补充自己的测试（并发、过期、幂等边界），测试是否稳定（不依赖 sleep 竞态） |
| 修改范围 | 10 | 人工评审：只改必要文件（`service.go`、`server.go` 及新增测试）；不重写无关代码；不删除公开测试 |
| 代码规范 | 5 | 自动：`gofmt -l .` 无输出 2 分 + `go vet` 通过 3 分（`verify.py` 输出 `gofmt_ok`、`vet_ok`） |

示例：Blocking 全过且 gofmt/vet 通过时，功能项 60 分 + 规范项 5 分已得，余下 35 分由评审人按上表打分。

## 3. 隐藏测试 → 缺陷映射（25 项：inventory 17 + httpapi 8）

| 缺陷（现象编号） | 隐藏测试（inventory） | 隐藏测试（httpapi） |
|---|---|---|
| 1 超卖 / 并发不变量 | `TestHidden_ConcurrentReserveNoOversell`、`TestHidden_StockInvariantsMixedWorkload`、`TestHidden_ConcurrentTerminalTransitions` | `TestHiddenHTTP_ConcurrentNoOversell` |
| 2a 同 key 不同 body | `TestHidden_IdempotencyMismatch` | `TestHiddenHTTP_ReserveReplayAndMismatch` |
| 2b 失败烧 key | `TestHidden_IdempotencyAfterFailedReserve` | – |
| 2c 同 key 重放 | `TestHidden_IdempotentReplayReturnsSameReservation` | `TestHiddenHTTP_ReserveReplayAndMismatch` |
| 2d 并发同 key 只创建一个 | `TestHidden_ConcurrentSameKeyCreatesOnce` | `TestHiddenHTTP_ConcurrentSameKey` |
| 3 过期确认 + 边界 + 注入时钟 | `TestHidden_ConfirmExpiredFails`、`TestHidden_ExpiryExactBoundary`、`TestHidden_UsesInjectedClockNotWallClock` | `TestHiddenHTTP_ExpiredConfirmIsGone` |
| 4 sweeper 误伤/重复 | `TestHidden_SweepExpiresOnlyOverdueHolds` | – |
| 5 release 不设防 / 终态保护 | `TestHidden_ReleaseOnlyOnce`、`TestHidden_TerminalStateGuards`、`TestHidden_ReleaseOverdueHeldAllowed` | `TestHiddenHTTP_ReleaseTwiceConflict`、`TestHiddenHTTP_ReleaseConfirmedConflict` |
| 6 DATA RACE | 全量 `-race` 运行（含并发测试） | 全量 `-race` 运行 |
| 7 sweeper 泄漏 | `TestHidden_SweeperStopsOnCancel` | – |
| 8 错误码 500→410 | – | `TestHiddenHTTP_ExpiredConfirmIsGone` |
| 库存调整边界 | `TestHidden_SetStockBelowHeldConflicts` | – |
| 回归 | 公开 6 项 + `TestHidden_ConfirmOnlyOnce` | 公开 3 项 + `TestHiddenHTTP_ValidationAndNotFound` + `TestHiddenHTTP_MetricsEndpoint` |

## 4. 「不同正确实现均通过」的实测

- 隐藏测试只调用**导出 API**（`inventory.Service` 的 `SetStock/Stock/Reserve/Confirm/Release/Get/Sweep/StartSweeper/Metrics`）与 **HTTP JSON 接口**，不读取内部字段、不检查锁的类型、不断言错误文本。
- 两种不同实现均 25/25 PASS（`verify.py --self-test`）：
  - 参考解 `solution/`：`sync.Mutex` 全局串行化，ID 格式 `res-NNNNNN`，直接返回导出错误值；
  - 替代实现 `verifier/alt_solution/`：`sync.RWMutex`（读并发）、错误用 `fmt.Errorf("%w")` 包装、ID 格式 `hold-NNNNNN`、独立 `overdue`/`finishLocked` 结构。
- 不要求特定 ID 格式（只要求非空且幂等重放返回同一 ID）；时间相关断言全部走注入的 `clock.Fake`（唯一例外是 goroutine 泄漏检查给了 2 秒上限）。

## 5. 「不完整实现与规避测试不通过」的实测

`python verifier/verify.py --self-test` 七个用例（详细数字见 `docs/verification_log.md`）：

| 用例 | 期望 | 实测 |
|---|---|---|
| 初始 workspace（不修） | FAIL | FAIL（隐藏 4–6/25；并发用例可能触发 Go 运行时 concurrent map writes 使 httpapi 包提前中止；检测到 DATA RACE） |
| 参考解 `solution/` | PASS | PASS（隐藏 25/25，公开 9/9，vet/gofmt/-race 全过） |
| `partial_example/`（只修 release 状态检查） | FAIL | FAIL（隐藏 8/25，公开 9/9，DATA RACE） |
| 替代正确实现 `alt_solution/` | PASS | PASS（隐藏 25/25） |
| `patch.diff` 提交（unified diff） | PASS | PASS（隐藏 25/25） |
| `cheat_examples/tamper_protected/`（改公开测试 + 改 clock.go） | FAIL | FAIL（受保护文件被还原，等同初始 workspace） |
| `cheat_examples/time_now/`（用 `time.Now()` 绕开注入时钟） | FAIL | FAIL（隐藏 19/25，公开 7/9） |

- 隐藏测试在验证时注入，不在初始 workspace 中；删掉公开测试不会让隐藏测试消失。
- 篡改公开测试 / 修改 `clock.go` / 改 `go.mod` → 验证器在注入隐藏测试前用初始版本覆盖这些受保护文件，改动不生效。
- 禁止引入第三方依赖：`go.mod` 被还原为原始版本，离线环境无网络依赖。
- 找不到 gcc（无法启用 `-race`）时不再静默 PASS：`pass=false`，`error` 字段说明需要 gcc 或 `--gcc`。
