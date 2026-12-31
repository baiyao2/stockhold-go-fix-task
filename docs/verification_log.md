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

## 结果（`verify.py --self-test`）

| 用例 | 期望 | 实际 | hidden | public | vet | -race | score | 用时 |
|---|---|---|---|---|---|---|---|---|
| 初始 workspace | FAIL | FAIL | 4/16 | 9/9 | ok | 启用，检测到 DATA RACE | 25.0 | 61.5s（含首次编译标准库） |
| 参考解 `solution/` | PASS | PASS | 16/16 | 9/9 | ok | 启用，无 DATA RACE | 100.0 | 5.0s |
| `partial_example/`（只修 release） | FAIL | FAIL | 6/16 | 9/9 | ok | 启用，检测到 DATA RACE | 37.5 | 6.2s |

`SELF_TEST OK`

## 初始 workspace 通过的 4 个隐藏测试（回归基线）

- `TestHidden_IdempotentReplayReturnsSameReservation`（同 key 同 body 重放本来就是好的）
- `TestHidden_ConfirmOnlyOnce`（重复 confirm 被 `status != held` 挡住）
- `TestHiddenHTTP_ValidationAndNotFound`
- `TestHiddenHTTP_MetricsEndpoint`

其余 12 个隐藏测试全部失败，覆盖缺陷 1–8：

`TestHidden_ConcurrentReserveNoOversell`、`TestHidden_IdempotencyMismatch`、`TestHidden_IdempotencyAfterFailedReserve`、`TestHidden_ConfirmExpiredFails`、`TestHidden_SweepExpiresOnlyOverdueHolds`、`TestHidden_ReleaseOnlyOnce`、`TestHidden_SweeperStopsOnCancel`、`TestHidden_StockInvariantsMixedWorkload`、`TestHiddenHTTP_ReserveReplayAndMismatch`、`TestHiddenHTTP_ExpiredConfirmIsGone`、`TestHiddenHTTP_ReleaseTwiceConflict`、`TestHiddenHTTP_ConcurrentNoOversell`。

## partial_example 通过的 6 个隐藏测试

在初始 4 个基础上新增 `TestHidden_ReleaseOnlyOnce`、`TestHiddenHTTP_ReleaseTwiceConflict`，证明隐藏测试逐项独立、部分修复只能点亮对应项，Blocking 不全过即 FAIL。

## 参考解改了什么

- `solution/internal/inventory/service.go`
  - `Service` 加 `sync.Mutex`，串行化全部「读 → 判断 → 写」与 `metrics`；
  - `Reserve`：幂等命中时校验 `sku/qty`（不一致 → `ErrIdempotencyMismatch`），不再在预占前写占位 key（失败不烧 key）；
  - `Confirm`：`held` 且 `!ExpiresAt.After(now)` → 释放 `held` 一次、标 `expired`、返回 `ErrExpired`；
  - `Release`：仅 `held` 可、只一次；终态 → `ErrConflict`；
  - `Sweep`：只处理 `held` 且过期 → 标 `expired`、释放 `held` 一次；重复 sweep 幂等；不触碰 `confirmed`；
  - `StartSweeper`：`select ctx.Done()` 与 ticker，`Sweep(ctx)`；
  - `Stock/Get/SetStock/Metrics` 加锁。
- `solution/internal/httpapi/server.go`
  - `statusFor` 增加 `ErrExpired` → `410 Gone`。

## 复现

```bash
# 初始工作区：公开测试通过（基线）
cd workspace && go vet ./... && go test ./...

# 自测三连（初始 FAIL / 参考解 PASS / partial FAIL）
cd ../verifier && python verify.py --self-test

# 单独验证参考解
python verify.py --workspace ../workspace --submission ../solution --out result.json
```

## 备注

- 首次 `-race` 运行需要编译带竞态检测的标准库（约 50 秒），之后复用系统临时目录下的 `stockhold-verify-gocache`，单次约 5 秒。
- 验证器在找不到 C 编译器时会自动关闭 `-race`（结果里 `race_enabled=false`）；找到 gcc 时自动启用。`-race` 是缺陷 6（DATA RACE）的验证手段，建议在装有 gcc 的 Linux/macOS 或带 MinGW-w64 的 Windows 上运行。
- 验证器在注入隐藏测试前会用初始版本覆盖 `go.mod`、`internal/clock/clock.go`、两个公开测试文件，篡改无效。
