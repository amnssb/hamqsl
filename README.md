# QSL 卡片管理系统

业余无线电 QSL 卡片管理系统，参考 [bi1kbu/qsl-management](https://github.com/bi1kbu/qsl-management) 项目设计。

## 技术栈

| 组件 | 技术 |
|------|------|
| 后端 | Go 1.25 + Gin + GORM |
| 数据库 | **SQLite（默认，单文件 `backend/data/qsl.db`）**，可通过环境变量切换 PostgreSQL |
| 前端 | Vue 3 + Vite + Element Plus |
| 认证 | JWT（Bearer 双令牌：15 分钟访问令牌 + 7 天刷新令牌，密钥自动生成）+ 可选二步验证 / 通行密钥 |
| 容器 | Docker 单容器一键部署（宿主端口 3073，见下方"容器部署"） |

## 功能模块

### 核心业务
- **通联日志管理** - QSO/SWL/EYEBALL 记录增删改查
- **卡片管理** - 创建→制卡→发信→收卡 完整流程状态机（含重发）；支持**通联换卡**：从通联日志选择未建卡记录直接建卡，管理主动寄出的卡片
- **线上换卡** - 公开申请（QSO/EYEBALL/SWL 三种场景，各有必填证据字段；EYEBALL 细分线下补换/网络EYE）→ 后台**分家管理**（QSL/SWL/EYEBALL 独立标签页）→ 审核（记录审核人；拒绝含原因并自动邮件通知对方）→ 创建卡片
- **SWL 反寄流程** - SWL 由对方先寄：申请时填写收件地址（用于接收回寄卡）→ 审批通过自动邮件提醒（附进度链接）→ 管理员从"我的地址"多选地址发送到对方邮箱 → 对方在进度页登记邮寄方式（挂号信填单号/平信）→ 卡片寄达后管理员**登记收卡（生成收卡记录）**并邮件通知对方；回寄卡片**单独按需创建**（发卡记录）并寄出，对方寄出后"发送地址"按钮自动隐藏
- **邮件通知** - SWL 审批通过、回寄地址、收卡确认、回寄卡建单等通知均为 HTML 排版邮件（含进度按钮与页脚）；**发卡时自动邮件提醒收卡人**（单号+进度链接，卡片记录"邮件"菜单可手动补发建卡/发信/对方收卡/快递更新通知）；SMTP 测试邮件支持自发自收
- **进度页地址块** - SWL 回寄地址仅在对方登记寄出前显示，寄出后自动隐藏
- **申请表单** - 场景证据时间字段均标注 UTC+8 且精确到分钟（通联/收听/见面）；SWL 表单内置完整流程说明（地址仅用于接收回寄卡片）
- **线下换卡** - 活动管理、批量线下换卡卡片
- **收卡记录** - 收卡确认、自动匹配发卡记录

### 公开门户（无需登录）
- **换卡申请** `/apply` - 7 步表单：场景选择、卡片版本多选（图片网格）、卡片局/直寄收件地址、换卡理由
- **申请进度** `/status/:code` - 按场景深度适配的时间线，手动刷新，签收后隐藏物流信息：
  - QSO：提交申请 → 审核 → 制卡 → 邮寄 → 签收
  - SWL：提交申请 → 审核 → **您寄出卡**（登记单号）→ **我方收卡** → 制卡回寄 → 签收；可查看回寄地址
  - EYEBALL：提交申请 → 审核 → 制卡 → 交付（见面交付或邮寄）→ 完成
- **快递追踪** `/track/:code` - 按单号查询；跳转快递100 官网按单号自动识别全部承运商（无需选择承运商）
- **确认收件** `/confirm/:code` - 呼号校验，自动生成收卡记录
- **卡片查询** - 按卡片编号查询当前状态

### 配置管理
- **本台资料** - 本台呼号和中英文名称，对外展示页用这三项。回寄地址不在这里，在「我的地址」
- 卡片版本管理（支持图片上传与缩略图）
- **我的地址** - 维护多条自己的回寄地址，可多选发送到申请人邮箱
- 设置页：站点名称/站点地址/通知邮箱（新申请实时邮件提醒）、SMTP 邮件配置（真实发送的 HTML 测试邮件，密码留空不覆盖）、**eQSL 同步**（Outbox 上传 + InBox 确认）、**数据备份导出**（全库 JSON，敏感配置剔除）、账号安全（修改密码）
- 时间显示：所有入库时间统一 **UTC+8**，页面展示精确到分钟

> 已移除的界面：卡片局管理、本台设备、本台通信地址、快递100 API 配置（相关后端接口保留以兼容数据）。回寄地址在「我的地址」。

### 从 LoTW 导入通联

LoTW（ARRL Logbook of the World）导出的就是 ADIF。后台「通联日志 → 导入 ADIF」直接接受 `.adi` / `.adif`，和普通日志走同一套解析。

1. 登录 [LoTW](https://lotw.arrl.org) ，在 Your QSOs / Your QSLs 下载 ADIF。
2. 打开后台「通联日志」，点「导入 ADIF」，选这个文件。
3. 文件头 `PROGRAMID` 含 LoTW，或记录里带有 `LOTW_*` / `APP_LoTW_*` 时，整份文件的 `QSO_DATE` / `TIME_ON` 按 UTC 换算成全站使用的 UTC+8 再入库。呼号、频率、频段、模式、RST 写入原有字段；对方网格写入对方 QTH。DXCC、卡块（CNTY）、IOTA、卫星、传播方式、奖状记分和本台呼号写在备注里。
4. `LOTW_QSL_RCVD=Y` 表示已确认。LoTW 网站自己的下载文件不写这个字段，它用 `QSL_RCVD=Y` 表示同一件事，只有认成 LoTW 文件时才这么理解。确认日期来自 `LOTW_QSLRDATE` 或 `QSLRDATE`。
5. 去重键与原来的 ADIF 导入相同：呼号 + 日期 + 频率 + 模式。频率会去掉小数尾部的 0，`14.074000` 和手填的 `14.074` 是同一条。已存在的记录若这次显示已确认，只更新确认状态；已经确认的不会被改回未确认。
6. 导入结果分开计数：新增、更新了 LoTW 确认、跳过重复、解析失败。通联日志有「LoTW」列和筛选，已确认显示绿色徽标和确认日期。

也可以在「设置 → LoTW 同步」里保存用户名和密码，点「从 LoTW 同步」。密码保存后接口不再回显，留空表示不修改，全库备份会把这一项清空（恢复时保留库里现有密码，和 SMTP 授权码同一套）。起始日期留空则从 1930-01-01 起全量拉取；填了日期就按 LoTW 收到记录的时间过滤（已确认用 `qso_qslsince`，未确认用 `qso_qsorxsince`）。同步只读 `lotwreport.adi`，不会用 TQSL 上传。账号密码错误、超时会返回明确提示。

公开首页 `/api/public/stats` 的 `qso` 和对外展示的通联计数都是通联日志的行数。这两个接口不返回 LoTW 账号。

### 从 eQSL.cc 同步电子卡确认

eQSL.cc 是另一条常用的电子卡通道，和 LoTW 互补：LoTW 攒奖项，eQSL 收带卡片图的确认。**eQSL 不参与 DXCC 计数**，这里的状态只用于电子卡确认和 eAwards。

1. 打开后台「设置 → eQSL 同步」，保存 eQSL 呼号和密码（密码保存后不回显，留空表示不修改，全库备份会剔除它）。
2. 点「上传未发送」把本地 QSO 推到 eQSL Outbox；或直接点「同步（上传+接收）」一次完成上传和拉取。
3. 拉取走 `DownloadInBox.cfm`，只跟 eQSL 官方域名的下载链接；ADIF 里的时间是 UTC，入库时换算成 UTC+8。
4. 匹配键是 呼号+日期+频率+模式；InBox 不输出频率时回退到 呼号+日期+波段+模式。**只更新已有 QSO，不新建**：InBox 是对方视角的记录，不能直接当成本地日志。
5. `EQSL_QSL_RCVD=Y` 或 `EQSL_QSLRDATE` 非空即确认；已确认不会被未确认副本打回去，日期只在原来为空时补。确认后通联日志的「eQSL」列显示徽标和日期，列表支持 `eqsl_qsl=yes|no` 筛选。
6. 起始日期留空表示从最早记录开始；每次同步成功会把水位记到 `eqsl_last_sync_at`，下次按 UTC 增量拉取。没有新卡时按 0 条成功处理，不会报错。

更细的接口、匹配规则、限制和排错见 [docs/eqsl.md](docs/eqsl.md)。

### 插件系统

功能与主题皆以插件形式扩展，后台「插件」页一键启停，**即时生效无需重启**：

- **主题插件** - 鸣门鱼板、蔚蓝档案、罗德岛终端、暗色、纸墨。配色写在各自的插件文件里，由 `/api/public/theme.css` 下发；纹理在 `frontend/src/styles/themes/<插件名>.css`。升级后默认全部禁用
- **功能插件** - 每日统计（`stats_daily`）：按东八区逐天聚合建卡/发卡/寄出/签收计数，插件页内查看最近 14 天趋势柱状图
- **对外展示**（`showcase`）：只读公开呼号、通联计数、最近通联和卡片图。启用后插件页给出一段 `<img>` + 链接：QRZ 简介和博客都只留得住图片和链接（脚本和 iframe 会被丢掉，本站也不允许被嵌入）。自己排版时 GET `/api/public/ext/showcase`。禁用时这些地址 404。**外部站点对接的字段契约与示例代码见 [docs/showcase-api.md](docs/showcase-api.md)**
- **扩展机制** - `internal/plugins/` 里一个插件一个文件，进程启动时自己登记。功能路由在 `/api/ext/<name>/...`（要登录，关掉就是 404）；给外部网页看的只读接口再实现 `OpenReader`，挂到 `/api/public/ext/<name>`。启停记在 `system_settings`；启用时立刻跑 `Init`，失败自动回退开关
- 加一个插件：往 `internal/plugins/` 放一个 `.go` 文件，不用改 `main.go`。插件自己的按钮/弹窗放 `frontend/src/plugins/pages/<插件名>.vue`，按文件名自动挂载。主题要纹理，再放一个同名 css。**完整步骤、接口说明与验证清单见 [docs/plugins.md](docs/plugins.md)**

### 安全特性

- **双令牌认证** - 访问令牌 15 分钟 + 刷新令牌 7 天（`POST /api/auth/refresh` 自动续期）；令牌带 `ver` 版本号，改密/改名/解绑第二因子后旧令牌立刻失效；刷新令牌不可充当访问令牌；签名算法固定校验防算法混淆
- **速率限制** - 登录链路按 **IP 5 次/分钟 + 账号 5 次/5 分钟** 双维度限速（伪造 `X-Forwarded-For` 只能换掉 IP 那一半）、验证码单独 5 次/5 分钟、`/api` 统一 600 次/分钟，超限返回 429 并带 `Retry-After`
- **CORS 白名单** - 仅放行配置的前端来源，替代通配 `*`
- **安全响应头** - CSP（脚本仅同源、禁止内嵌框架）、nosniff、Referrer-Policy、HSTS（HTTPS 部署后自动生效）
- **审计日志** - 登录成功/失败、修改密码自动记录（含来源 IP），随数据备份导出
- **输入校验** - 全接口统一 400/422 负例覆盖（E2E 验证）；上传文件内容嗅探防扩展名伪装

### 移动端适配

- **列表卡片流** - ≤640px 列表页自动从表格切换为字段卡片（通用组件 `ResponsiveTable`）：每条记录一张卡、label:value 垂直排、操作按钮独立一排，告别 1200px 宽表格横向滚动；桌面端原表格不受影响
- **后台抽屉导航** - ≤860px 侧栏变为抽屉（汉堡按钮唤出、遮罩点击/路由跳转自动收起），内容区占满屏宽
- **弹窗防溢出** - 全部对话框/确认框窄屏自动收敛到 92vw/90vw，无需逐个改宽度
- **筛选栏单列** - inline 筛选表单窄屏每项独占一行、控件占满宽度
- **表单纵排** - ≤640px 表单标签自动改为上方排列
- **列表与分页** - 分页隐藏跳页/每页条数选择；卡片头操作按钮自动换行
- **公开门户** - 申请表单/进度页/登录页/门户首页均已适配单列布局（640px 断点）
- **布局审计工具** - `node frontend/_mobile_audit.mjs`（需本机 Chrome）逐页检测 375px 视口横向溢出与超界元素，`frontend/_mobile_shot.mjs` 逐页截图到 `scripts/_shots/`

### 图片上传
- `POST /api/upload/image`（需登录，multipart）
- 限制 5MB，仅 jpg/jpeg/png/gif/webp，含文件内容嗅探（防扩展名伪装）
- 保存至 `./uploads/`，随机文件名，通过 `/uploads/*` 静态访问

## 快速开始（开发模式）

**后端**：

```bash
cd backend
go build -o server ./cmd/server   # Windows: go build -o server.exe ./cmd/server
./server
# 监听 :8000
```

**前端**：

```bash
cd frontend
npm install
npm run dev
# 监听 :3000，/api 与 /uploads 代理到 :8000
```

**初始账号**：用户名 `admin`，口令由 `ADMIN_PASS` 指定；**留空则首次启动随机生成，只在后端日志里打印一次**（不再有 `admin123` 这种写死的默认口令）。

访问入口：公开门户 `http://localhost:3000/`，后台 `http://localhost:3000/admin/dashboard`。

## 环境变量

| 变量 | 默认值 | 说明 |
|------|--------|------|
| DB_DRIVER | sqlite | sqlite 或 postgres |
| DB_PATH | ./data/qsl.db | SQLite 文件路径（自动创建目录） |
| DB_HOST / DB_PORT / DB_USER / DB_PASSWORD / DB_NAME | localhost/5432/qsl/qsl_secret_2024/qsl_management | 仅 postgres 模式使用 |
| JWT_SECRET | 自动生成 | 留空时首次启动随机生成并持久化到数据目录（`data/.jwt_secret`） |
| SERVER_PORT | 8000 | 后端监听端口 |
| ADMIN_USER / ADMIN_PASS | admin / （随机生成） | 首次启动创建管理员；`ADMIN_PASS` 留空则生成 20 位随机口令并只打印一次日志 |
| WEBAUTHN_RP_ID / WEBAUTHN_ORIGINS | 空 | 通行密钥（WebAuthn）。两者都留空则功能关闭，其余不受影响 |
| REQUIRE_MFA | false | true 时未绑定第二因子禁止导出备份、改 SMTP 等敏感操作 |
| ADMIN_RESET | 空 | 设为 1 启动会清空管理员的通行密钥与二步验证并重置成一次性口令（逃生开关，用完删除） |

## API 文档

统一响应格式 `{ code, message, data }`；前端 axios 拦截器已解包，组件直接使用 `data`。

### 公开接口（无需登录）

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | /api/public/station-cards | 启用中的卡片版本列表 |
| GET | /api/public/station-mail-info | 本台回寄地址（未配置返回 `{}`，不返回 404） |
| GET | /api/public/bureaus | 卡片局列表 |
| POST | /api/public/exchange-online | 提交换卡申请（按场景校验必填字段，同呼号待审核时返回 409） |
| GET | /api/public/exchange-status/:request_code | 申请实时进度；制卡后附带 card_code、flow_status、tracking_* 与 tracking_details |
| POST | /api/public/confirm-receipt | 确认收件（生成收卡记录） |
| POST | /api/public/exchange-return-mail | SWL 反寄登记：对方寄出后提交邮寄方式与单号 |
| GET | /api/public/cards/:card_code | 按编号查卡片状态 |
| GET | /api/public/tracking?tracking_number=NUM | 快递追踪（未找到返回 404；配置快递100 后自动拉取轨迹） |
| GET | /api/public/tracking/:tracking_number | 同上（路径参数形式） |
| GET | /api/public/site-info | 站点名称 / 发件邮箱 / 站点公告（未配置返回默认值） |
| GET | /api/public/stats | 首页实时数据面板（通联条数/发卡数/签收数/待审核数，60 秒内存缓存）。`qso` 为通联日志行数 |
| POST | /api/public/return-mail | 确认收件后登记回寄（需管理员已按卡开启回寄） |
| GET | /api/public/plugins | 已启用的主题插件列表（公开页据此应用皮肤） |
| GET | /api/public/theme.css | 当前主题的配色变量（`index.html` 用 `<link>` 预置，消除首帧闪烁） |
| GET | /api/public/ext/showcase | 展示插件启用后的只读 JSON（呼号、计数、最近通联、卡片图，60 秒缓存）。禁用返回 404。不含地址、邮箱、备注 |
| GET | /api/public/ext/showcase/badge.svg | 同一份计数的 SVG 徽章，给 QRZ 简介和博客的 `<img>` 用 |

> 注：旧版 `/api/public/qso-query` 与 `/api/public/card-query` 已在 v1.1 中删除。

### 认证接口

| 分组 | 接口 |
|------|------|
| 认证 | POST /api/auth/login，GET /api/auth/me，POST /api/auth/refresh（刷新令牌续期），POST /api/auth/change-password |
| 插件 | GET /api/plugins（列表），POST /api/plugins/:name/enable、:name/disable（即时生效）；功能插件路由挂 /api/ext/<name>/...；展示插件另有 GET /api/ext/showcase/embed（登录后取贴到 QRZ / 博客的 HTML） |
| 总览 | GET /api/dashboard/summary |
| 通联 | GET/POST /api/qso-records（列表可加 `has_card=true\|false`、`lotw_qsl=yes\|no`、`eqsl_qsl=yes\|no`），GET/PUT/DELETE /api/qso-records/:id，POST /api/qso-records/import（ADIF / LoTW / eQSL 导入，返回 imported / updated / skipped / failed / unmatched） |
| 卡片 | GET/POST /api/card-records，GET/PUT/DELETE /api/card-records/:id（PUT 只接受非流程字段，`flow_status` / `card_sent` 等必须走流程端点） |
| 卡片流程 | POST /api/card-records/:id/issue, :id/sent, :id/received, :id/resend，POST /api/card-records/:id/return-toggle（按卡开启回寄）、:id/return-receive（确认收到回寄 → 自动生成收卡记录），POST /api/card-records/from-qso（通联换卡） |
| 快递 | GET/POST /api/card-records/:id/tracking，POST /api/card-records/batch-tracking-update |
| 邮件 | POST /api/card-records/:id/send-mail（按 scene 发送建卡/发信/收卡/快递更新通知） |
| 上传 | POST /api/upload/image（multipart，5MB 限制） |
| 线上换卡 | GET/POST /api/exchange/online/requests，POST :id/approve, :id/reject, :id/create-card, :id/send-address（多选地址发对方邮箱）, :id/receive-return（SWL 收卡登记 → 收卡记录 + 对方邮件通知） |
| 线下换卡 | GET/POST /api/exchange/offline/activities，PUT :id |
| 收卡 | GET/POST /api/receive-records |
| 地址 | GET/POST/PUT/DELETE /api/address/book，/api/address/bureaus |
| 本台 | GET/POST/PUT /api/station/profile，GET/POST/PUT /api/station/cards，GET/POST /api/station/equipments |
| 设置 | GET/POST /api/settings/smtp，POST /api/settings/smtp/test，GET/POST /api/settings/tracking，GET/POST /api/settings/site，GET/POST /api/settings/lotw，POST /api/settings/lotw/sync（LoTW 密码不回显），GET/POST /api/settings/eqsl，POST /api/settings/eqsl/upload，POST /api/settings/eqsl/sync（eQSL 密码不回显） |

## E2E 验证

`scripts/e2e_verify.ps1`（需先启动后端与前端，Windows PowerShell），**130+ 项检查**，覆盖：
登录（含双令牌签发）、三场景申请（含负例与 EYEBALL 细分类型）、场景筛选、审核+审核人、拒绝（含原因与防重复）、随机编号建卡、卡片流程、公开查询回归、确认收件、SWL/EYEBALL 映射、换卡进度接口、图片上传（含静态访问与负例）、已删接口 404、追踪未找到 404、修改密码负例、站点设置（公告栏/回寄地址，测试后恢复原值）、QSO 序列单调性、ADIF 导入与去重、SWL 反寄全流程、发送我的地址、通联换卡、**回寄闭环（按卡开启 → 对方登记回寄 → 后台确认收到 → 自动收卡记录）**、测试邮件守卫、**数据备份导出与导入回灌**、**插件系统（列表/未认证 401/默认全禁用/主题启停即时生效/功能路由守卫 404/未知插件 404/展示接口启停与徽章）**、**eQSL 设置/密码不回显/无密码同步 422（不请求真实 eQSL）**。

```powershell
& ./scripts/e2e_verify.ps1
```

> 注意：E2E 每次运行会写入测试数据（E2EQSO/E2ESWL/E2EEYE 等呼号）。

## 容器部署（推荐）

单容器单进程：镜像内构建前端 dist，后端直接托管页面（无需 Nginx），宿主端口 **3073**，数据持久化在 `./data` 与 `./uploads`。

镜像默认使用 GitHub Actions 自动构建的预构建镜像 `ghcr.io/amnssb/hamqsl:latest`（push 到 main 即发布，部署机免编译）；拉不动时可解开 `docker-compose.yml` 中 `build:` 注释改为本地构建。

```bash
git clone https://github.com/amnssb/hamqsl.git /opt/qsl
cd /opt/qsl
bash deploy.sh          # 拉预构建镜像 → 启动 → 健康检查（拉取失败自动回退本地构建）
```

或手动：

```bash
docker compose pull
docker compose up -d
```

1Panel / 宝塔用户：创建编排粘贴 `docker-compose.yml`（工作目录选项目根目录），安装后把域名反代到 `http://127.0.0.1:3073` 即可。完整说明见 [DEPLOY.md](DEPLOY.md)。

## 测试与质量门禁

CI（`.github/workflows/ci.yml`）在每次 push / PR 上跑完下面四项，任一失败即红：

```bash
# 后端
cd backend
gofmt -l .              # 必须零输出
go vet ./...
CGO_ENABLED=1 go test ./...        # 单元测试
CGO_ENABLED=1 go build -o server ./cmd/server

# 前端
cd frontend
npm ci
npm run lint:css        # stylelint color-no-hex：禁止组件里写裸十六进制
npm run build
```

单元测试覆盖的是"改错了不会报错、只会静默出错"的地方：

| 文件 | 覆盖 |
|---|---|
| `handler/patch_test.go` | PUT 字段白名单——流程字段（`flow_status`/`card_sent`）不能被直接改写 |
| `handler/params_test.go` | 分页上界（`?size=1000000` 会被夹到 200）、呼号前缀匹配 |
| `handler/qso_import_test.go` | ADIF 解析（长度越界、无长度标签、截断输入、日期/时间归一化）；导入去重、跨批写入、`has_card=false` 过滤；LoTW 确认、UTC 换算、去重更新 |
| `handler/export_test.go` | 备份分批恢复、冲突时整单回滚、空密码不覆盖现有 SMTP 密码 |
| `handler/sequence_test.go` | 发号器并发不重号（30 协程 × 20 次取号）、单调递增、脏值恢复、一次领一段号之后单取接着数 |
| `internal/plugin/toggle_test.go` | 插件启用即跑 Init；Init 失败开关自动回退并返回 500；API 层错误透传 |
| `internal/plugins/stats_daily_test.go` | 每日统计按东八区把窗口内的卡片一次读完再分桶 |
| `handler/timezone_test.go` | 东八区墙钟字符串解析（快递缓存 10 分钟窗口的时区回归） |
| `internal/config/config_test.go` | 密钥文件生成/持久化/0600 权限/损坏兜底 |
| `internal/model/tables_test.go` | 表清单唯一性、"参与导入的表必须也进备份"、密钥表不进备份 |

E2E（需先起前后端，Windows PowerShell）另外覆盖 126 项接口级检查，见上一节。

## 数据备份

SQLite（默认）：后台「设置 → 数据备份」一键导出/导入 JSON；或直接复制 `data/qsl.db`。

命令行备份（含上传目录、自动保留最近 30 份）：

```bash
bash scripts/backup.sh              # → ./backups/
bash scripts/backup.sh /mnt/nas/qsl # 指定目录
```

PostgreSQL（可选模式）：`pg_dump` / `psql` 常规流程。

## 已知限制

- 快递100 自动轨迹为可选配置，未配置 key 时交互以跳转快递100 官网为主；配置后轨迹缓存 10 分钟
- 确认收件二维码物流依赖承运商官网/快递100，本系统不内置轨迹爬取
- 通行密钥必须 HTTPS，且绑定 `WEBAUTHN_RP_ID`；换域名后已有密钥全部失效（WebAuthn 硬约束）

## 许可证

GPL-3.0
