# Blocking Criteria · 判定逻辑

`verifier/verify.py` 的判定完全自动化，不依赖人工。

## PASS 条件（全部满足）

1. `go vet ./...` 退出码 0；
2. 构建成功（`go test -json` 中没有包级 `fail` 且无测试结果）；
3. 公开测试 9 项全部 `pass`（测试文件使用初始 workspace 的原始版本覆盖后运行）；
4. 隐藏测试 16 项全部 `pass`（验证时注入 `verifier/hidden_tests/`）；
5. 上述测试在 `-race` 下运行，无 `DATA RACE` 报告（`-race` 报错会导致测试进程失败，对应测试记为 `fail`）。

## FAIL 情形（任一）

- 空提交 / 初始 workspace；
- 只修部分缺陷（见 `verifier/partial_example/`）；
- 删改公开测试、`internal/clock/clock.go`、`go.mod`（验证器还原原始版本）；
- 引入第三方依赖或需要联网构建；
- `go vet` 有告警；
- 用 `time.Now()` 绕开注入时钟（时间相关隐藏测试会失败）。

## 验证器流程

```
workspace ──复制──▶ scratch/work
solution/submission ──覆盖──▶ scratch/work
受保护文件（go.mod、clock.go、公开测试）──还原──▶ scratch/work
hidden_tests ──注入──▶ scratch/work/internal/{inventory,httpapi}/hidden_verify_test.go
go vet ./...  +  go test -race -count=1 -json ./...
解析 JSON 事件 → 汇总 hidden/public 通过数 → PASS/FAIL + score
```

## 自测（`python verify.py --self-test`）

| 用例 | 预期 | 含义 |
|---|---|---|
| 初始 workspace | FAIL | 不完整实现不通过 |
| 参考解 `solution/` | PASS | 参考解通过 |
| `partial_example/`（只修 release） | FAIL | 部分修复不通过 |

自测结果写入 `docs/verification_log.md`。
