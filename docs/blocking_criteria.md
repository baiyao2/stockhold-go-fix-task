# Blocking Criteria · 判定逻辑

`verifier/verify.py` 的判定完全自动化，不依赖人工。2026-12-31 评审修订：支持 `patch.diff` 提交、`-race` 缺失时 fail-closed、增加 gofmt 检查与对抗/替代实现自测。

## PASS 条件（全部满足）

1. `go vet ./...` 退出码 0；
2. 构建成功（`go test -json` 中没有包级 `fail` 且无测试结果）；
3. 公开测试 9 项全部 `pass`（测试文件使用初始 workspace 的原始版本覆盖后运行）；
4. 隐藏测试 25 项全部 `pass`（验证时注入 `verifier/hidden_tests/`：inventory 17 + httpapi 8）；
5. 上述测试在 `-race` 下运行，无 `DATA RACE` 报告；**gcc 找不到时 `race_enabled=false`，直接判 FAIL**（`error` 字段提示安装 gcc 或 `--gcc <path>`），不会静默跳过竞态检测；
6. 受保护文件（`go.mod`、`internal/clock/clock.go`、两个公开测试文件）由验证器还原为初始版本。

`gofmt_ok` 与 `vet_ok` 一并写入结果 JSON，用于质量评分「代码规范 5 分」（gofmt 2 + vet 3），不单独作为 Blocking。

## FAIL 情形（任一）

- 空提交 / 初始 workspace；
- 只修部分缺陷（见 `verifier/partial_example/`）；
- 删改公开测试、`internal/clock/clock.go`、`go.mod`（验证器还原原始版本，见 `verifier/cheat_examples/tamper_protected/`）；
- 用 `time.Now()` 绕开注入时钟（见 `verifier/cheat_examples/time_now/` 与隐藏测试 `TestHidden_UsesInjectedClockNotWallClock`）；
- 引入第三方依赖或需要联网构建；
- `go vet` 有告警；
- 找不到 gcc（`-race` 无法启用）；
- 只交 `patch.diff` 但 diff 无法应用（验证器会报错退出）。

## 验证器流程

```
workspace ──复制──▶ scratch/work
submission（目录或 patch.diff 文件；目录内也可放 patch.diff）──覆盖 / 应用 unified diff──▶ scratch/work
受保护文件（go.mod、clock.go、公开测试）──还原──▶ scratch/work
hidden_tests ──注入──▶ scratch/work/internal/{inventory,httpapi}/hidden_verify_test.go
go vet ./...  +  gofmt -l .  +  go test -race -count=1 -json ./...
解析 JSON 事件 → 汇总 hidden/public 通过数 → PASS/FAIL + score/functional_points/gofmt_ok/race 字段
```

`patch.diff` 支持 git 风格 `a/`、`b/` 前缀的 unified diff，纯 Python 实现（不依赖 `patch`/`git` 命令），路径相对 `workspace/` 根目录；拒绝绝对路径与 `..`。

## 自测（`python verify.py --self-test`）

| 用例 | 预期 | 含义 |
|---|---|---|
| 初始 workspace | FAIL | 不完整实现不通过 |
| 参考解 `solution/` | PASS | 参考解通过（25/25） |
| `partial_example/`（只修 release） | FAIL | 部分修复不通过 |
| `alt_solution/`（RWMutex + 包装错误 + 不同 ID 格式） | PASS | 不同正确实现均通过（25/25） |
| `patch_example.diff`（unified diff 提交） | PASS | `patch.diff` 交付路径可用（25/25） |
| `cheat_examples/tamper_protected/` | FAIL | 篡改受保护文件无效 |
| `cheat_examples/time_now/` | FAIL | 绕开注入时钟被抓 |

自测结果写入 `verifier/self_test_result.json` 与 `docs/verification_log.md`。

> 说明：初始 workspace、partial、tamper 这些未加锁的提交在并发用例下可能触发 Go 运行时 `fatal error: concurrent map writes`，使 httpapi 测试包提前中止，因此这些失败用例的 hidden 通过数在 4–8/25 之间浮动，但 PASS/FAIL 判定稳定为 FAIL；参考解、替代实现、patch 提交的 25/25 判定稳定。
