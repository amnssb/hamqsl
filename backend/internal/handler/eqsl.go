package handler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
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
