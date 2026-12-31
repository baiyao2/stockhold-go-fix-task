# stockhold · Go 微服务缺陷修复题包

一道完整的「Go 微服务 · 缺陷修复」代码题：初始 workspace（能编译、能启动、公开测试全过但线上事故频发）→ 任务说明 → 参考解 → 自动 verifier（16 个隐藏测试 + 9 个公开回归测试 + `-race` + `go vet`）→ Rubric 与 Blocking Criteria → 来源与授权说明。

- 类型：缺陷修复（Bug Fixing）· 技术栈：Go 微服务（Go 1.27，仅标准库，零第三方依赖）· 难度：困难
- 对应订单：ClawHunt 18792「B5 缺陷修复·Go 微服务·困难（平台托管 $95）」
- 授权：MIT（覆盖 AI 模型训练与评测、允许改写加工）

## 交付物清单

| 路径 | 内容 |
|---|---|
| `task/TASK.md` | 任务说明：业务背景、运行方式、8 条用户报告的现象、修复要求与约束 |
| `workspace/` | 初始工作区：`cmd/stockhold`、`internal/clock`、`internal/inventory`、`internal/httpapi` + 公开测试（初始全过） |
| `solution/` | 参考解：修复后的 `internal/inventory/service.go` 与 `internal/httpapi/server.go`（可直接覆盖 workspace） |
| `verifier/verify.py` | 自动验证器：复制 workspace → 覆盖提交 → 还原受保护文件 → 注入隐藏测试 → `go vet` + `go test -race -count=1 -json ./...` → PASS/FAIL + JSON 结果 |
| `verifier/hidden_tests/` | 16 个隐藏测试（inventory 10 个 + httpapi 6 个），只走导出 API 与 HTTP 接口 |
| `verifier/partial_example/` | 只修 1 个缺陷的样例，用于证明「不完整实现不通过」 |
| `verifier/self_test_result.json` | `verify.py --self-test` 的机器可读结果 |
| `docs/rubric.md` | Rubric：14 条 Blocking Criteria、质量评分、缺陷→测试映射、「不同正确实现均通过」说明 |
| `docs/blocking_criteria.md` | 判定逻辑与反作弊设计 |
| `docs/source_and_license.md` | 来源与授权说明 |
| `docs/verification_log.md` | 验证日志（环境、命令、结果） |
| `LICENSE` | MIT |

## 快速开始

```bash
# 1) 初始工作区：编译 + 公开测试（应全部通过）
cd workspace
go vet ./... && go test ./...

# 2) 验证器自测（初始 FAIL、参考解 PASS、部分修复 FAIL）
cd ../verifier
python verify.py --self-test

# 3) 验证参考解（或任意提交目录）
python verify.py --workspace ../workspace --submission ../solution --out result.json
```

`verify.py` 需要 Go 1.27+ 与 Python 3.10+。Go 不在 PATH 时用 `--go <go 可执行文件路径>` 或环境变量 `GO_BIN` 指定。

## 缺陷设计（8 类）

| # | 缺陷 | 位置（初始代码） | 隐藏测试 |
|---|---|---|---|
| 1 | 并发预占 TOCTOU 超卖（读库存→判断→写回无串行化） | `service.go` Reserve / SetStock | `TestHidden_ConcurrentReserveNoOversell`、`TestHidden_StockInvariantsMixedWorkload`、`TestHiddenHTTP_ConcurrentNoOversell` |
| 2 | 幂等键在预占前占位，失败不回滚 → 补货后同 key 重试 404 | `service.go` Reserve | `TestHidden_IdempotencyAfterFailedReserve` |
| 3 | 幂等重放不校验请求体 → 同 key 不同 qty 返回旧预占 | `service.go` Reserve | `TestHidden_IdempotencyMismatch`、`TestHiddenHTTP_ReserveReplayAndMismatch` |
| 4 | 计数 `metrics` map 无锁并发写 → `DATA RACE` | `service.go` Reserve / Metrics | 全量 `go test -race` |
| 5 | Confirm 不检查过期 → 过期预占仍成交扣库存 | `service.go` Confirm | `TestHidden_ConfirmExpiredFails`、`TestHiddenHTTP_ExpiredConfirmIsGone` |
| 6 | Release 不检查状态 → 重复 release / 释放已确认预占导致 `held` 变负 | `service.go` Release | `TestHidden_ReleaseOnlyOnce`、`TestHiddenHTTP_ReleaseTwiceConflict` |
| 7 | Sweep 不检查状态、状态写成 `released` → 误伤 confirmed、重复扣 held、重复 sweep 不幂等 | `service.go` Sweep | `TestHidden_SweepExpiresOnlyOverdueHolds` |
| 8 | `StartSweeper` 忽略 ctx → goroutine 泄漏；HTTP 层 `ErrExpired` 未映射 → 500 | `service.go` StartSweeper、`httpapi/server.go` statusFor | `TestHidden_SweeperStopsOnCancel`、`TestHiddenHTTP_ExpiredConfirmIsGone` |

## 设计亮点

- **难度来自工程内部依赖，不是堆量**：同一份状态（stock / reservation / idempotency / metrics）被 Reserve、Confirm、Release、Sweep 与后台 sweeper 五个入口并发修改；修一个点容易引出另一个点（例如只给 Reserve 加锁、Confirm 仍可并发扣 `on_hand`）。
- **反作弊**：验证器在注入隐藏测试前，用初始版本覆盖 `go.mod`、`internal/clock/clock.go` 与两个公开测试文件；隐藏测试不在初始 workspace 中；禁止第三方依赖。
- **不同正确实现均通过**：隐藏测试只调用导出 API 与 HTTP JSON 接口，不读内部字段、不检查锁类型、不断言错误文本；`sync.Mutex` / `RWMutex` / store 事务 / actor 都能过。
- **可复现**：仅标准库，`go run ./cmd/stockhold` 即可启动；时间逻辑走注入的 `clock.Fake`，隐藏测试不依赖真实 sleep 时序（仅 goroutine 泄漏检查给了 2 秒上限）。
- **机器可读结果**：`verify.py --out result.json` 输出 `pass / score / hidden / public / failed_tests / race_detected / vet_ok` 等字段。

## 自测结果（`python verifier/verify.py --self-test`）

| 用例 | 结果 | hidden | public | vet | -race | score |
|---|---|---|---|---|---|---|
| 初始 workspace | FAIL | 4/16 | 9/9 | ok | 检测到 DATA RACE | 25.0 |
| 参考解 `solution/` | PASS | 16/16 | 9/9 | ok | 无 DATA RACE | 100.0 |
| `partial_example/`（只修 release） | FAIL | 6/16 | 9/9 | ok | 检测到 DATA RACE | 37.5 |

完整日志见 `docs/verification_log.md`，机器可读结果见 `verifier/self_test_result.json`。
