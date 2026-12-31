# stockhold · 库存预占微服务（初始工作区）

Go 1.27，仅标准库，零第三方依赖。默认监听 `:8080`。

## 运行

```bash
go vet ./...
go test ./...            # 公开测试
go test -race ./...      # 竞态检测
go run ./cmd/stockhold -addr :8080 -sweep-interval 100ms
```

启动后内置一个演示 SKU：`demo-sku`，`on_hand = 10`。

## HTTP API

| 方法 | 路径 | 请求体 | 成功响应 |
|---|---|---|---|
| GET | `/healthz` | – | `200 {"status":"ok"}` |
| GET | `/metrics` | – | `200 text/plain`，每行 `计数器 数值`（如 `reserve_total 1`） |
| POST | `/v1/stock` | `{"sku":"sku-a","on_hand":10}` | `200 Stock` |
| GET | `/v1/stock/{sku}` | – | `200 Stock`，未知 SKU `404` |
| POST | `/v1/reservations` | `{"sku":"sku-a","qty":2,"ttl_seconds":60,"idempotency_key":"k1"}` | 新建 `201 Reservation`；幂等重放 `200 Reservation`（同一 id） |
| GET | `/v1/reservations/{id}` | – | `200 Reservation`，不存在 `404` |
| POST | `/v1/reservations/{id}/confirm` | – | `200 Reservation`（`status=confirmed`） |
| POST | `/v1/reservations/{id}/release` | – | `200 Reservation`（`status=released`） |

`Stock`：`{"sku":"sku-a","on_hand":10,"held":2,"available":8}`

`Reservation`：`{"id":"res-000001","sku":"sku-a","qty":2,"status":"held","created_at":"...","expires_at":"..."}`

### 错误码

| 条件 | 领域错误 | HTTP |
|---|---|---|
| 参数非法（空 sku、qty<=0、ttl<=0、负库存） | `ErrInvalid` | 400 |
| 资源不存在（未知 sku / 预占） | `ErrNotFound` | 404 |
| 库存不足 / 非法状态转移 / 幂等键冲突 | `ErrConflict` / `ErrIdempotencyMismatch` | 409 |
| 预占已过期仍尝试 confirm | `ErrExpired` | 410 |

## 领域规则（目标行为）

- 库存：`available = on_hand - held`；`held >= 0`，`available >= 0`。`SetStock` 不得把 `on_hand` 调到低于当前 `held`，否则返回 `ErrConflict`（HTTP 409）且库存不变。
- 预占状态机：`held → confirmed | released | expired`，终态不可再转移；对终态的 confirm/release 返回 `ErrConflict`（HTTP 409）。
- 预占成功：`held += qty`；confirm：`held -= qty` 且 `on_hand -= qty`；release / expire：`held -= qty`。
- TTL 过期以注入的 `clock.Clock` 判断：`!ExpiresAt.After(now)` 即过期（`now >= ExpiresAt` 即过期，边界时刻算过期）。
- 过期但尚未被 sweep 的 `held` 预占仍可 release，按普通 release 处理（返回 `released`，HTTP 200）。
- 幂等键：同 key 同请求体返回同一预占（`created=false`，不因预占已进入终态而改变）；同 key 不同 `sku`/`qty` → `ErrIdempotencyMismatch`（HTTP 409）；失败请求不占用 key；并发同 key 重放只创建一个预占。
- 后台 sweeper：`StartSweeper(ctx, interval)` 在 ctx 取消后退出，`interval <= 0` 用默认间隔；只处理 `held` 且过期的预占，重复执行幂等。

## 代码结构

```
cmd/stockhold/main.go          进程入口：flag、信号、启动 sweeper、优雅关闭
internal/clock/clock.go        Clock 接口 + Real + Fake（测试用，并发安全）
internal/inventory/types.go    领域类型、状态常量、错误值
internal/inventory/store.go    Store 接口 + MemStore（方法各自加锁，但「读后写」不是原子的）
internal/inventory/service.go  Reserve / Confirm / Release / Sweep / StartSweeper / Metrics
internal/httpapi/server.go     JSON API、错误码映射、/metrics、/healthz
```

## 公开测试

- `internal/inventory/service_test.go`：SetStock/Stock、Reserve→Confirm 正常路径、非法输入、库存不足、Release、同 key 同 body 幂等重放。
- `internal/httpapi/server_test.go`：healthz、HTTP 全流程（reserve→confirm→reserve→release）、参数校验与 404。

公开测试当前全部通过；它们只覆盖正常路径，缺陷在并发、过期、幂等边界和 sweeper 上。
