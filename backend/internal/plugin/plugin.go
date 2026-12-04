package plugin

import (
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"qsl-management/internal/middleware"
	"qsl-management/internal/model"
	"qsl-management/pkg/response"
)

// pluginStateTTL 启用状态快照的存活时间。
// 开关本身走 SetEnabled 主动失效，这个 TTL 只是兜底（比如直接改库的情况）。
const pluginStateTTL = 5 * time.Second

// Info 插件元数据
type Info struct {
	Name        string   `json:"name"`
	Title       string   `json:"title"`
	Version     string   `json:"version"`
	Description string   `json:"description"`
	Kind        string   `json:"kind"`               // feature = 功能插件（注入路由）；保留字段以兼容前端读取
	Swatches    []string `json:"swatches,omitempty"` // 插件页色点；保留字段以兼容前端读取
}

// Plugin 插件接口。
// 功能插件在 Routes 中向 /api/ext/<name> 组注入路由，
// 该组已自动携带认证与启停守卫（插件禁用时路由返回 404 QSL-PLUGIN-OFF）。
type Plugin interface {
	Meta() Info
	// Init 启动时对已启用插件调用一次（建表/迁移/预热），失败仅记日志不阻塞启动
	Init(db *gorm.DB) error
	// Routes 向 /api/ext/<name> 组注册路由。这组要登录。
	Routes(rg *gin.RouterGroup)
}

// OpenReader 可选。功能插件再实现它，就会多一组无需登录的只读路由
// /api/public/ext/<name>，仍受启停守卫（禁用返回 404）。
// 给博客、QRZ 简介这种外部页面取展示数据。不要在这里放写操作。
type OpenReader interface {
	OpenRoutes(rg *gin.RouterGroup)
}

// Manager 插件注册表与运行时管理。
// 启停状态持久化在 system_settings（key = plugin_enabled_<name>），
// 功能路由常驻注册、按请求校验开关 → 启停即时生效，无需重启进程。
type Manager struct {
	mu    sync.RWMutex
	db    *gorm.DB
	items map[string]Plugin
	order []string

	// 启用状态的内存缓存：IsEnabled 在每个 /api/ext/* 请求上都会调用。
	// 开关切换频率极低，用 5 秒 TTL 的快照，SetEnabled 时主动失效。
	stateMu   sync.RWMutex
	stateAt   time.Time
	stateSnap map[string]bool
}

func NewManager(db *gorm.DB) *Manager {
	return &Manager{db: db, items: make(map[string]Plugin)}
}

// Register 注册插件（按注册顺序展示；重名忽略并记日志）
func (m *Manager) Register(p Plugin) {
	meta := p.Meta()
	if meta.Name == "" {
		log.Printf("[plugin] 忽略未命名插件")
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.items[meta.Name]; dup {
		log.Printf("[plugin] 重复注册 %s，已忽略", meta.Name)
		return
	}
	m.items[meta.Name] = p
	m.order = append(m.order, meta.Name)
}

// Factory 是插件文件在 init 里交出来的构造方法。这时还没接上数据库。
type Factory func(db *gorm.DB) Plugin

type candidate struct {
	order int     // 小的先装上；同数字时按登记先后
	new   Factory // 拿到数据库再生成插件
}

var candidates []candidate // 各插件文件的 init 往这里追加；main 启动时一次性装上

// Add 登记一个插件。
//
// order 小的先装上；同数字时按登记先后（init 按文件名跑）。
// 新插件挑一个空档数字即可，不用改已经在用的数字。
func Add(order int, new Factory) {
	candidates = append(candidates, candidate{order: order, new: new}) // 文件在，插件就在；删掉文件，这一行不再跑
}

// Install 按 order 把已经登记的插件装进管理器。
func (m *Manager) Install(db *gorm.DB) {
	sorted := append([]candidate(nil), candidates...) // 拷一份再排，同数字时仍按登记先后
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].order < sorted[j].order
	})
	for _, c := range sorted {
		m.Register(c.new(db)) // 重名会被 Register 丢掉并记一条日志
	}
}

func (m *Manager) settingKey(name string) string { return "plugin_enabled_" + name }

// setSetting 先加载再更新的 upsert 模式：
// db.Save 对 ID=0 的 struct 走 INSERT，会撞 key 唯一索引并静默失败（见 HANDOFF 坑记录）
// 错误必须交回调用方：开关没写进去却报"已启用"，用户下次刷新会看到开关又弹回去。
func (m *Manager) setSetting(key, val string) error {
	var s model.SystemSetting
	if err := m.db.Where("key = ?", key).First(&s).Error; err != nil {
		return m.db.Create(&model.SystemSetting{Key: key, Value: val}).Error
	}
	return m.db.Model(&s).Update("value", val).Error
}

// IsEnabled 插件是否启用（未注册的插件恒为 false；未设置过开关的插件默认禁用 → 升级零行为变化）
func (m *Manager) IsEnabled(name string) bool {
	m.mu.RLock()
	_, ok := m.items[name]
	m.mu.RUnlock()
	if !ok {
		return false
	}
	return m.enabledSnapshot()[name]
}

// enabledSnapshot 一次性读出全部 plugin_enabled_* 开关。
// 单次全表读（几十行）远比"每个插件查一次"便宜，尤其在公开页首屏。
func (m *Manager) enabledSnapshot() map[string]bool {
	m.stateMu.RLock()
	if m.stateSnap != nil && time.Since(m.stateAt) < pluginStateTTL {
		snap := m.stateSnap
		m.stateMu.RUnlock()
		return snap
	}
	m.stateMu.RUnlock()

	// 插件开关在多个请求路径上都会读这份快照。
	// 过期时只让一个请求查库，另一个等结果，避免同一瞬间打两次。
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	if m.stateSnap != nil && time.Since(m.stateAt) < pluginStateTTL {
		return m.stateSnap
	}

	var rows []model.SystemSetting
	snap := make(map[string]bool)
	if err := m.db.Model(&model.SystemSetting{}).
		Select("key, value").
		Where("key LIKE ?", m.settingKey("")+"%").
		Find(&rows).Error; err != nil {
		if m.stateSnap != nil {
			return m.stateSnap // 这次没读到就继续用上一份
		}
		return snap
	}
	for _, r := range rows {
		snap[strings.TrimPrefix(r.Key, m.settingKey(""))] = r.Value == "true"
	}
	m.stateSnap = snap
	m.stateAt = time.Now()
	return snap
}

// invalidatePluginState 让下一次 IsEnabled 重新查库
func (m *Manager) invalidatePluginState() {
	m.stateMu.Lock()
	m.stateSnap = nil
	m.stateAt = time.Time{}
	m.stateMu.Unlock()
}

// SetEnabled 落盘开关。启用时立即跑一次 Init（建表/预热），
// 失败则把开关回退——不能让用户以为启用成功、接口却一直 500。
// Init 幂等（启动时已启用过的插件也会再跑），InitEnabled 与这里共用这一份。
func (m *Manager) SetEnabled(name string, on bool) error {
	v := "false"
	if on {
		v = "true"
	}
	if err := m.setSetting(m.settingKey(name), v); err != nil {
		return err
	}
	// 开关立即生效，不等 TTL
	m.invalidatePluginState()

	if on {
		p, ok := m.items[name]
		if !ok {
			return nil
		}
		if err := p.Init(m.db); err != nil {
			m.SetEnabledRollback(name)
			return fmt.Errorf("插件 %s 初始化失败: %w", name, err)
		}
		log.Printf("[plugin] 已启用: %s", name)
	}
	return nil
}

// SetEnabledRollback 把开关写回 false。给 Init 失败的启用请求兜底；
// 写不进去只能记日志，下次读快照会以库里为准。
func (m *Manager) SetEnabledRollback(name string) {
	if err := m.setSetting(m.settingKey(name), "false"); err != nil {
		log.Printf("[plugin] %s 回退开关失败: %v", name, err)
	}
	m.invalidatePluginState()
}

// InitEnabled 启动时对已启用插件执行 Init
func (m *Manager) InitEnabled() {
	for _, name := range m.order {
		if !m.IsEnabled(name) {
			continue
		}
		if err := m.items[name].Init(m.db); err != nil {
			log.Printf("[plugin] %s Init 失败: %v", name, err)
		} else {
			log.Printf("[plugin] 已启用: %s", name)
		}
	}
}

// Mount 注册管理端点并挂载功能插件路由。
// 管理端点自带 AuthRequired；功能插件统一挂 /api/ext/<name>/...，
// 与 /api/plugins/:name/... 参数段分离，规避 gin 路由树静态/参数段混挂歧义。
func (m *Manager) Mount(api *gin.RouterGroup) {
	api.GET("/plugins", middleware.AuthRequired(m.db), m.handleList)
	api.POST("/plugins/:name/enable", middleware.AuthRequired(m.db), m.handleToggle(true))
	api.POST("/plugins/:name/disable", middleware.AuthRequired(m.db), m.handleToggle(false))
	for _, name := range m.order {
		p := m.items[name]
		g := api.Group("/ext/"+name, middleware.AuthRequired(m.db), m.enabledGuard(name))
		p.Routes(g)
	}
}

// MountOpen 把实现了 OpenReader 的插件挂到 /api/public/ext/<name>。
// pub 是已经建好的 /api/public 组。不挂认证：调用方是别人的网页，没有本站令牌。
func (m *Manager) MountOpen(pub *gin.RouterGroup) {
	for _, name := range m.order {
		p := m.items[name]
		op, ok := p.(OpenReader)
		if !ok {
			continue
		}
		g := pub.Group("/ext/"+name, m.enabledGuard(name))
		op.OpenRoutes(g)
	}
}

func (m *Manager) enabledGuard(name string) gin.HandlerFunc {
	return func(c *gin.Context) {
		// 预检没有正文。禁用时如果把它挡成没有 CORS 头的 404，浏览器会当成网络失败，
		// 调用方的 `if (res.status === 404)` 永远走不到。先放行，由路由回 204。
		if c.Request.Method == http.MethodOptions && strings.HasPrefix(c.Request.URL.Path, "/api/public/") {
			c.Next()
			return
		}
		if !m.IsEnabled(name) {
			if strings.HasPrefix(c.Request.URL.Path, "/api/public/") {
				// 不缓存：启用之后 CDN 不能继续把「插件未启用」发给 QRZ。
				middleware.AllowPublicEmbed(c)
				c.Header("Cache-Control", "no-store")
			}
			c.AbortWithStatusJSON(404, gin.H{"code": "QSL-PLUGIN-OFF", "message": "插件未启用"})
			return
		}
		c.Next()
	}
}

func (m *Manager) handleList(c *gin.Context) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	enabled := m.enabledSnapshot()
	items := make([]gin.H, 0, len(m.order))
	for _, name := range m.order {
		meta := m.items[name].Meta()
		row := gin.H{
			"name":        meta.Name,
			"title":       meta.Title,
			"version":     meta.Version,
			"description": meta.Description,
			"kind":        meta.Kind,
			"enabled":     enabled[name],
		}
		if len(meta.Swatches) > 0 {
			row["swatches"] = meta.Swatches // 插件页色点；功能插件没有这一项
		}
		items = append(items, row)
	}
	response.OK(c, gin.H{"items": items})
}

func (m *Manager) handleToggle(on bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		name := c.Param("name")
		m.mu.RLock()
		_, ok := m.items[name]
		m.mu.RUnlock()
		if !ok {
			response.Fail(c, 404, "插件不存在")
			return
		}
		if err := m.SetEnabled(name, on); err != nil {
			response.Fail(c, 500, err.Error())
			return
		}
		verb := "已禁用"
		if on {
			verb = "已启用"
		}
		response.OKMsg(c, "插件 "+name+" "+verb+"，即时生效")
	}
}
