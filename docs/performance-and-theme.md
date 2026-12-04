# 性能与主题（单主题 + 三层令牌）

> 目标读者：接手本项目的开发 / AI。
> 主题只有一套：终末地工业风。本文说明令牌怎么分层、样式怎么进页面，以及仍然成立的性能项。
> 加插件看 [plugins.md](plugins.md)；设计来源与许可见 [THIRD-PARTY-NOTICES.md](../THIRD-PARTY-NOTICES.md)。

## 0. 现状

| 项 | 现状 |
|---|---|
| 主题数量 | 1（终末地工业风） |
| 令牌 | 三层：`--p-*` → `--qsl-*` → `--el-*` |
| 皮肤 | 一套：`endfield.css`（母题）+ `theme.css`（EP 组件细化） |
| 样式加载 | `main.js` 静态 import，随构建产物一起下发 |
| 换肤方式 | 改令牌后重新构建；没有运行时切主题 |
| 主题接口 | 已删除，公开主题路由不存在 |
| 首帧闪主题 | 不会发生：样式是渲染阻塞资源，第一帧即最终外观 |

---

## 一、三层令牌

### 1.1 分层与读写方向

| 层 | 前缀 | 位置 | 数量 | 谁读它 |
|---|---|---|---|---|
| Layer 0 原语 | `--p-*` | `frontend/src/styles/tokens.css` 首个 `:root` | 一组固定值 | Layer 1 |
| Layer 1 语义 | `--qsl-*` | 同文件第二个 `:root` | 全局一份 | 页面 / 组件 / 皮肤层 |
| Layer 2 EP 适配 | `--el-*` | 同文件第三个 `:root` | 全局一份 | Element Plus |
| 皮肤 | 类名 | `endfield.css` / `theme.css` | 一套 | 应用自有布局 |

方向单向：`--p-* → --qsl-* → --el-*`。皮肤层只读 `--qsl-*` / `--el-*`。
页面里出现 `--p-*` 或裸 `#rrggbb` 都算越层，CI 的 stylelint 会拦后者。

### 1.2 Layer 0：原语

只在换肤时改动。纯值，不引用其它变量。

```css
:root {
  --p-bg: #f2f2f2;      /* 页面底 */
  --p-surface: #ffffff; /* 卡片 / 输入框 */
  --p-text: #191919;    /* 正文 */
  --p-line: #d9d9d9;    /* 描边 */
  --p-brand: #191919;   /* 主色：墨 */
  --p-accent: #fffa00;  /* 强调黄：只做填充 */
  --p-radius: 4px;
  --p-shadow-1: 0 0 0 1px rgba(25, 25, 25, 0.04);
}
```

分组固定：面 / 字 / 线、品牌、状态、强调、控件深灰、圆角、阴影、深色侧栏。
`color-scheme: light` 也在这一层，原生滚动条与表单控件跟着走。

配色纪律（与 `tokens.css` 头部注释一致）：

- 墨色 `#191919` 是主色，链接、EP 主色、主按钮文字都走它。
- 黄色 `#fffa00` 只做填充。黄底文字用 `--qsl-on-accent`；黄当文字必须用 `--qsl-accent-ink`。
- 面是中性灰阶，线是 1px 实线，圆角 4px，阴影只有描边级与浮层级两档。

### 1.3 Layer 1：语义

页面与组件只读这一层。名字描述用途，不描述颜色。

```css
:root {
  --qsl-bg: var(--p-bg);
  --qsl-panel: var(--p-surface);
  --qsl-ink: var(--p-text);
  --qsl-line: var(--p-line);
  --qsl-primary: var(--p-brand);
  --qsl-accent: var(--p-accent);
  --qsl-accent-ink: var(--p-accent-ink);
  --qsl-radius: var(--p-radius);
  /* 派生态：焦点环 / 悬停 / 选中，从主色算，不逐主题手调 */
  --qsl-focus-ring: color-mix(in srgb, var(--qsl-accent-ink) 35%, transparent);
}
```

缺语义就在这一层加一条映射，页面不用改。历史别名（`--qsl-navy`、`--qsl-paper`、`--qsl-yellow`、`--qsl-orange`）保留，避免老样式静默失效。

### 1.4 Layer 2：EP 适配

这一层是「EP 组件盖不全」的根治办法。

Element Plus 的 tag / 分页 / 下拉 / 日期面板 / tooltip / empty 读的是另一组变量：

```
--el-bg-color  --el-bg-color-page  --el-bg-color-overlay
--el-text-color-primary  --el-text-color-regular  --el-text-color-secondary
--el-border-color  --el-border-color-light  --el-border-color-lighter
--el-fill-color  --el-fill-color-light  --el-fill-color-blank
--el-mask-color  --el-overlay-color-lighter  --el-box-shadow
```

只赋 `--el-color-primary` 时，上面这些仍是 EP 默认浅色，组件不会跟随主题。
现在整组都由 Layer 1 推导，主色阶用 `color-mix()` 算 3/5/7/8/9 与 dark-2，不再手写十几组十六进制。

```css
:root {
  --el-color-primary: var(--qsl-primary);
  --el-color-primary-light-5: color-mix(in srgb, var(--qsl-primary) 50%, var(--qsl-bg));
  --el-bg-color: var(--qsl-panel);
  --el-text-color-primary: var(--qsl-ink);
  --el-border-color: var(--qsl-line);
  --el-fill-color: var(--qsl-panel-2);
  --el-border-radius-base: var(--qsl-radius);
}
```

`color-mix()` 支持：Chrome/Edge 111+、Safari 16.2+、Firefox 113+。自建站 + 现代浏览器，直接用。

### 1.5 皮肤层

只有一套皮肤，两个文件，同属 Layer 3：

| 文件 | 负责 | 约束 |
|---|---|---|
| `frontend/src/styles/endfield.css` | 母题：24px 蓝图网格、切角、硬阴影、黄黑标识、紧字距标题 | 只做几何与质感 |
| `frontend/src/styles/theme.css` | EP 组件细化：按钮、表单、表格、浮层、动效 | 只读 `--qsl-*` |

两份都禁止写颜色字面量。`2px` / `6px` 之类的硬边常量留在这一层，颜色与阴影全部走 token。
主题不透明、不磨砂：`--p-glass-blur: 0px`，不产生额外的合成层。

---

## 二、样式加载：为什么不需要首帧 theme.css

### 2.1 现在的链路

`frontend/src/main.js` 静态 import 四份样式，顺序即层叠顺序：

```js
import './styles/tokens.css'   // Layer 0 + 1 + 2
import './styles/theme.css'    // EP 皮肤
import './styles/public.css'   // 公开页
import './styles/endfield.css' // 母题
```

Vite 构建时把这些 CSS 抽成带 hash 的资源，并在 `index.html` 里生成 `<link rel="stylesheet">`。
样式表是渲染阻塞资源，浏览器解析完才画第一帧，所以第一帧就是最终外观。

### 2.2 因此不再需要的东西

| 旧机制 | 现在 |
|---|---|
| 首帧 `<link>` 指向接口预置配色 | 不需要，样式在构建产物里 |
| 后端拼 CSS、按启用主题下发 | 不需要，只有一个主题 |
| 按主题属性切变量 | 不需要，没有主题切换 |
| `onMounted` 拉接口后 `setProperty` | 不需要，变量是编译期常量 |
| 运行时注入 `<style>` / 防闪脚本 | 不需要，没有异步换肤 |
| CSP 为内联样式放行 | 不需要，全部同源静态文件 |

结论：首帧闪主题（FOUC）在这个结构下没有产生条件。样式与 JS 同批下发，变量在 CSS 里已经算好。

### 2.3 仍然要守的三条缓存规则

| 路径 | 头 | 原因 |
|---|---|---|
| `/assets/*` | `public, max-age=31536000, immutable` | 文件名带内容 hash |
| `index.html`（含 SPA 回退） | `no-cache` | 发版后立刻拿新入口 |
| `/uploads/*` | 命中才给一年强缓存，缺失 404 | 随机文件名，内容不可变 |

实现见 `backend/cmd/server/static.go`。

---

## 三、性能清单

### 3.1 已落地

| 项 | 做法 | 位置 |
|---|---|---|
| EP 图标按需 | 只注册实际用到的图标，不再全量 293 个 | `frontend/src/plugins/icons.js` |
| EP 组件按需（可选） | 装了 `unplugin-vue-components` 即启用，没装回退全量 | `frontend/vite.config.js` |
| 构建分包 | `vue` / `element-plus` / `axios` / `qrcode` / `vendor` 各自成 chunk | `frontend/vite.config.js` |
| 静态资源缓存 | assets 一年 immutable，index 不缓存 | `backend/cmd/server/static.go` |
| 关键索引 | tracking_number、flow_status、scene_type、review_status、qso(date,time) 等 | `backend/internal/model/models.go` |
| 看板聚合 | 6 个卡片指标合并成一条 `SUM(CASE WHEN …)` | `backend/internal/handler/dashboard.go` |
| 分页上限 | `size` 夹到 200 | `backend/internal/handler/params.go` |
| 设置快照 | `system_settings` 不再每请求查库 | `backend/internal/handler/settings_cache.go` |
| 公开统计缓存 | 首页计数 60 秒内存快照，写路径失效 | `backend/internal/handler/stats_cache.go` |
| 发号器 | 进程内互斥 + 显式 upsert，替掉读-改-写 | `backend/internal/handler/sequence.go` |
| 批量快递状态 | 单条 UPDATE 替掉 N 次 Save | `backend/internal/handler/card.go` `BatchTrackingUpdate` |
| 呼号搜索 | 前缀 `LIKE 'CS%'`，能走索引 | `backend/internal/handler/params.go` `callSignPattern` |
| 启动迁移 | 先探一行，命中才 UPDATE | `backend/cmd/server/main.go` `normalizeLegacySceneTypes` |
| 限流去重 | `/api` 只挂一次，公开接口不双计 | `backend/cmd/server/main.go` |

### 3.2 仍可做

| 项 | 现状 | 建议 |
|---|---|---|
| 构建预压缩 | 只有 Vite 默认产物 | 加 `.gz` / `.br` 预压缩，由静态层按 `Accept-Encoding` 选 |
| EP 样式体积 | 仍整包引入 `element-plus/dist/index.css` | 组件按需稳定后再拆样式 |
| resize 监听 | `Layout.vue`、`ResponsiveTable.vue` 各注册一个，未节流 | 换 `matchMedia` 的 `change`，或抽一个共享 composable |
| 中缀搜索 | 姓名/地址类仍是 `LIKE '%x%'` | SQLite FTS5，PG 侧 `pg_trgm` |
| SQLite DSN | 默认参数 | 加 WAL / busy_timeout / synchronous=NORMAL |
| 日志 | `gin.Default()` | 生产换 `gin.New()` + `Recovery()` + 精简日志 |
| 连接池 | 未显式设置 | PG 部署时设 MaxOpen/MaxIdle/ConnMaxLifetime |

> 磨砂与合成开销：当前主题 `--p-glass-blur: 0px`，`endfield.css` 不挂 `backdrop-filter`。
> 以后若要加磨砂，只给容器层（卡片、侧栏、顶栏、弹窗），表格本体用半透明纯色。

---

## 四、换肤时改哪里（5 步）

1. **定 Layer 0**：改 `frontend/src/styles/tokens.css` 首个 `:root` 的 `--p-*`。
   先定 `bg / surface / text / line / brand / accent`，再补状态色、控件深灰、圆角、阴影。
2. **对 Layer 1**：新增或调整语义时只动 `--qsl-*` 的映射。
   页面和组件继续读旧名字，不用改模板。
3. **查 Layer 2**：确认 `--el-bg-color`、`--el-text-color-*`、`--el-border-color-*`、`--el-fill-color-*` 仍从 Layer 1 派生。
   主色阶继续用 `color-mix()`，不手写十六进制。
4. **调皮肤层**：`endfield.css` 管网格、切角、硬阴影、黄黑标识；`theme.css` 管 EP 组件细化。
   两处都只写几何与质感，颜色走 `var(--qsl-*)`。
5. **验收**：`/admin/ui-lab` 逐组件核对；`npm run lint:css` 必须零报错；`npm run build` 后硬刷新看首帧是否已定稿。

---

## 五、怎么量

**前端体积**

```powershell
cd frontend; npm run build
Get-ChildItem dist/assets | Sort-Object Length -Descending |
  Select-Object Name, @{n='KB';e={[math]::Round($_.Length/1KB,1)}} -First 15
```

**后端 SQL 次数**（SQLite）

```sql
EXPLAIN QUERY PLAN SELECT * FROM card_records WHERE tracking_number = 'x';
```

应出现 `USING INDEX idx_...`；看到 `SCAN card_records` 说明索引没命中。

**首帧外观**

DevTools → Performance → 勾选 Screenshots → 硬刷新，逐帧看第 1 帧是否已是终末地配色。
出现白底闪一下，先查 `index.html` 的 CSS `<link>` 是否被内联脚本或异步加载打断。

**组件完整性**

打开 `/admin/ui-lab`（界面巡检），对照按钮四态、表单、表格、分页、下拉、日期、tooltip、dialog、switch、tabs、empty 逐项核对。
