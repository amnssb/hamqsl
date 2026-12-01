package handler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qsl-management/internal/model"
	"qsl-management/pkg/response"
)

// eQSL 实时上传（Outbox）。
//
// 接口：POST https://www.eqsl.cc/qslcard/ImportADIF.cfm
//   - multipart/form-data
//   - 文件字段固定叫 Filename（不是 "file"，改了就收不到）
//   - 账号密码走普通表单字段 EQSL_USER / EQSL_PSWD，不能写进 ADIF
//   - 返回一张 HTML：带注释标记 <!-- Reply form eQSL.cc ADIF Real-time Interface -->，
//     正文里有 "Result: x out of y records added"，
//     以及 Warning: / Error: / Caution: / Information: 开头的提示行
//
// 密码只出现在请求体里。任何错误文本、日志、响应都先过 redactSecret，
// 免得上游把查询串或表单回显到页面上时跟着漏出来。
const (
	eqslFullSince        = "1970-01-01"
	eqslMaxBody          = 2 << 20 // 结果页是 HTML，2MB 已经非常宽裕
	eqslUploadBatch      = 2000    // 一次上传 2000 条，和发号/导入的批量一个量级
	eqslUploadMaxPerCall = 10000   // 单次同步的上限，防止一次点按钮卡十几分钟
	eqslReplyMarker      = "Reply form eQSL.cc ADIF Real-time Interface"

	eqslKeyUsername     = "eqsl_username"
	eqslKeyPassword     = "eqsl_password"
	eqslKeySince        = "eqsl_since"
	eqslKeyLastUploadAt = "eqsl_last_upload_at"
	eqslKeyLastSyncAt   = "eqsl_last_sync_at"
)

// 包级变量：测试用 httptest 换掉，跑完再还原。
var (
	eqslImportEndpoint = "https://www.eqsl.cc/qslcard/ImportADIF.cfm"
	eqslTimeout        = 90 * time.Second
)

// eqslUploadResult 是前端"上传"按钮直接展示的形状。
// Candidates 是这一轮扫到的待传条数，Marked 是真正回写成功的行数，
// Invalid 是被本地筛掉的（缺必填字段），Remaining 是还没轮到的。
type eqslUploadResult struct {
	Candidates int      `json:"candidates"`
	Uploaded   int      `json:"uploaded"`
	Marked     int      `json:"marked"`
	Invalid    int      `json:"invalid"`
	Remaining  int      `json:"remaining"`
	Warnings   []string `json:"warnings,omitempty"`
}

func (h *SettingsHandler) GetEqsl(c *gin.Context) {
	pass := h.getSetting(eqslKeyPassword)
	response.OK(c, gin.H{
		"eqsl_username":       h.getSetting(eqslKeyUsername),
		"eqsl_password":       "",
		"eqsl_password_set":   pass != "",
		"eqsl_since":          h.getSetting(eqslKeySince),
		"eqsl_last_upload_at": h.getSetting(eqslKeyLastUploadAt),
		"eqsl_last_sync_at":   h.getSetting(eqslKeyLastSyncAt),
	})
}

func (h *SettingsHandler) SaveEqsl(c *gin.Context) {
	var req map[string]interface{}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Fail(c, 400, "参数错误")
		return
	}
	if raw, ok := req["eqsl_username"]; ok {
		user, err := cleanEqslUser(asString(raw))
		if err != nil {
			response.Fail(c, 400, err.Error())
			return
		}
		h.setSetting(eqslKeyUsername, user)
	}
	if raw, ok := req["eqsl_since"]; ok {
		since := strings.TrimSpace(asString(raw))
		if since != "" {
			if _, err := time.Parse("2006-01-02", since); err != nil {
				response.Fail(c, 400, "起始日期格式应为 YYYY-MM-DD")
				return
			}
		}
		h.setSetting(eqslKeySince, since)
	}
	if raw, ok := req["eqsl_password"]; ok {
		// 空字符串或旧版掩码表示"不修改"，避免前端整表单提交时把真密码冲掉
		pass := asString(raw)
		if pass != "" && pass != "***" {
			if err := cleanEqslPassword(pass); err != nil {
				response.Fail(c, 400, err.Error())
				return
			}
			h.setSetting(eqslKeyPassword, pass)
		}
	}
	response.OKMsg(c, "eQSL 配置已保存")
}

// UploadEqsl 把本地尚未上传的 QSO 推到 eQSL。
// 失败一律 422：401 会被前端当成登录过期直接清会话，密码错不该把人踢出去。
func (h *SettingsHandler) UploadEqsl(c *gin.Context) {
	user := strings.TrimSpace(h.getSetting(eqslKeyUsername))
	pass := h.getSetting(eqslKeyPassword)
	since := strings.TrimSpace(h.getSetting(eqslKeySince))
	if user == "" || pass == "" {
		response.Fail(c, 422, "请先配置 eQSL 账号密码")
		return
	}
	result, err := uploadEqsl(h.db, user, pass, since)
	if err != nil {
		response.Fail(c, 422, err.Error())
		return
	}
	response.OK(c, result)
}

func cleanEqslUser(s string) (string, error) {
	s = strings.TrimSpace(s)
	if strings.ContainsAny(s, "\r\n\t") {
		return "", errors.New("eQSL 用户名无效")
	}
	if len(s) > 64 {
		return "", errors.New("eQSL 用户名过长")
	}
	return s, nil
}

func cleanEqslPassword(s string) error {
	if len(s) > 200 {
		return errors.New("eQSL 密码过长")
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return errors.New("eQSL 密码无效")
		}
	}
	return nil
}

// uploadEqsl 用 id 游标扫一批待上传的 QSO 推给 eQSL。
//
// 用游标而不是 OFFSET/反复重查：被本地筛掉（缺 MODE、缺波段）的记录
// 不会写 eqsl_qsl_sent，如果每批都从头查，同一批无效记录会被反复捞出来，
// 循环永远走不动。游标只会前进，无效记录跳过就跳过。
func uploadEqsl(db *gorm.DB, user, pass, since string) (eqslUploadResult, error) {
	var result eqslUploadResult

	user = strings.TrimSpace(user)
	since = strings.TrimSpace(since)
	if user == "" || pass == "" {
		return result, errors.New("请先配置 eQSL 账号密码")
	}
	if since == "" {
		since = eqslFullSince
	}
	if _, err := time.Parse("2006-01-02", since); err != nil {
		return result, errors.New("起始日期格式应为 YYYY-MM-DD")
	}
	// 每次同步结束都记一笔时间，失败也记：前端要显示"上次尝试"，
	// 否则连不上 eQSL 时界面会一直停在很久以前。
	defer func() {
		(&SettingsHandler{db: db}).setSetting(eqslKeyLastUploadAt, cstNow().Format(cstLayout))
	}()

	// fail 统一把密码从错误文本里抹掉再往外抛。
	fail := func(err error) (eqslUploadResult, error) {
		return result, errors.New(redactSecret(err.Error(), pass))
	}

	today := cstNow().Format("2006-01-02")
	cursor := uint(0)
	processed := 0

	for processed < eqslUploadMaxPerCall {
		limit := eqslUploadBatch
		if left := eqslUploadMaxPerCall - processed; left < limit {
			limit = left
		}
		var batch []model.QsoRecord
		err := db.Where("eqsl_qsl_sent = ? AND date >= ? AND id > ?", false, since, cursor).
			Order("id").Limit(limit).Find(&batch).Error
		if err != nil {
			return fail(errors.New("读取待上传 QSO 失败"))
		}
		if len(batch) == 0 {
			break
		}
		result.Candidates += len(batch)
		processed += len(batch)
		cursor = batch[len(batch)-1].ID

		data, ids, invalid := buildEQSLADIF(batch, cstNow())
		result.Invalid += invalid
		if len(ids) == 0 {
			// 整批都没有必填字段：继续下一批，别在这里结束
			continue
		}

		body, err := postEQSLADIF(user, pass, data)
		if err != nil {
			return fail(err)
		}
		reply, err := parseEQSLReply(body)
		if err != nil {
			return fail(err)
		}
		if len(reply.Errors) > 0 {
			result.Warnings = append(result.Warnings, reply.Warnings...)
			return fail(eqslReplyError(reply.Errors))
		}
		if !eqslAcceptReply(reply) {
			// 部分被拒（Bad Mode 之类）：不回写已上传标记，把警告交给前端，
			// 用户改完记录再点一次。整轮停下来，避免继续污染后面的批次。
			result.Warnings = append(result.Warnings, reply.Warnings...)
			if len(result.Warnings) == 0 {
				result.Warnings = append(result.Warnings,
					fmt.Sprintf("eQSL 只接收了 %d/%d 条，未回写上传标记", reply.Added, reply.Total))
			}
			break
		}

		result.Uploaded += reply.Added
		marked, err := markEqslSent(db, ids, today)
		if err != nil {
			return fail(errors.New("回写 eQSL 上传标记失败"))
		}
		result.Marked += marked
	}

	if result.Marked > 0 {
		invalidatePublicStatsCache()
	}

	// 还没轮到的条数：剩下的待传记录减去本次被判无效的（那些永远传不上去，
	// 算进剩余量会让界面永远显示"还有 N 条"，用户无从下手）。
	var pending int64
	if err := db.Model(&model.QsoRecord{}).
		Where("eqsl_qsl_sent = ? AND date >= ?", false, since).
		Count(&pending).Error; err == nil {
		left := int(pending) - result.Invalid
		if left < 0 {
			left = 0
		}
		result.Remaining = left
	}
	return result, nil
}

// markEqslSent 只把"尚未标记"的行翻成已上传，并记下日期。
// WHERE 带 eqsl_qsl_sent = false：并发点两次上传时，第二次不会改到已经被标过的行。
//
// 注意列名：EqslQslSDate 经 GORM 的命名策略落成 eqsl_qsl_s_date（S 和 Date 之间
// 会被拆开）。写成 eqsl_qsl_sdate 会直接 no such column。
func markEqslSent(db *gorm.DB, ids []uint, date string) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	const chunk = 500
	changed := 0
	for i := 0; i < len(ids); i += chunk {
		end := i + chunk
		if end > len(ids) {
			end = len(ids)
		}
		res := db.Model(&model.QsoRecord{}).
			Where("id IN ? AND eqsl_qsl_sent = ?", ids[i:end], false).
			Updates(map[string]any{"eqsl_qsl_sent": true, "eqsl_qsl_s_date": date})
		if res.Error != nil {
			// 一条 UPDATE 报错就把这轮标成失败：静默跳过会让记录永远停在"未上传"，
			// 用户点了成功却什么也没变。
			return changed, res.Error
		}
		changed += int(res.RowsAffected)
	}
	return changed, nil
}

// postEQSLADIF 发一次 multipart 上传，返回结果页原始内容。
func postEQSLADIF(user, pass string, adif []byte) ([]byte, error) {
	endpoint, err := url.Parse(eqslImportEndpoint)
	if err != nil || endpoint.Host == "" {
		return nil, errors.New("eQSL 地址无效")
	}

	var payload bytes.Buffer
	w := multipart.NewWriter(&payload)
	// 字段名必须正好是 Filename，eQSL 只认这个名字
	fw, err := w.CreateFormFile("Filename", "hamqsl.adi")
	if err != nil {
		return nil, errors.New("构造 eQSL 上传请求失败")
	}
	if _, err := fw.Write(adif); err != nil {
		return nil, errors.New("构造 eQSL 上传请求失败")
	}
	if err := w.WriteField("EQSL_USER", user); err != nil {
		return nil, errors.New("构造 eQSL 上传请求失败")
	}
	if err := w.WriteField("EQSL_PSWD", pass); err != nil {
		return nil, errors.New("构造 eQSL 上传请求失败")
	}
	if err := w.Close(); err != nil {
		return nil, errors.New("构造 eQSL 上传请求失败")
	}

	req, err := http.NewRequest(http.MethodPost, endpoint.String(), &payload)
	if err != nil {
		return nil, errors.New("无法连接 eQSL")
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("User-Agent", "qsl-management/eqsl-sync")
	req.Header.Set("Accept", "text/html, */*")

	client := &http.Client{
		Timeout: eqslTimeout,
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			// eQSL 的 http 入口会 302 到 https，允许同站跳转，但别跟着跑到别处去
			if len(via) >= 5 || next.URL.Host != via[0].URL.Host {
				return errors.New("redirect")
			}
			return nil
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, classifyEqslNetErr(err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, eqslMaxBody+1))
	if err != nil {
		return nil, errors.New("读取 eQSL 响应失败")
	}
	if len(body) > eqslMaxBody {
		return nil, errors.New("eQSL 返回内容过大")
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, errors.New("eQSL 用户名或密码不正确")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("eQSL 暂时不可用（HTTP %d）", resp.StatusCode)
	}
	return body, nil
}

func classifyEqslNetErr(err error) error {
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return errors.New("eQSL 响应超时，请稍后再试")
	}
	return errors.New("无法连接 eQSL")
}

// eqslReply 是结果页里我们关心的部分。
type eqslReply struct {
	Added    int // Result: x out of y
	Total    int
	Warnings []string // Caution / Information / 非 Error 的 Warning
	Errors   []string // Error: 开头，属于阻塞性失败
}

var (
	eqslResultRe = regexp.MustCompile(`Result:\s*(\d+)\s+out\s+of\s+(\d+)\s+records\s+added`)
	eqslNoticeRe = regexp.MustCompile(`(?i)(Error|Warning|Caution|Information)\s*:\s*([^<>\r\n]{1,300})`)
)

// parseEQSLReply 解析结果页。
//
// 先认标记再剥 HTML：标记本身写在 HTML 注释里，剥完标签就没了，
// 所以标记必须在原始文本上找。
func parseEQSLReply(body []byte) (eqslReply, error) {
	var out eqslReply
	raw := string(body)
	if !strings.Contains(raw, eqslReplyMarker) {
		return out, errors.New("eQSL 返回了无法识别的页面（可能站点维护中，请稍后再试）")
	}
	plain := stripTags(raw)

	// 先抓 Error/Warning 行再找 Result：账号错、整批被拒时 eQSL 不回
	// "Result: x out of y"，先判 Result 会把"用户名或密码不正确"吞成"页面无法识别"。
	for _, hit := range eqslNoticeRe.FindAllStringSubmatch(plain, -1) {
		line := strings.Join(strings.Fields(hit[1]+":"+hit[2]), " ")
		if line == "" {
			continue
		}
		if strings.EqualFold(hit[1], "error") {
			out.Errors = append(out.Errors, line)
			continue
		}
		out.Warnings = append(out.Warnings, line)
	}

	m := eqslResultRe.FindStringSubmatch(plain)
	if m == nil {
		if len(out.Errors) > 0 {
			return out, nil // 由调用方把 Error 行翻成可读错误
		}
		return out, errors.New("eQSL 结果页里没有上传结果（可能站点维护中，请稍后再试）")
	}
	out.Added, _ = strconv.Atoi(m[1])
	out.Total, _ = strconv.Atoi(m[2])
	return out, nil
}

// eqslAcceptReply 判断这一批能不能算"传上去了"。
//
// 只有两种情形认账：
//  1. x == y，全部收下；
//  2. x < y，但每条提示都是重复（对方库里早就有）或 Caution/Information。
//
// x < y 且一条提示都没有时按未全部接收处理：eQSL 悄悄丢掉几条我们却标成
// 已上传，会让这些 QSO 永远不再重试，比误报一次失败糟糕得多。
func eqslAcceptReply(r eqslReply) bool {
	if len(r.Errors) > 0 {
		return false
	}
	if r.Added >= r.Total {
		return true
	}
	if len(r.Warnings) == 0 {
		return false
	}
	for _, w := range r.Warnings {
		if !eqslBenignNotice(w) {
			return false
		}
	}
	return true
}

func eqslBenignNotice(n string) bool {
	l := strings.ToLower(strings.TrimSpace(n))
	return strings.HasPrefix(l, "caution") ||
		strings.HasPrefix(l, "information") ||
		strings.Contains(l, "duplicate")
}

// eqslReplyError 把 Error 行收成一句可读的中文错误。
// 账号密码那条单独说清楚，其余原样带上（调用方已经过 redactSecret）。
func eqslReplyError(errs []string) error {
	joined := strings.Join(errs, "；")
	low := strings.ToLower(joined)
	if strings.Contains(low, "eqsl_user") || strings.Contains(low, "eqsl_pswd") ||
		strings.Contains(low, "password") {
		return errors.New("eQSL 用户名或密码不正确")
	}
	snippet := joined
	if len([]rune(snippet)) > 200 {
		snippet = string([]rune(snippet)[:200])
	}
	return fmt.Errorf("eQSL 拒绝上传：%s", snippet)
}

// ---------------------------------------------------------------------------
// eQSL InBox 拉取 + 总同步
//
// 接口：GET https://www.eqsl.cc/qslcard/DownloadInBox.cfm?UserName=CALL&Password=PASS[&RcvdSince=YYYYMMDDHHMM]
//   - 成功页里写 "Your ADIF log file has been built"，页内给出两个链接（.adi / .txt）。
//     生成的文件只保留几个小时，所以必须拿到链接后立刻二次下载，不能缓存链接留到下次。
//   - 下载到的 ADIF 是 UTC 时间，只有 BAND 没有 FREQ，用 EQSL_QSL_RCVD / EQSL_QSLRDATE /
//     EQSL_AG 表示确认。导入器（importADIFWithOptions + Eqsl:true）已经按这套语义只更新不新建。
//   - 密码在 query 里，任何错误文本都要先过 redactSecret 再往外抛。
const (
	eqslInboxMaxBody = 2 << 20  // 索引页是 HTML，2MB 足够
	eqslInboxAdifMax = 32 << 20 // ADIF 可能很大，和 LoTW 一个量级
	eqslInboxMarker  = "your adif log file has been built"

	// RcvdSince 是 eQSL 自己的紧凑格式：YYYYMMDDHHMM（UTC，不带分隔符）
	eqslInboxSinceLayout = "200601021504"
	// 没有新确认时用它代替真实文件：导入器读到空记录，返回全 0
	eqslEmptyInboxADIF = "<ADIF_VER:5>3.1.6<EOH>"
)

var (
	eqslInboxEndpoint = "https://www.eqsl.cc/qslcard/DownloadInBox.cfm"
	// 抓 href：单双引号都认，.adi / .txt 都先收下，后面再挑。
	eqslInboxLinkRe = regexp.MustCompile(`(?i)href\s*=\s*["']([^"']+)["']`)
	// eqslSyncMu 串行化总同步：上传 + 拉收件箱 + 导入一整套要跑几十秒，
	// 连点两下会让同一批 QSO 传两遍、收件箱也下两遍。
	eqslSyncMu sync.Mutex
)

// eqslSyncResult 是"总同步"按钮的返回形状：上传那一半字段原样带上，
// 再叠加 InBox 导入的计数。JSON 是扁平的，前端直接读。
type eqslSyncResult struct {
	eqslUploadResult
	Imported  int `json:"imported"`
	Updated   int `json:"updated"`
	Skipped   int `json:"skipped"`
	Failed    int `json:"failed"`
	Unmatched int `json:"unmatched"`
}

// SyncEqsl 一次跑完"上传未发送的 QSO + 拉 InBox 确认 + 导入"。
// 失败一律 422：和上传一样，401 会被前端当成登录过期直接清会话。
func (h *SettingsHandler) SyncEqsl(c *gin.Context) {
	user := strings.TrimSpace(h.getSetting(eqslKeyUsername))
	pass := h.getSetting(eqslKeyPassword)
	since := strings.TrimSpace(h.getSetting(eqslKeySince))
	if user == "" || pass == "" {
		response.Fail(c, 422, "请先配置 eQSL 账号密码")
		return
	}
	if !eqslSyncMu.TryLock() {
		response.Fail(c, 409, "eQSL 同步正在进行中，请稍后再试")
		return
	}
	defer eqslSyncMu.Unlock()

	result, err := syncEqsl(h.db, user, pass, since)
	if err != nil {
		response.Fail(c, 422, redactSecret(err.Error(), pass))
		return
	}
	response.OK(c, result)
}

// syncEqsl 先上传再拉收件箱。
//
// 顺序不能反：先把本地新通联推上去，同一轮里就能带回它们的确认，
// 用户点一次按钮就能看到完整结果。上传失败时直接返回，不拉收件箱——
// 账号或网络有问题时拉也是白拉，还会多一次密码过网络的往返。
func syncEqsl(db *gorm.DB, user, pass, since string) (eqslSyncResult, error) {
	var result eqslSyncResult
	settings := &SettingsHandler{db: db}

	up, err := uploadEqsl(db, user, pass, since)
	result.eqslUploadResult = up
	if err != nil {
		return result, err
	}
	// 上传"部分被拒"时 uploadEqsl 也返回 nil，警告已经在 up.Warnings 里，
	// 继续拉收件箱不冲突：确认和上传是两件独立的事。

	sinceLast := strings.TrimSpace(settings.getSetting(eqslKeyLastSyncAt))
	adif, err := fetchEqslInbox(user, pass, since, sinceLast)
	if err != nil {
		// 收件箱没拉成就不动水位，下次还能从上次成功的位置补上。
		return result, err
	}
	imported, err := importADIFWithOptions(db, adif, adifImportOptions{Eqsl: true})
	if err != nil {
		return result, err
	}
	result.Imported = imported.Imported
	result.Updated = imported.Updated
	result.Skipped = imported.Skipped
	result.Failed = imported.Failed
	result.Unmatched = imported.Unmatched

	// 导入跑完（哪怕全都没匹配上）才记水位：unmatched 是对方视角里有、
	// 本地没有的通联，属于正常结果，不该让下次重复拉同一份文件。
	settings.setSetting(eqslKeyLastSyncAt, cstNow().Format(cstLayout))
	return result, nil
}

// fetchEqslInbox 取索引页 -> 挑安全的下载链接 -> 立刻下载 ADIF。
func fetchEqslInbox(user, pass, since, lastSync string) ([]byte, error) {
	fail := func(err error) ([]byte, error) {
		return nil, errors.New(redactSecret(err.Error(), pass))
	}
	base, err := url.Parse(eqslInboxEndpoint)
	if err != nil || base.Host == "" {
		return fail(errors.New("eQSL 收件箱地址无效"))
	}

	q := url.Values{}
	q.Set("UserName", user)
	q.Set("Password", pass)
	if rcvd := eqslRcvdSince(since, lastSync); rcvd != "" {
		q.Set("RcvdSince", rcvd)
	}
	indexURL := *base
	indexURL.RawQuery = q.Encode()

	page, err := eqslInboxGet(indexURL.String(), eqslInboxMaxBody, "eQSL 返回的收件箱页面过大")
	if err != nil {
		return fail(err)
	}
	if !strings.Contains(strings.ToLower(string(page)), eqslInboxMarker) {
		// 没有新卡时 eQSL 不回生成页，而是 "There were 0 records" / "no QSLs"：
		// 这不是错误，当成空文件交给导入器，水位照常推进。
		if eqslInboxEmpty(page) {
			return []byte(eqslEmptyInboxADIF), nil
		}
		return fail(errors.New("eQSL 收件箱返回了无法识别的页面（可能账号密码不对，或站点维护中）"))
	}

	link, err := pickEqslInboxLink(page, base)
	if err != nil {
		return fail(err)
	}
	// 文件只保留几小时：拿到链接马上二次下载。
	adif, err := eqslInboxGet(link.String(), eqslInboxAdifMax,
		"eQSL 返回的 ADIF 超过 32MB，请把起始日期调近一些后分段同步")
	if err != nil {
		return fail(err)
	}
	if !looksLikeADIF(adif) {
		return fail(errors.New("eQSL 返回的文件不是有效的 ADIF（缺少 <EOH>/<EOR>），请稍后再试"))
	}
	return adif, nil
}

// eqslRcvdSince 算 RcvdSince：优先用上次同步成功的时间（减 1 小时容错，
// eQSL 的记录时间有几分钟到几十分钟的延迟），否则退回配置里的起始日期。
// 都没有就不带这个参数，eQSL 会返回全部记录，重复的靠导入器去重吃掉。
//
// 时区：eqsl_last_sync_at / eqsl_since 都是东八区墙钟，eQSL 按 UTC 理解 RcvdSince，
// 所以必须换算成 UTC 再格式化。按 CST 直接发出去会让水位比真实时间晚 8 小时，
// 最近几个小时的确认一直被跳过；反向（UTC 偏早）只是多拉一点，去重会吃掉。
func eqslRcvdSince(since, lastSync string) string {
	lastSync = strings.TrimSpace(lastSync)
	if lastSync != "" {
		// 存量数据里可能是 cstLayout，也可能是手填的分钟精度，两种都认。
		for _, layout := range []string{cstLayout, "2006-01-02 15:04"} {
			if t, err := time.ParseInLocation(layout, lastSync, cstZone); err == nil {
				return t.Add(-time.Hour).UTC().Format(eqslInboxSinceLayout)
			}
		}
	}
	since = strings.TrimSpace(since)
	if since != "" {
		if t, err := time.ParseInLocation("2006-01-02", since, cstZone); err == nil {
			// 起始日期是 CST 当天 00:00，折成 UTC 就是前一天 16:00。
			// 用完整时刻而不是只取 UTC 日期：只取日期会再往前丢 16 小时，
			// 拉回来的全是重复记录，白占带宽。
			return t.UTC().Format(eqslInboxSinceLayout)
		}
	}
	return ""
}

// eqslInboxEmpty 判断没有 marker 的页面是不是"这次没有新确认"。
// 只看纯文本（去标签、小写），避免被 HTML 属性里的字样误导。
func eqslInboxEmpty(page []byte) bool {
	plain := strings.ToLower(stripTags(string(page)))
	for _, marker := range []string{"no qsl", "no records", "0 records"} {
		if strings.Contains(plain, marker) {
			return true
		}
	}
	return false
}

// eqslInboxGet 发一次 GET 并返回原始内容。
// 和 PR2 的上传保持同一套：90s 超时、同 host 重定向 ≤5、401/403 说成账号密码错。
func eqslInboxGet(rawURL string, limit int64, tooBig string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, errors.New("无法连接 eQSL")
	}
	req.Header.Set("User-Agent", "qsl-management/eqsl-sync")
	req.Header.Set("Accept", "text/html, text/plain, */*")

	client := &http.Client{
		Timeout: eqslTimeout,
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if len(via) >= 5 || next.URL.Host != via[0].URL.Host {
				return errors.New("redirect")
			}
			return nil
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, classifyEqslNetErr(err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, errors.New("读取 eQSL 响应失败")
	}
	if int64(len(body)) > limit {
		return nil, errors.New(tooBig)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, errors.New("eQSL 用户名或密码不正确")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("eQSL 暂时不可用（HTTP %d）", resp.StatusCode)
	}
	return body, nil
}

// pickEqslInboxLink 从索引页里挑一个可下载的链接，优先 .adi。
// 页面里还会有一堆导航链接，全部按 eqslInboxLinkSafe 过滤掉。
func pickEqslInboxLink(page []byte, base *url.URL) (*url.URL, error) {
	var firstPick, firstAdi *url.URL
	sawLink := false
	for _, m := range eqslInboxLinkRe.FindAllSubmatch(page, -1) {
		raw := strings.TrimSpace(html.UnescapeString(string(m[1])))
		if raw == "" {
			continue
		}
		ref, err := url.Parse(raw)
		if err != nil {
			continue
		}
		sawLink = true
		abs := base.ResolveReference(ref)
		if !eqslInboxLinkSafe(abs, base) {
			continue
		}
		if strings.HasSuffix(strings.ToLower(abs.Path), ".adi") {
			if firstAdi == nil {
				firstAdi = abs
			}
			continue
		}
		if firstPick == nil {
			firstPick = abs
		}
	}
	switch {
	case firstAdi != nil:
		return firstAdi, nil
	case firstPick != nil:
		return firstPick, nil
	case sawLink:
		return nil, errors.New("eQSL 收件箱里的下载链接不安全，已中止下载")
	default:
		return nil, errors.New("eQSL 收件箱里没有可下载的 ADIF 链接（可能还没有新的确认）")
	}
}

// eqslInboxLinkSafe 判断下载链接能不能跟。
//
//  1. 只认 http/https；
//  2. 路径必须落在 /DownloadedFiles/ 或 /qslcard/DownloadedFiles/（大小写不敏感）；
//  3. host 只认 eqsl.cc / www.eqsl.cc，且必须 https——生产索引页本身就是 https；
//  4. 与索引页同源（scheme+host 完全一致）也放行：本地自建镜像和测试服务器
//     的索引页是 http，链接只能是同源的 http。生产端点是 https，
//     所以这条在生产里等价于"https 同站"。
func eqslInboxLinkSafe(u, base *url.URL) bool {
	if u == nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return false
	}
	path := strings.ToLower(u.Path)
	if !strings.HasPrefix(path, "/downloadedfiles/") &&
		!strings.HasPrefix(path, "/qslcard/downloadedfiles/") {
		return false
	}
	if strings.EqualFold(u.Scheme, base.Scheme) && strings.EqualFold(u.Host, base.Host) {
		return true
	}
	if scheme != "https" {
		return false
	}
	return host == "eqsl.cc" || host == "www.eqsl.cc"
}
