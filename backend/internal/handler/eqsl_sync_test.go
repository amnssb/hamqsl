package handler

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"qsl-management/internal/model"
)

// useEqslSyncServers 同时换掉上传端点和收件箱端点。
// 收件箱端点保留真实的 /qslcard/DownloadInBox.cfm 路径：
// 链接安全校验里有路径前缀检查，路径换了会掩盖问题。
func useEqslSyncServers(t *testing.T, importH, inboxH http.Handler, timeout time.Duration) {
	t.Helper()
	importSrv := httptest.NewServer(importH)
	inboxSrv := httptest.NewServer(inboxH)
	oldImport, oldInbox, oldTimeout := eqslImportEndpoint, eqslInboxEndpoint, eqslTimeout
	eqslImportEndpoint = importSrv.URL
	eqslInboxEndpoint = inboxSrv.URL + "/qslcard/DownloadInBox.cfm"
	if timeout > 0 {
		eqslTimeout = timeout
	}
	t.Cleanup(func() {
		eqslImportEndpoint = oldImport
		eqslInboxEndpoint = oldInbox
		eqslTimeout = oldTimeout
		importSrv.Close()
		inboxSrv.Close()
	})
}

// eqslNoUpload 用在没有待传记录的用例里：真的发来上传请求说明逻辑串了。
func eqslNoUpload(t *testing.T) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("不该有 QSO 需要上传，却收到了 %s", r.URL.Path)
	})
}

// eqslInboxPage 拼一张"已生成文件"的索引页，链接放在 href 里。
func eqslInboxPage(href string) string {
	return `<!doctype html><html><body><p>Your ADIF log file has been built.</p>` +
		`<a href="` + href + `">download</a></body></html>`
}

func runEqslSync(t *testing.T, h *SettingsHandler) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/settings/eqsl/sync", nil)
	h.SyncEqsl(c)
	return rec
}

func parseEqslSyncResult(t *testing.T, rec *httptest.ResponseRecorder) eqslSyncResult {
	t.Helper()
	var parsed struct {
		Data eqslSyncResult `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("解析同步结果失败: %v (%s)", err, rec.Body.String())
	}
	return parsed.Data
}

func eqslSettingValue(t *testing.T, db *gorm.DB, key string) string {
	t.Helper()
	var row model.SystemSetting
	if err := db.Where("key = ?", key).First(&row).Error; err != nil {
		return ""
	}
	return row.Value
}

// 全链路：上传未发送的 QSO -> 拉收件箱 -> 只更新已有记录。
func TestSyncEqslUploadsThenImportsInbox(t *testing.T) {
	const secret = "{{SECRET_m3fkq7za}}"
	db := newTestDB(t)
	h := newEqslHandler(t, db, secret)

	// 待上传：本地新通联
	fresh := createEqslQso(t, db, "QSO-010001", "JA1ABC", "2026-11-01", "16:05")
	// 早就传过（eqsl_qsl_sent=true）、但对方还没确认
	stale := model.QsoRecord{
		RecordCode: "QSO-010002", CallSign: "K1XYZ", Date: "2026-11-03", Time: "09:00",
		Band: "40m", Freq: "7.074", Mode: "CW", EqslQslSent: true,
	}
	if err := db.Create(&stale).Error; err != nil {
		t.Fatalf("建 QSO 失败: %v", err)
	}

	const inboxADIF = "<PROGRAMID:21>eQSL.cc DownloadInBox<EOH>" +
		"<CALL:6>JA1ABC<QSO_DATE:8>20261101<TIME_ON:4>0805<BAND:3>20M<MODE:3>FT8" +
		"<EQSL_QSL_RCVD:1>Y<EQSL_QSLRDATE:8>20261102<EQSL_AG:1>Y<EOR>" +
		"<CALL:5>K1XYZ<QSO_DATE:8>20261103<TIME_ON:4>0100<BAND:3>40M<MODE:2>CW" +
		"<EQSL_QSL_RCVD:1>Y<EQSL_QSLRDATE:8>20261104<EOR>"

	var inboxHits int
	useEqslSyncServers(t,
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				t.Errorf("上传必须用 POST，实际 %s", r.Method)
			}
			if err := r.ParseMultipartForm(4 << 20); err != nil {
				t.Errorf("解析 multipart 失败: %v", err)
				return
			}
			io.WriteString(w, eqslTestMarker+"<html>Result: 1 out of 1 records added</html>")
		}),
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			inboxHits++
			if strings.HasSuffix(strings.ToLower(r.URL.Path), ".cfm") {
				// 只有索引页带账号密码；下载链接里不该再有密码
				if got := r.URL.Query().Get("UserName"); got != "BA4SLT" {
					t.Errorf("UserName 不对: %q", got)
				}
				if got := r.URL.Query().Get("Password"); got != secret {
					t.Errorf("Password 不对: %q", got)
				}
				io.WriteString(w, eqslInboxPage("/qslcard/DownloadedFiles/BA4SLT.adi"))
				return
			}
			if strings.Contains(r.URL.RawQuery, secret) {
				t.Errorf("下载链接里不该带密码: %s", r.URL.RawQuery)
			}
			io.WriteString(w, inboxADIF)
		}), 0)

	rec := runEqslSync(t, h)
	if rec.Code != http.StatusOK {
		t.Fatalf("同步应成功，实际 %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("响应里出现了密码: %s", rec.Body.String())
	}
	if inboxHits != 2 {
		t.Fatalf("收件箱应被请求两次（索引页 + ADIF），实际 %d", inboxHits)
	}

	got := parseEqslSyncResult(t, rec)
	if got.Candidates != 1 || got.Marked != 1 || got.Uploaded != 1 {
		t.Fatalf("上传计数不对: %+v", got)
	}
	if got.Imported != 0 || got.Updated != 2 || got.Unmatched != 0 || got.Failed != 0 {
		t.Fatalf("InBox 导入计数不对（应只更新 2 条）: %+v", got)
	}
	if len(got.Warnings) != 0 {
		t.Fatalf("不该有警告: %+v", got.Warnings)
	}

	var freshRow model.QsoRecord
	if err := db.First(&freshRow, fresh.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !freshRow.EqslQslSent {
		t.Fatalf("待上传的 QSO 没有标记已上传: %+v", freshRow)
	}
	if !freshRow.EqslQslRcvd || freshRow.EqslQslDate != "2026-11-02" || !freshRow.EqslAg {
		t.Fatalf("eQSL 确认没有写进本轮上传的那条: %+v", freshRow)
	}

	var staleRow model.QsoRecord
	if err := db.First(&staleRow, stale.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !staleRow.EqslQslRcvd || staleRow.EqslQslDate != "2026-11-04" {
		t.Fatalf("已存在的 QSO 应补上 eQSL 确认: %+v", staleRow)
	}

	lastSync := eqslSettingValue(t, db, eqslKeyLastSyncAt)
	if lastSync == "" {
		t.Fatal("同步成功后应写 eqsl_last_sync_at")
	}
	if _, err := time.ParseInLocation(cstLayout, lastSync, cstZone); err != nil {
		t.Fatalf("eqsl_last_sync_at 格式不对: %q", lastSync)
	}
}

// 索引页缺标记：422，且不写水位。
func TestSyncEqslRejectsUnrecognizedInboxPage(t *testing.T) {
	const secret = "{{SECRET_t8wq2nve}}"
	db := newTestDB(t)
	h := newEqslHandler(t, db, secret)

	useEqslSyncServers(t, eqslNoUpload(t),
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, "<html><body>maintenance "+secret+"</body></html>")
		}), 0)

	rec := runEqslSync(t, h)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("缺标记应 422，实际 %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "无法识别") {
		t.Fatalf("应提示页面无法识别: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("错误响应带回了密码: %s", rec.Body.String())
	}
	if v := eqslSettingValue(t, db, eqslKeyLastSyncAt); v != "" {
		t.Fatalf("失败时不该写 eqsl_last_sync_at，实际 %q", v)
	}
}

// 下载链接不安全：外站 / http 一律拒绝，且不去请求它。
func TestSyncEqslRejectsUnsafeInboxLink(t *testing.T) {
	cases := []struct {
		name string
		href string
	}{
		{name: "外站", href: "https://evil.example/qslcard/DownloadedFiles/x.adi"},
		{name: "http", href: "http://www.eqsl.cc/qslcard/DownloadedFiles/x.adi"},
		{name: "外站带路径伪装", href: "http://127.0.0.1:1/qslcard/DownloadedFiles/x.adi"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const secret = "{{SECRET_vk2m7rqj}}"
			db := newTestDB(t)
			h := newEqslHandler(t, db, secret)

			// 超时压短：万一实现真的去跟了链接，也只会快速失败而不是卡 90 秒
			useEqslSyncServers(t, eqslNoUpload(t),
				http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					io.WriteString(w, eqslInboxPage(tc.href))
				}), 2*time.Second)

			rec := runEqslSync(t, h)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("不安全链接应 422，实际 %d %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), "不安全") {
				t.Fatalf("应提示链接不安全: %s", rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), secret) {
				t.Fatalf("错误响应带回了密码: %s", rec.Body.String())
			}
			if v := eqslSettingValue(t, db, eqslKeyLastSyncAt); v != "" {
				t.Fatalf("失败时不该写 eqsl_last_sync_at，实际 %q", v)
			}
		})
	}
}

// 下载回来的文件不是 ADIF（没有 EOH/EOR）：422，不写水位。
func TestSyncEqslRejectsNonADIFDownload(t *testing.T) {
	const secret = "{{SECRET_qd4x9lhe}}"
	db := newTestDB(t)
	h := newEqslHandler(t, db, secret)

	useEqslSyncServers(t, eqslNoUpload(t),
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(strings.ToLower(r.URL.Path), ".adi") {
				// 有字段但既没有 <EOH> 也没有 <EOR>，不是完整的 ADIF
				io.WriteString(w, "<CALL:6>JA1ABC<QSO_DATE:8>20261101<TIME_ON:4>1600")
				return
			}
			io.WriteString(w, eqslInboxPage("/qslcard/DownloadedFiles/BA4SLT.adi"))
		}), 0)

	rec := runEqslSync(t, h)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("非 ADIF 应 422，实际 %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "ADIF") {
		t.Fatalf("应提示 ADIF 格式不对: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("错误响应带回了密码: %s", rec.Body.String())
	}
	if v := eqslSettingValue(t, db, eqslKeyLastSyncAt); v != "" {
		t.Fatalf("失败时不该写 eqsl_last_sync_at，实际 %q", v)
	}
}

// 没有新确认时 eQSL 不回生成页，而是 "There were 0 records"：
// 这不是失败，也不能把水位卡住。
func TestSyncEqslTreatsEmptyInboxAsSuccess(t *testing.T) {
	const secret = "{{SECRET_0zrm5kdf}}"
	db := newTestDB(t)
	h := newEqslHandler(t, db, secret)

	useEqslSyncServers(t, eqslNoUpload(t),
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(strings.ToLower(r.URL.Path), ".adi") {
				t.Errorf("空收件箱不该去下载文件: %s", r.URL.Path)
				return
			}
			io.WriteString(w, "<html><body>There were 0 records</body></html>")
		}), 0)

	rec := runEqslSync(t, h)
	if rec.Code != http.StatusOK {
		t.Fatalf("空收件箱应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	got := parseEqslSyncResult(t, rec)
	if got.Imported != 0 || got.Updated != 0 || got.Unmatched != 0 || got.Skipped != 0 || got.Failed != 0 {
		t.Fatalf("空收件箱的导入计数应全 0: %+v", got)
	}
	if v := eqslSettingValue(t, db, eqslKeyLastSyncAt); v == "" {
		t.Fatal("空收件箱也应推进 eqsl_last_sync_at")
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("响应里出现了密码: %s", rec.Body.String())
	}
}

// RcvdSince 的取值：上次同步时间减 1 小时后折成 UTC；没有水位时用起始日期的 UTC 零点；
// 两者都没有就不带这个参数（eQSL 返回全部，重复靠导入器去重）。
func TestSyncEqslRcvdSinceWindow(t *testing.T) {
	const emptyInbox = "<PROGRAMID:21>eQSL.cc DownloadInBox<EOH>"

	// 跑一次同步，返回索引页请求里的 RcvdSince；请求里没有该参数时返回空串。
	captureRcvdSince := func(t *testing.T, h *SettingsHandler) string {
		t.Helper()
		var since string
		var saw bool
		useEqslSyncServers(t, eqslNoUpload(t),
			http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(strings.ToLower(r.URL.Path), ".adi") {
					io.WriteString(w, emptyInbox)
					return
				}
				if v, ok := r.URL.Query()["RcvdSince"]; ok {
					saw, since = true, v[0]
				}
				io.WriteString(w, eqslInboxPage("/qslcard/DownloadedFiles/BA4SLT.adi"))
			}), 0)

		rec := runEqslSync(t, h)
		if rec.Code != http.StatusOK {
			t.Fatalf("同步应成功，实际 %d %s", rec.Code, rec.Body.String())
		}
		if !saw {
			return ""
		}
		return since
	}

	// eQSL 按 UTC 理解 RcvdSince，本地存的是 CST 墙钟，必须换算：
	// 2026-11-30 10:30 CST = 2026-11-30 02:30 UTC，再减 1 小时 = 01:30 UTC
	t.Run("上次同步时间减一小时并折成 UTC", func(t *testing.T) {
		db := newTestDB(t)
		h := newEqslHandler(t, db, "{{SECRET_hy6p0sda}}")
		h.setSetting(eqslKeyLastSyncAt, "2026-11-30 10:30:00")

		if got := captureRcvdSince(t, h); got != "202611300130" {
			t.Fatalf("RcvdSince 应为 202611300130，实际 %q", got)
		}
	})

	// 起始日期是 CST 当天 00:00：2024-01-01 00:00 CST = 2023-12-31 16:00 UTC。
	// 宁可往前多拉 8 小时，也不能晚 8 小时把新确认漏掉。
	t.Run("起始日期按 UTC 计算", func(t *testing.T) {
		db := newTestDB(t)
		h := newEqslHandler(t, db, "{{SECRET_hy6p0sda2}}")
		h.setSetting(eqslKeySince, "2024-01-01")

		if got := captureRcvdSince(t, h); got != "202312311600" {
			t.Fatalf("RcvdSince 应为 202312311600，实际 %q", got)
		}
	})

	t.Run("没有水位且起始日期为空", func(t *testing.T) {
		db := newTestDB(t)
		h := newEqslHandler(t, db, "{{SECRET_hy6p0sda3}}")
		h.setSetting(eqslKeySince, "")

		if got := captureRcvdSince(t, h); got != "" {
			t.Fatalf("没有水位也没有起始日期时不该带 RcvdSince，实际 %q", got)
		}
	})
}

// GetEqsl 要把上次同步时间带出来。
func TestGetEqslReturnsLastSyncAt(t *testing.T) {
	db := newTestDB(t)
	invalidateSettingsCache()
	t.Cleanup(invalidateSettingsCache)
	h := NewSettingsHandler(db)
	h.setSetting(eqslKeyLastSyncAt, "2026-11-30 08:00:00")

	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/settings/eqsl", nil)
	h.GetEqsl(c)
	if rec.Code != http.StatusOK {
		t.Fatalf("读取设置失败 %d %s", rec.Code, rec.Body.String())
	}

	var parsed struct {
		Data struct {
			LastSync string `json:"eqsl_last_sync_at"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Data.LastSync != "2026-11-30 08:00:00" {
		t.Fatalf("eqsl_last_sync_at 回显不对: %q (%s)", parsed.Data.LastSync, rec.Body.String())
	}
}

// 没配账号密码：422，且不碰网络。
func TestSyncEqslRequiresAccount(t *testing.T) {
	db := newTestDB(t)
	invalidateSettingsCache()
	t.Cleanup(invalidateSettingsCache)
	h := NewSettingsHandler(db)

	rec := runEqslSync(t, h)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("未配置账号应 422，实际 %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "请先配置 eQSL 账号密码") {
		t.Fatalf("应提示先配置账号: %s", rec.Body.String())
	}
}

// 同一时刻只允许一次同步：并发点第二下直接 409，不去排队等几十秒。
func TestSyncEqslRejectsConcurrentCall(t *testing.T) {
	const secret = "{{SECRET_9tqz3wmc}}"
	db := newTestDB(t)
	h := newEqslHandler(t, db, secret)

	eqslSyncMu.Lock()
	defer eqslSyncMu.Unlock()

	rec := runEqslSync(t, h)
	if rec.Code != http.StatusConflict {
		t.Fatalf("正在同步时应 409，实际 %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "正在进行中") {
		t.Fatalf("应提示同步正在进行: %s", rec.Body.String())
	}
}
