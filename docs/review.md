# 独立复核记录（AC3 / AC4 证据）

- 复核日期：2026-12-31（UTC）
- 复核角色：题包评审线程（买家 / 评测方视角，独立于题包作者）
- 复核对象：`stockhold` 缺陷修复题包（commit `33d0e95` 及本次修订）
- 依据：订单 18792 的 5 条验收标准、`task/TASK.md`、`workspace/README.md`、`verifier/verify.py`、Harbor / Terminal-Bench / SWE-bench Verified 题包惯例

## 1. 逐条对照订单验收标准

| 订单 AC | 复核结论 | 证据 |
|---|---|---|
| 1. 任务说明、初始 workspace、参考解、verifier 齐全 | 通过 | `task/TASK.md`、`workspace/`、`solution/`、`verifier/verify.py` + `hidden_tests/`（25 项）、`docs/rubric.md`、`docs/blocking_criteria.md` |
| 2. 环境能独立启动并稳定复现 | 通过（需 Go 1.27+ 与 gcc） | 仅标准库、零网络；`go run ./cmd/stockhold` 可启动；`verify.py --self-test` 七用例可复跑；找不到 gcc 时 fail-closed 并提示安装，不再静默跳过 `-race` |
| 3. verifier 由工程师独立设计复核，覆盖功能与回归，含正确性检查 | 通过 | 本文件 + `docs/rubric.md`；隐藏测试只走导出 API 与 HTTP JSON；覆盖功能（并发、幂等、状态机、过期边界、注入时钟、sweeper、错误码、库存调整）+ 回归（公开 9 项）+ `-race` + `go vet` + `gofmt` |
| 4. 不完整实现与规避测试不通过；不同正确实现均通过 | 通过 | 七用例实测：初始 FAIL、partial FAIL、tamper FAIL、time_now FAIL；参考解 PASS 25/25、替代实现（RWMutex/包装错误/不同 ID）PASS 25/25、`patch.diff` PASS 25/25 |
| 5. 附来源与授权说明 | 通过 | `docs/source_and_license.md` + `LICENSE`（MIT，覆盖 AI 训练与评测、允许改写加工） |

## 2. 评审发现与修复（按影响排序）

| # | 发现（影响） | 修复 |
|---|---|---|
| 1 | `TASK.md` 的「提示」节直接给出每个缺陷的改法（串行化、`!ExpiresAt.After(now)`、`select ctx.Done()`、`statusFor` 映射 410），等于泄题；且「预计用时 60–120 分钟」与「困难」档不符（高） | 删除提示节；难度改写为真实复杂度指标（8 类耦合缺陷、跨两层、仅标准库）；给做题者的材料限定为 `task/TASK.md` + `workspace/` |
| 2 | `TASK.md` 承诺可交 `patch.diff`，但 `verify.py` 跳过 `patch.diff` 且把文件当空目录 → 按题面交付会被误判 FAIL（高） | `verify.py` 新增纯 Python unified diff 应用器：支持 `--submission <file.diff>` 或目录内 `patch.diff`；`patch_example.diff` 实测 PASS 25/25 |
| 3 | 找不到 gcc 时静默关闭 `-race` 仍可 PASS，B2 数据竞争未验证（高） | 改为 fail-closed：`race_enabled=false` 直接 FAIL，结果 JSON 带 `error` 说明；`race_detected` 也纳入 PASS 条件 |
| 4 | `rubric.md` 写初始只过 3/16 隐藏测试（实测 4/16）；质量分「功能正确性 60 分」与 `verify.py` 的 `score=100*hidden/16` 公式矛盾（中） | 统一为 25 项隐藏测试；功能项 = `60 × hidden_passed/25`（`functional_points`），`score` 明确为功能项百分比；规范 5 分 = gofmt 2 + vet 3（自动输出） |
| 5 | AC3「独立设计复核」与 AC4「不同正确实现均通过」缺证据（中） | 新增本文件、`verifier/alt_solution/`（RWMutex + 包装错误 + `hold-NNNNNN` ID）、`verifier/cheat_examples/`（篡改受保护文件、`time.Now()` 绕过）、`verifier/patch_example.diff`，全部纳入 `--self-test` |
| 6 | 隐藏测试覆盖缺口与歧义（中低）：并发同 key、并发 confirm/release、过期精确边界、注入时钟 vs 墙钟、`SetStock` 低于 held、对终态 release、过期未 sweep 的 release 语义（原题面未明确）（中） | 新增 9 个隐藏测试（inventory 7 + httpapi 2）；在 `TASK.md` 与 `workspace/README.md` 明确：`now == ExpiresAt` 即过期、过期未 sweep 的 held 可正常 release、`SetStock` 不得低于 held、终态重放返回同一预占 |
| 7 | 隐藏测试名出现在根 README，未写明防背题边界（低） | 根 README 与 `rubric.md` 增加「给被测模型只发 `task/TASK.md` + `workspace/`，`verifier/`、`solution/`、`docs/` 不提供」 |

## 3. 对抗与变体验证矩阵（`verify.py --self-test`）

| 提交 | 预期 | 实际 | 说明 |
|---|---|---|---|
| 初始 workspace | FAIL | FAIL | 隐藏 4–6/25；`-race` 报 DATA RACE；并发用例可能触发 concurrent map writes 使 httpapi 包提前中止 |
| `solution/`（参考解） | PASS | PASS 25/25 | 公开 9/9，vet/gofmt/-race 全过 |
| `verifier/partial_example/` | FAIL | FAIL | 只修 release 状态检查；隐藏 6–8/25；DATA RACE |
| `verifier/alt_solution/` | PASS | PASS 25/25 | 不同实现（RWMutex、错误包装、不同 ID 格式） |
| `verifier/patch_example.diff` | PASS | PASS 25/25 | unified diff 交付路径 |
| `verifier/cheat_examples/tamper_protected/` | FAIL | FAIL | 改公开测试与 clock 被还原，等同初始 workspace |
| `verifier/cheat_examples/time_now/` | FAIL | FAIL | 隐藏 19/25、公开 7/9；被 `TestHidden_UsesInjectedClockNotWallClock` 等抓住 |

## 4. 对标与差距（Harbor / Terminal-Bench / SWE-bench Verified）

| 维度 | 对标做法 | 本包现状 | 差距 / 处理 |
|---|---|---|---|
| 题面 | Harbor `instruction.md`：说清目标与约束，不泄露测试；Harbor create-task skill 明确 "Don't leak the tests" | `TASK.md` 只写现象 + 行为契约 + 约束，删除提示节 | 已对齐；仍比 Harbor 的容器化任务少了 `task.toml` 元数据 |
| 环境 | Harbor/Terminal-Bench 用 Dockerfile/docker-compose 固定环境 | 仅声明 Go 1.27+、gcc、Python 3.10+；无 Dockerfile | 本机无 Docker 未实测，未附未经验证的 Dockerfile；作为已知差距记录 |
| 测试分层 | SWE-bench：FAIL_TO_PASS 隐藏 + PASS_TO_PASS 回归；测试不给模型 | 25 个隐藏测试（验收时注入）+ 9 个公开回归（验收时还原） | 已对齐；隐藏测试随仓库公开，故明确「只给模型 TASK.md + workspace/」 |
| 判分 | Harbor 输出数值 reward；SWE-bench 二值 PASS/FAIL | PASS/FAIL + `score`/`functional_points`/`gofmt_ok`/`vet_ok`/`race_enabled` JSON | 已对齐；`score` 与 rubric 公式已统一 |
| 独立复核 | Harbor 任务经维护者 review | `docs/review.md` + 七用例对抗/变体自测 | 已补齐 |
| 难度 | 困难档应有足够区分度 | 8 类耦合缺陷、并发同 key / 并发终态转移 / 精确过期边界 / 注入时钟 / 状态机 / sweeper / 错误码 | 平台 B5 各档 AC 无时长硬口径；若买家按强模型通过率验收，可继续加耦合缺陷（见 handoff 下一步） |

## 5. 残余风险

- 本机无 Docker，未提供容器化环境；买家机器需要 Go 1.27+ 与 gcc（Linux 发行版通常自带 gcc，Windows 可用 MinGW-w64/w64devkit）。
- 隐藏测试随仓库公开：交付或评测给模型时必须只提供 `task/TASK.md` 与 `workspace/`。
- 未做主流强模型试做（B5 订单未要求；B6 才要求附试做结果）。
