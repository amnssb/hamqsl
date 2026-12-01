# eQSL.cc 电子卡同步

hamqsl 的 eQSL.cc 集成做两件事：

1. **Outbox 上传**：把本地还没发出去的 QSO 批量推到 eQSL，对方就能收到你的电子卡。
2. **InBox 拉取**：把 eQSL 收到的电子卡拉回来，按呼号/日期/波段/模式匹配本地 QSO，写入确认标记。

eQSL 是电子卡交换系统，**不参与 ARRL DXCC 计数**（DXCC 只认 LoTW 和纸质卡）。这里的状态列用于电子卡确认和 eAwards，不要把它当 DXCC 依据。

## 配置

后台「设置 → eQSL 同步」：

| 字段 | 说明 |
|------|------|
| 呼号 | eQSL.cc 登录呼号，大小写不敏感 |
| 密码 | 保存后不再回显；留空或提交 `***` 表示不修改 |
| 起始日期 | `YYYY-MM-DD`。留空表示从最早记录开始；上传和首次 InBox 拉取都受它限制 |

密码和 LoTW 密码一样保存在 `system_settings`（明文，靠数据库文件权限保护）。全库备份导出会剔除 `eqsl_password`，恢复时保留当前库里的密码。

## 同步流程

点「同步（上传+接收）」后按顺序执行：

1. **上传**：查 `eqsl_qsl_sent=false` 的 QSO，按 ID 每批 2000 条、单次最多 10000 条，生成 ADIF 后 `POST https://www.eqsl.cc/qslcard/ImportADIF.cfm`。
2. **判定**：结果页必须含 `Result: x out of y records added`。`x==y`，或差额全是 `Duplicate`/`Caution` 时算成功；其他警告（如 `Bad Mode`）不写回 `eqsl_qsl_sent`，方便用户修正后重试。
3. **拉 InBox**：请求 `DownloadInBox.cfm`，参数为 `UserName`、`Password` 和可选的 `RcvdSince`。`RcvdSince` 取上次成功同步时间减 1 小时（按 UTC 发送）；没有水位时用起始日期；都没有就不带参数，做全量拉取。
4. **下载**：索引页必须含 `Your ADIF log file has been built`。只跟 `https://eqsl.cc` / `https://www.eqsl.cc` 且路径在 `/DownloadedFiles/` 或 `/qslcard/DownloadedFiles/` 下的链接，优先 `.adi`。
5. **导入**：ADIF 含 `EQSL_QSL_RCVD`/`EQSL_QSLRDATE`/`EQSL_AG`，时间按 UTC→UTC+8 换算。只更新已有 QSO，**不新建**：InBox 是对方视角的记录，直接建行会凭空造出并不存在的通联。
6. **匹配**：主键是 呼号+日期+频率+模式；InBox 不输出 `FREQ`，没有频率时回退到 呼号+日期+波段+模式。同键多条按 `TIME_ON` ±10 分钟挑最接近的，全部已确认则跳过。
7. **水位**：导入完成（即使有 unmatched）才写 `eqsl_last_sync_at`；拉取失败时保留上次成功时间，下次自动补。

## 数据字段

`qso_records` 新增：

| JSON / 模型字段 | 含义 |
|------|------|
| `eqsl_qsl_sent` | 是否已上传到 eQSL |
| `eqsl_qsl_sdate` | 上传日期（UTC+8 墙钟） |
| `eqsl_qsl_rcvd` | eQSL 是否已确认 |
| `eqsl_qsl_date` | 确认日期（来自 `EQSL_QSLRDATE`） |
| `eqsl_ag` | 对方是否 Authenticity Guaranteed |

更新是单调的：已确认不会被未确认副本打回去，确认日期只在原来为空时补，AG 只从 false 升 true。

## 接口

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/settings/eqsl` | 读取配置，密码恒为空串，另有 `eqsl_password_set` |
| POST | `/api/settings/eqsl` | 保存配置，空密码/`***` 不覆盖 |
| POST | `/api/settings/eqsl/upload` | 只上传，返回 `candidates/uploaded/marked/invalid/remaining/warnings` |
| POST | `/api/settings/eqsl/sync` | 上传 + 拉 InBox + 导入，额外返回 `imported/updated/skipped/failed/unmatched` |

全部需要登录；开启强制二步验证时还要通过 MFA 中间件。同步中重复点击返回 409。

## 限制与排查

- **多 QTH 账号**：暂不支持 `QTH_NICKNAME`，同呼号多账号会落到 eQSL 的默认账号。需要的话可在设置里后续加。
- **InBox 未匹配**：本地没有对应 QSO 时只计 `unmatched`，不落库。补齐日志（呼号/日期/波段/模式）后重新同步即可。
- **同一天同波段同模式多条**：只能按时间 ±10 分钟启发式选择，仍可能歧义，结果里会保留警告。
- **密码出现在 URL**：eQSL 的 InBox 接口只支持 query 传密码，程序全程 HTTPS 且错误文本会脱敏；请不要把服务日志公开。
- **eQSL 返回“无法识别”**：可能是账号密码错误、站点维护或页面改版。错误信息会尽量带可读原因，不会回显密码。

常见错误：

| 提示 | 处理 |
|------|------|
| 请先配置 eQSL 账号密码 | 先在设置页保存呼号和密码 |
| eQSL 用户名或密码不正确 | 到 eQSL.cc 验证登录；注意密码大小写 |
| eQSL 只接收了 x/y 条 | 看 warnings 里的 `Bad Mode`/`Bad Band`，修正 QSO 后重试 |
| 收件箱链接不安全 | eQSL 页面结构异常或被重定向，稍后再试 |
| 收件箱里没有可下载的 ADIF 链接 | 可能还没有新确认，或页面正在生成 |

## 测试

```powershell
cd backend
go test ./internal/handler -run Eqsl -count=1
```

E2E 的 `17.1 eQSL settings` 小节只验证配置接口和无密码同步 422，**不会请求真实 eqsl.cc**。真实账号联调建议在测试库进行：先上传少量 QSO，确认 OutBox 出现后再点同步，观察 InBox 计数。
