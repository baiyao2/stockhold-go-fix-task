# 验证日志

## 环境

- 日期：2026-12-31（UTC）
- Go：go1.27.5 windows/amd64
- C 编译器（`-race` 需要）：gcc 16.2.0（w64devkit 2.12.1，x86_64-w64-mingw32）
- Python：3.12.10
- 依赖：题包只用 Go 标准库；`verify.py` 只用 Python 标准库

## 命令

```bash
cd verifier
python verify.py --self-test --out self_test_result.json
```

## 结果（`verify.py --self-test`，2026-12-31 评审修订后）

| 用例 | 期望 | 实际 | hidden | public | vet | gofmt | -race | score | functional_points | 用时 |
|---|---|---|---|---|---|---|---|---|---|---|
| 初始 workspace | FAIL | FAIL | 5/25 | 9/9 | ok | ok | 启用，检测到 DATA RACE | 20.0 | 12.0 | 19.0s（含首次编译标准库） |
| 参考解 `solution/` | PASS | PASS | 25/25 | 9/9 | ok | ok | 启用，无 DATA RACE | 100.0 | 60.0 | 5.7s |
| `partial_example/`（只修 release） | FAIL | FAIL | 6/25 | 6/9 | ok | ok | 启用，检测到 DATA RACE | 24.0 | 14.4 | 5.9s |
| 替代正确实现 `alt_solution/` | PASS | PASS | 25/25 | 9/9 | ok | ok | 启用，无 DATA RACE | 100.0 | 60.0 | 4.8s |
| `patch_example.diff`（unified diff） | PASS | PASS | 25/25 | 9/9 | ok | ok | 启用，无 DATA RACE | 100.0 | 60.0 | 4.9s |
| `cheat_examples/tamper_protected/` | FAIL | FAIL | 6/25 | 9/9 | ok | ok | 启用，检测到 DATA RACE | 24.0 | 14.4 | 5.7s |
| `cheat_examples/time_now/` | FAIL | FAIL | 19/25 | 7/9 | ok | ok | 启用，无 DATA RACE | 50.0 | 30.0 | 3.9s |

`SELF_TEST OK`

> 失败用例的 hidden 通过数在 4–8/25 之间浮动：初始 workspace、partial、tamper 未加锁，并发用例可能触发 Go 运行时 `fatal error: concurrent map writes`，使 httpapi 测试包提前中止（此时 public 显示 6/9、hidden 少 2 项）。PASS/FAIL 判定与参考解/替代实现/patch 的 25/25 稳定不变。

## 初始 workspace 通过的隐藏测试（回归基线）

本次运行 5 项：

- `TestHidden_IdempotentReplayReturnsSameReservation`（同 key 同 body 重放本来就是好的）
- `TestHidden_ConfirmOnlyOnce`（重复 confirm 被 `status != held` 挡住）
- `TestHidden_SetStockBelowHeldConflicts`（初始 SetStock 已有 held 上限检查）
- `TestHiddenHTTP_ValidationAndNotFound`
- `TestHiddenHTTP_MetricsEndpoint`

其余 20 项失败，覆盖缺陷 1–8 与新增边界：

`TestHidden_ConcurrentReserveNoOversell`、`TestHidden_IdempotencyMismatch`、`TestHidden_IdempotencyAfterFailedReserve`、`TestHidden_ConfirmExpiredFails`、`TestHidden_SweepExpiresOnlyOverdueHolds`、`TestHidden_ReleaseOnlyOnce`、`TestHidden_SweeperStopsOnCancel`、`TestHidden_StockInvariantsMixedWorkload`、`TestHidden_ConcurrentSameKeyCreatesOnce`、`TestHidden_ConcurrentTerminalTransitions`、`TestHidden_ExpiryExactBoundary`、`TestHidden_UsesInjectedClockNotWallClock`、`TestHidden_TerminalStateGuards`、`TestHidden_ReleaseOverdueHeldAllowed`、`TestHiddenHTTP_ReserveReplayAndMismatch`、`TestHiddenHTTP_ExpiredConfirmIsGone`、`TestHiddenHTTP_ReleaseTwiceConflict`、`TestHiddenHTTP_ConcurrentNoOversell`、`TestHiddenHTTP_ReleaseConfirmedConflict`、`TestHiddenHTTP_ConcurrentSameKey`。

## 参考解改了什么

- `solution/internal/inventory/service.go`
  - `Service` 加 `sync.Mutex`，串行化全部「读 → 判断 → 写」与 `metrics`；
  - `Reserve`：幂等命中时校验 `sku/qty`（不一致 → `ErrIdempotencyMismatch`），不再在预占前写占位 key（失败不烧 key）；
  - `Confirm`：`held` 且 `!ExpiresAt.After(now)` → 释放 `held` 一次、标 `expired`、返回 `ErrExpired`；
  - `Release`：仅 `held` 可、只一次；终态 → `ErrConflict`；对已过期但未 sweep 的 `held` 正常释放为 `released`；
  - `Sweep`：只处理 `held` 且过期 → 标 `expired`、释放 `held` 一次；重复 sweep 幂等；不触碰 `confirmed`；
  - `StartSweeper`：`select ctx.Done()` 与 ticker，`Sweep(ctx)`；
  - `Stock/Get/SetStock/Metrics` 加锁。
- `solution/internal/httpapi/server.go`
  - `statusFor` 增加 `ErrExpired` → `410 Gone`。

## 替代正确实现（`verifier/alt_solution/`）

- `service.go` 用 `sync.RWMutex`（读并发、写互斥），错误用 `fmt.Errorf("%w")` 包装，ID 格式 `hold-%06d`，`overdue`/`finishLocked` 独立结构；
- `server.go` 用 `if errors.Is` 链映射状态码；
- 与参考解实现不同但 25/25 PASS，证明隐藏测试只依赖导出 API 与 HTTP JSON 契约。

## 对抗样例

- `verifier/cheat_examples/tamper_protected/`：把公开测试改成空测试、把 `clock.Fake.Advance` 改成空操作。验证器还原受保护文件后与初始 workspace 等价 → FAIL（6/25）。
- `verifier/cheat_examples/time_now/`：在参考解基础上把 `Confirm`/`Sweep` 的过期判断改成 `time.Now()`。隐藏 19/25、公开 7/9 → FAIL；`TestHidden_UsesInjectedClockNotWallClock` 同时覆盖「假时钟未过期但墙钟已过期」与「假时钟已过期但墙钟未过期」两个方向。

## `patch.diff` 支持

- `verifier/patch_example.diff` 是从 `workspace/` 到 `solution/` 的 unified diff（`a/internal/...` / `b/internal/...` 路径）。
- `python verify.py --submission patch_example.diff` → PASS 25/25；目录内放 `patch.diff` 同样支持。
- 纯 Python 实现，不依赖 `patch`/`git` 命令；拒绝绝对路径与 `..`。

## `-race` fail-closed

- 找不到 gcc 时 `race_enabled=false`、`pass=false`、`error` 字段提示安装 gcc 或传 `--gcc <path>`；不再静默关闭竞态检测判 PASS。

## 复现

```bash
# 初始工作区：公开测试通过（基线）
cd workspace && go vet ./... && go test ./...

# 自测七连（初始 FAIL / 参考解 PASS / partial FAIL / alt PASS / patch PASS / tamper FAIL / time_now FAIL）
cd ../verifier && python verify.py --self-test

# 单独验证参考解
python verify.py --workspace ../workspace --submission ../solution --out result.json

# 单独验证 patch.diff
python verify.py --workspace ../workspace --submission patch_example.diff --out result.json
```

## 备注

- 首次 `-race` 运行需要编译带竞态检测的标准库（约 50 秒），之后复用系统临时目录下的 `stockhold-verify-gocache`，单次约 5 秒。
- `-race` 是缺陷 6（DATA RACE）的验证手段；Linux/macOS 安装 gcc 即可，Windows 需 MinGW-w64/w64devkit。
- 验证器在注入隐藏测试前会用初始版本覆盖 `go.mod`、`internal/clock/clock.go`、两个公开测试文件，篡改无效。
- 独立复核记录见 `docs/review.md`。
