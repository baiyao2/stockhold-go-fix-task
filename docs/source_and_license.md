# 来源与授权说明

## 来源

- 本任务包（`workspace/` 初始代码、`solution/` 参考解、`verifier/` 验证器与隐藏测试、`task/` 任务说明、`docs/` 文档）为 2026-12-31 原创编写，未复制任何第三方代码、数据或文档。
- 业务场景（库存预占、幂等键、TTL 过期、sweeper）为通用电商后端模式，属公有领域常识；代码实现、缺陷设计、测试断言均为原创。
- 不包含真实生产数据、有效凭证、个人隐私或无权对外交付的第三方内容。
- 无外部依赖：`workspace/go.mod` 只声明 module 与 Go 版本，全部代码仅使用 Go 标准库。

## 运行环境

- Go 1.27+（开发与验证使用 Go 1.27.5 windows/amd64）。Go 工具链本身为 BSD-3-Clause 许可，仅作为运行环境，不随本任务包分发。
- 支持 Windows / Linux / macOS；验证脚本 `verifier/verify.py` 使用 Python 3.10+ 标准库。

## 授权

- 本任务包以 MIT 许可发布，见仓库根目录 `LICENSE`。
- 授权范围覆盖：用于 AI 模型训练与评测、改写、再分发与商业使用（满足订单「授权覆盖 AI 模型训练与评测并允许改写加工」的合规要求）。
- 交付物均为纯文本代码与 Markdown 文档，无图片、音频、视频素材。

## 与订单要求的对应

| 订单要求 | 交付物 |
|---|---|
| 一道完整的「Go 微服务·缺陷修复」题：任务说明、初始 workspace、参考解、verifier 齐全 | `task/TASK.md`、`workspace/`、`solution/`、`verifier/` |
| 环境能独立启动并稳定复现 | `workspace/` 仅标准库，`go run ./cmd/stockhold` 即可启动；`go test ./...` 离线可跑；`verify.py` 在无 gcc 时 fail-closed |
| verifier 由工程师独立设计复核，覆盖功能与回归、含正确性检查 | `docs/review.md`（独立复核记录）+ `verifier/verify.py` + 25 个隐藏测试 + 9 个公开回归测试 + `-race` + `go vet` + `gofmt` |
| 不完整实现与规避测试不通过；不同正确实现均通过 | `docs/rubric.md` 第 4、5 节 + 七用例自测：`partial_example`、`cheat_examples/`、`alt_solution/`、`patch_example.diff` |
| 附来源与授权说明 | 本文件 + `LICENSE` |
