# MiniIDC

对接 idcsmart 的轻量 IDC 管理系统。单个 Go 进程提供 API 和内嵌前端，默认使用 SQLite，仍支持 PostgreSQL。

## 启动

首次必须先生成配置文件，程序会生成 miniidc.yaml 后退出：

    .\miniidc.exe config

编辑 miniidc.yaml 后启动：

    .\miniidc.exe

配置文件默认值：

- env: development
- addr: :8080
 - admin_path: admin
- database.driver: sqlite
- database.dsn: data/miniidc.db
- upstream.base_url: https://www.idcsmart.com
- jwt_secret: 自动随机生成

生产环境把 env 改成 production 时，jwt_secret 必须显式填写为非默认值，否则程序拒绝启动。

## 管理员

首次启动空库时会创建本地管理员 admin / admin123456。建议启动后立即修改：

    .\miniidc.exe admin 新密码

不传密码时会随机生成 16 位密码并打印：

    .\miniidc.exe admin

管理员入口：http://127.0.0.1:8080/admin/login

客户入口：http://127.0.0.1:8080/login

管理员和客户使用独立 HttpOnly cookie：miniidc_admin、miniidc_customer，两套登录状态互不覆盖。

admin_path 可改成自定义后台入口，例如 secure-admin，后台页面入口会变为 /secure-admin/login，默认 /admin/login 会失效。管理 API 仍走 /api/admin/*。

## PostgreSQL

需要继续使用旧 PostgreSQL 数据时，把配置改为：

- database.driver: postgres
- database.dsn: postgres://user:password@127.0.0.1:5432/idc?sslmode=disable

程序会补齐新增字段，但不会把 PostgreSQL 数据自动迁移到 SQLite。

## 功能

- 管理端录入 idcsmart 主机 ID 后从 /host/header 同步主机快照。
- 电源状态走 POST /provision/default，参数 func=status、is_api=1。
- 重装系统列表来自 /host/header 的 data.cloud_os。
- 管理员可维护每台主机客户展示价；后台总览显示客户收入、上游成本、预计利润和利润率。
- 设置页可上传全局微信续费二维码；客户主机详情点击“续费”后展示该二维码。
- 设置页可修改网站名称、上传 icon、配置右下角客服二维码和显示开关。
- 模板支持“默认”和“IDC”；后台可设置默认模板，用户也可在侧边栏切换，选择会写入浏览器 cookie。
- 管理员可重置客户登录密码；客户只能看到自己名下主机。
- 支付宝实名认证：后台开关+单台机器开关，客户可查看强制关机倒计时，宽限期结束后限制主机操作并强制关机；后台可直接查看/标记客户实名信息。
- 后台可设置前台公告，客户每次登录弹窗提示一次。

## 检查

    go test ./...
    go vet ./...
    node --check cmd\miniidc\web\app.js
    go build -o miniidc.exe ./cmd/miniidc
