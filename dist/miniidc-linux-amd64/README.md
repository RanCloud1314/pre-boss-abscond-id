# 老板跑路前管理系统

**对接 idcsmart 的轻量 IDC 管理系统：单二进制集成 API、管理后台、客户前台与 SQLite/PostgreSQL。**

[![Go](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![IDC](https://img.shields.io/badge/IDC-idcsmart-4D4D4D)](https://github.com/RanCloud1314/pre-boss-abscond-id)
[![SQLite](https://img.shields.io/badge/SQLite-WAL-003B57?logo=sqlite&logoColor=white)](https://www.sqlite.org)
[![PostgreSQL](https://img.shields.io/badge/PostgreSQL-supported-336791?logo=postgresql&logoColor=white)](https://www.postgresql.org)

> 仓库原名 MiniIDC，程序二进制名为 `miniidc`；下文命令均以 `miniidc` 为准。

## 一个二进制，管完主机、客户与财务

老板跑路前，先把 IDC 业务理清楚。本系统把 idcsmart 上游的服务器、客户账号与财务信息收敛到一个本地 Go 进程里：管理端录入主机后自动从 `/host/header` 同步快照，客户在前台自助查看机器状态、重装系统、执行开机/重启等运维动作，财务侧直接读取余额与账单周期。

数据面、管理 API、客户前台、SQLite 数据库与静态资源全部打包进单个 Go 二进制，无需外部依赖。

## 为什么需要它

- 给客户一个干净的独立前台，而不是把 idcsmart 后台账号直接交出去。
- 管理员统一录入/同步主机，自动化续费提醒、实名认证与未认证主机的定时关停。
- 客户与管理员使用两套互相隔离的 HttpOnly Cookie，登录态互不覆盖。
- 主机、操作、客户、财务集中在一个面板，操作留痕（审计日志）。
- 默认 SQLite，需要历史数据或更高并发时切到 PostgreSQL 只需改配置。

## 工作原理

```mermaid
flowchart LR
  C[客户浏览器] -->|/login| G[本系统]
  A[管理员浏览器] -->|/admin/login| G
  G --> V[鉴权 · JWT · 审计]
  V -->|idcsmart 账号/密钥| U[idcsmart 上游]
  U -->|/host/header · /provision/default · /v1/funds| U
  G --- DB[(SQLite / PostgreSQL)]
```

管理端录入 idcsmart 主机 ID 后，系统用配置的 upstream 账号调用 idcsmart 接口拉取主机快照、执行运维动作并回写同步日志；客户侧只能看到自己名下的主机。

## 功能特性

- **客户管理**：创建/停用客户、重置客户密码，客户仅能看到自己名下的主机。
- **主机管理**：从 idcsmart 同步域名、IP、系统、到期日、账单周期与金额；查看电源状态、可重装系统列表；执行开机、重启、重装等 provision 动作；管理员可为每台主机维护客户展示价。
- **财务总览**：后台总览展示客户收入、上游成本、预计利润与利润率；读取 idcsmart 余额、充值上下限、网关等信息。
- **实名认证**：对接支付宝实名接口，后台与单台机器均可开关；未认证客户的主机显示强制关机倒计时，宽限期结束后限制操作并强制关机，后台可直接查看/标记客户实名信息。
- **站点设置**：修改网站名称、上传 icon、配置右下角客服二维码与全局微信续费二维码、设置前台公告（客户每次登录弹窗一次）。
- **模板**：支持「默认」与「IDC」两套模板，后台可设默认模板，用户可在侧边栏切换（写入浏览器 cookie）。
- **鉴权**：bcrypt 密码、HMAC-SHA256 JWT、HttpOnly Cookie、安全响应头（CSP / `X-Frame-Options: DENY`）。
- **审计**：主机同步与运维动作写入 `sync_logs` 与操作日志，可追溯。
- **存储**：SQLite（默认，纯 Go 驱动，无需 GCC）或 PostgreSQL。

## 快速开始

需要 Go 1.27 或预编译发布包。

```bash
go build -trimpath -ldflags="-s -w" -o miniidc .
./miniidc
```

若 `miniidc.yaml` 不存在且未指定 `-config`，程序在当前目录生成一份本地配置并继续启动，监听 `127.0.0.1:9000`，创建 `data/` 目录与 SQLite 库，并使用默认管理员 `admin / admin123456`。**生产环境请立即改密并配置 `jwt_secret`。**

生成配置文件（仅生成，不启动）：

```bash
./miniidc config
```

重置管理员密码（不传密码则随机生成 16 位）：

```bash
./miniidc admin 新密码
```

默认本地地址：

| 地址 | 用途 |
| --- | --- |
| `http://127.0.0.1:9000/<admin_path>/login` | 管理端（默认 `admin`） |
| `http://127.0.0.1:9000/login` | 客户端 |
| `http://127.0.0.1:9000/api/site` | 站点公开信息 |

`admin_path` 可改成自定义后台入口（如 `secure-admin`），对应入口变为 `/secure-admin/login`，默认 `/admin/login` 将失效。管理 API 始终走 `/api/admin/*`。

## 对接 idcsmart 上游

在 `miniidc.yaml` 的 `upstream` 段填写你的 idcsmart 站点地址、账号与密钥：

```yaml
upstream:
  base_url: "https://www.idcsmart.com"   # 改成你的 idcsmart 部署地址
  account: ""
  secret: ""
  insecure_tls: false
```

也可在管理端「设置」中填写并「测试连接」。Token 由系统自动登录获取并持久化到 `upstream_config`。

## 生产部署

建议用 systemd 托管，前置 Caddy / Nginx 反代并开启 HTTPS。反向代理需：

- 保留原始 Host 与请求头；
- 关闭请求/响应缓冲（大文件传输）；
- 使用 `trusted_proxies` 仅信任指定反代来源，以正确获取客户端 IP；
- 启用 HTTPS 后将 `jwt_secret` 设为强随机值，并把 Cookie 安全标志打开（见 `config.go` 的 `secure_cookie` 判定：r.TLS != nil 时自动开启 Secure）。

务必定期备份 `data/miniidc.db`（SQLite）或对应 PostgreSQL 库；密钥与数据库分开保存。

## 安全模型

- 客户与管理员密码使用 bcrypt 哈希，数据库不存明文密码。
- 会话使用 HMAC-SHA256 签名的 JWT，存入 HttpOnly Cookie。
- 管理端与客户端使用独立 Cookie（`miniidc_admin` / `miniidc_customer`），两套登录态互不覆盖。
- 静态资源与 API 统一附加 CSP、`X-Frame-Options: DENY`、`Referrer-Policy: same-origin` 等安全响应头。
- 运维动作与主机同步写入审计日志，可追溯。

## 配置

冷配置在 `miniidc.yaml`，客户/主机/设置等运行时数据在数据库中。生产请基于 `miniidc.yaml.example` 显式指定配置文件路径启动：

```bash
./miniidc -config /etc/miniidc/miniidc.yaml
```

显式指定的配置文件不会自动生成；路径缺失会被当作错误，避免生产环境静默回退到本地默认值。

关键字段：

```yaml
env: development              # 生产环境改为 production（此时 jwt_secret 必填且不能为默认值）
addr: ":9000"
admin_path: "admin"
jwt_secret: "change-me-in-production"
database:
  driver: sqlite              # sqlite 或 postgres
  dsn: "data/miniidc.db"
upstream:
  base_url: "https://www.idcsmart.com"
  account: ""
  secret: ""
  insecure_tls: false
```

PostgreSQL 切换：

```yaml
database:
  driver: postgres
  dsn: "postgres://user:password@127.0.0.1:5432/idc?sslmode=disable"
```

程序会补齐新增字段，但不会把 PostgreSQL 数据自动迁移到 SQLite。

## 当前范围

当前聚焦 idcsmart 主机/客户/财务的集中管理，暂未覆盖：多上游站点隔离、工单、计费出账、CDN、配额与 RBAC 等。provision 动作依赖 idcsmart 上游实际开放的接口。

## 开发

```bash
go test -count=1 ./...
go vet ./...
```

SQLite 使用纯 Go 驱动，本地构建无需 GCC 或系统 SQLite 库。

## 许可证

本项目以 MIT 许可证开源。仓库根目录暂未包含 LICENSE 文件，请自行补充。
