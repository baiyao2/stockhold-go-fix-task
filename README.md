# stockhold · Go 微服务缺陷修复题包

一道完整的「Go 微服务 · 缺陷修复」代码题：初始 workspace（能编译、能启动、公开测试全过但线上事故频发）→ 任务说明 → 参考解 → 自动 verifier（25 个隐藏测试 + 9 个公开回归测试 + `-race` + `go vet` + `gofmt`）→ Rubric 与 Blocking Criteria → 独立复核记录 → 来源与授权说明。

- 类型：缺陷修复（Bug Fixing）· 技术栈：Go 微服务（Go 1.27，仅标准库，零第三方依赖）· 难度：困难（8 类耦合缺陷，跨 `inventory` 与 `httpapi` 两层）
- 对应订单：ClawHunt 18792「B5 缺陷修复·Go 微服务·困难（平台托管 $95）」
- 授权：MIT（覆盖 AI 模型训练与评测、允许改写加工）

> **防背题**：给被测模型的材料只有 `task/TASK.md` 与 `workspace/`；`verifier/`（含隐藏测试、参考解、替代实现）、`solution/`、`docs/` 不提供给被测模型。

## 交付物清单

| 路径 | 内容 |
|---|---|
| `task/TASK.md` | 任务说明：业务背景、运行方式、8 条用户报告的现象、目标行为契约、约束与交付方式（不含改法提示） |
| `workspace/` | 初始工作区：`cmd/stockhold`、`internal/clock`、`internal/inventory`、`internal/httpapi` + 9 个公开测试（初始全过） |
| `solution/` | 参考解：修复后的 `internal/inventory/service.go` 与 `internal/httpapi/server.go`（可直接覆盖 workspace） |
| `verifier/verify.py` | 自动验证器：复制 workspace → 覆盖提交（目录或 `patch.diff`）→ 还原受保护文件 → 注入隐藏测试 → `go vet` + `gofmt -l` + `go test -race -count=1 -json ./...` → PASS/FAIL + JSON 结果 |
| `verifier/hidden_tests/` | 25 个隐藏测试（inventory 17 + httpapi 8），只走导出 API 与 HTTP 接口 |
| `verifier/partial_example/` | 只修 1 个缺陷的样例，用于证明「不完整实现不通过」 |
| `verifier/alt_solution/` | 第二种正确实现（`sync.RWMutex` + 错误包装 + 不同 ID 格式），证明「不同正确实现均通过」 |
| `verifier/patch_example.diff` | unified diff 提交样例，证明 `patch.diff` 交付路径可用 |
| `verifier/cheat_examples/` | 对抗样例：篡改公开测试/`clock.go`、用 `time.Now()` 绕开注入时钟 |
| `verifier/self_test_result.json` | `verify.py --self-test` 的机器可读结果（七用例） |
| `docs/rubric.md` | Rubric：16 条 Blocking Criteria、质量评分（60+15+10+10+5）、隐藏测试→缺陷映射、防背题边界 |
| `docs/blocking_criteria.md` | 判定逻辑与反作弊设计（含 `-race` fail-closed、`patch.diff` 支持） |
| `docs/review.md` | 独立复核记录（AC1–AC5 对照、发现与修复、对抗/变体验证矩阵、对标与差距） |
| `docs/source_and_license.md` | 来源与授权说明 |
| `docs/verification_log.md` | 验证日志（环境、命令、七用例结果） |
| `LICENSE` | MIT |

## 快速开始

```bash
# 1) 初始工作区：编译 + 公开测试（应全部通过）
cd workspace
go vet ./... && go test ./...

# 2) 验证器自测（七用例）
cd ../verifier
python verify.py --self-test

# 3) 验证参考解（或任意提交目录 / patch.diff）
python verify.py --workspace ../workspace --submission ../solution --out result.json
python verify.py --workspace ../workspace --submission patch_example.diff --out result.json
```

`verify.py` 需要 Go 1.27+、Python 3.10+ 与 C 编译器（`-race` 必需；找不到 gcc 时直接判 FAIL 并提示，可用 `--gcc <path>` 或环境变量 `GCC_BIN` 指定；`--go` 或 `GO_BIN` 指定 Go）。

## 缺陷设计（8 类 + 边界契约）

| # | 缺陷 | 位置（初始代码） | 隐藏测试 |
|---|---|---|---|
| 1 | 并发预占 TOCTOU 超卖（读库存→判断→写回无串行化） | `service.go` Reserve / SetStock | `TestHidden_ConcurrentReserveNoOversell`、`TestHidden_StockInvariantsMixedWorkload`、`TestHidden_ConcurrentTerminalTransitions`、`TestHiddenHTTP_ConcurrentNoOversell` |
| 2 | 幂等键在预占前占位，失败不回滚 → 补货后同 key 重试 404 | `service.go` Reserve | `TestHidden_IdempotencyAfterFailedReserve` |
| 3 | 幂等重放不校验请求体 → 同 key 不同 qty/sku 返回旧预占；并发同 key 重复创建 | `service.go` Reserve | `TestHidden_IdempotencyMismatch`、`TestHidden_ConcurrentSameKeyCreatesOnce`、`TestHiddenHTTP_ReserveReplayAndMismatch`、`TestHiddenHTTP_ConcurrentSameKey` |
| 4 | 计数 `metrics` map 无锁并发写 → `DATA RACE` | `service.go` Reserve / Metrics | 全量 `go test -race` |
| 5 | Confirm 不检查过期 → 过期预占仍成交扣库存；边界 `now == ExpiresAt` 未处理 | `service.go` Confirm | `TestHidden_ConfirmExpiredFails`、`TestHidden_ExpiryExactBoundary`、`TestHidden_UsesInjectedClockNotWallClock`、`TestHiddenHTTP_ExpiredConfirmIsGone` |
| 6 | Release 不检查状态 → 重复 release / 释放已确认预占导致 `held` 变负 | `service.go` Release | `TestHidden_ReleaseOnlyOnce`、`TestHidden_TerminalStateGuards`、`TestHidden_ReleaseOverdueHeldAllowed`、`TestHiddenHTTP_ReleaseTwiceConflict`、`TestHiddenHTTP_ReleaseConfirmedConflict` |
| 7 | Sweep 不检查状态、状态写成 `released` → 误伤 confirmed、重复扣 held、重复 sweep 不幂等 | `service.go` Sweep | `TestHidden_SweepExpiresOnlyOverdueHolds` |
| 8 | `StartSweeper` 忽略 ctx → goroutine 泄漏；HTTP 层 `ErrExpired` 未映射 → 500 | `service.go` StartSweeper、`httpapi/server.go` statusFor | `TestHidden_SweeperStopsOnCancel`、`TestHiddenHTTP_ExpiredConfirmIsGone` |
| 边界 | `SetStock` 不得低于 held；终态不可再转移；并发 confirm/release 只一个成功 | `service.go` SetStock / 状态机 | `TestHidden_SetStockBelowHeldConflicts`、`TestHidden_TerminalStateGuards`、`TestHidden_ConcurrentTerminalTransitions` |

## 设计亮点

- **难度来自工程内部依赖，不是堆量**：同一份状态（stock / reservation / idempotency / metrics）被 Reserve、Confirm、Release、Sweep 与后台 sweeper 五个入口并发修改；修一个点容易引出另一个点（例如只给 Reserve 加锁、Confirm 仍可并发扣 `on_hand`；只修顺序逻辑、并发同 key 仍会创建两次）。
- **题面不泄题**：`TASK.md` 只写现象与目标行为契约，不给出改法、不列隐藏测试名；给被测模型的材料只有 `TASK.md` + `workspace/`。
- **反作弊**：验证器在注入隐藏测试前，用初始版本覆盖 `go.mod`、`internal/clock/clock.go` 与两个公开测试文件；隐藏测试不在初始 workspace 中；禁止第三方依赖；`-race` 缺失时 fail-closed。
- **不同正确实现均通过**：隐藏测试只调用导出 API 与 HTTP JSON 接口，不读内部字段、不检查锁类型、不断言错误文本；参考解（Mutex）与替代实现（RWMutex + 错误包装 + `hold-` ID）均 25/25 PASS。
- **交付路径完整**：支持修改后的工作区目录或 `patch.diff`（unified diff）；验证器用纯 Python 应用 patch。
- **可复现**：仅标准库，`go run ./cmd/stockhold` 即可启动；时间逻辑走注入的 `clock.Fake`，隐藏测试不依赖真实 sleep 时序（仅 goroutine 泄漏检查给了 2 秒上限）。

## 自测结果（`python verifier/verify.py --self-test`）

| 用例 | 结果 | hidden | public | vet | gofmt | -race | score |
|---|---|---|---|---|---|---|---|
| 初始 workspace | FAIL | 4–6/25 | 6–9/9 | ok | ok | 检测到 DATA RACE | 16–24 |
| 参考解 `solution/` | PASS | 25/25 | 9/9 | ok | ok | 无 DATA RACE | 100.0 |
| `partial_example/`（只修 release） | FAIL | 6–8/25 | 6–9/9 | ok | ok | 检测到 DATA RACE | 24–32 |
| 替代实现 `alt_solution/` | PASS | 25/25 | 9/9 | ok | ok | 无 DATA RACE | 100.0 |
| `patch_example.diff` | PASS | 25/25 | 9/9 | ok | ok | 无 DATA RACE | 100.0 |
| `cheat_examples/tamper_protected/` | FAIL | 4–6/25 | 6–9/9 | ok | ok | 检测到 DATA RACE | 16–24 |
| `cheat_examples/time_now/` | FAIL | 19/25 | 7/9 | ok | ok | 无 DATA RACE | 50.0 |

> 未加锁的失败用例在并发下可能触发 Go 运行时 `concurrent map writes` 使 httpapi 包提前中止，因此通过数有小幅浮动，PASS/FAIL 判定稳定。完整日志见 `docs/verification_log.md`，机器可读结果见 `verifier/self_test_result.json`，独立复核见 `docs/review.md`。
