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

const eqslTestMarker = "<!-- Reply form eQSL.cc ADIF Real-time Interface -->"

func useEqslServer(t *testing.T, h http.Handler, timeout time.Duration) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	oldURL, oldTimeout := eqslImportEndpoint, eqslTimeout
	eqslImportEndpoint = srv.URL
	if timeout > 0 {
		eqslTimeout = timeout
	}
	t.Cleanup(func() {
		eqslImportEndpoint = oldURL
		eqslTimeout = oldTimeout
	})
}

func createEqslQso(t *testing.T, db *gorm.DB, code, call, date, clock string) model.QsoRecord {
	t.Helper()
	rec := model.QsoRecord{
		RecordCode: code, CallSign: call, Date: date, Time: clock,
		Band: "20m", Freq: "14.074", Mode: "FT8", RstSent: "-10", RstRcvd: "-12",
	}
	if err := db.Create(&rec).Error; err != nil {
		t.Fatalf("建 QSO 失败: %v", err)
	}
	return rec
}

func newEqslHandler(t *testing.T, db *gorm.DB, secret string) *SettingsHandler {
	t.Helper()
	invalidateSettingsCache()
	t.Cleanup(invalidateSettingsCache)
	h := NewSettingsHandler(db)
	h.setSetting(eqslKeyUsername, "BA4SLT")
	h.setSetting(eqslKeyPassword, secret)
	h.setSetting(eqslKeySince, "2024-01-01")
	return h
}

func runEqslUpload(t *testing.T, h *SettingsHandler) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/settings/eqsl/upload", nil)
	h.UploadEqsl(c)
	return rec
}

func parseEqslUploadResult(t *testing.T, rec *httptest.ResponseRecorder) eqslUploadResult {
	t.Helper()
	var parsed struct {
		Data eqslUploadResult `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("解析上传结果失败: %v (%s)", err, rec.Body.String())
	}
	return parsed.Data
}

func TestEqslSettingsHidePassword(t *testing.T) {
	const secret = "eqsl-pass-1"
	db := newTestDB(t)
	invalidateSettingsCache()
	t.Cleanup(invalidateSettingsCache)
	h := NewSettingsHandler(db)
	gin.SetMode(gin.TestMode)

	save := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(save)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/settings/eqsl", strings.NewReader(
		`{"eqsl_username":"BA4SLT","eqsl_password":"`+secret+`","eqsl_since":"2020-01-01"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	h.SaveEqsl(c)
	if save.Code != http.StatusOK {
		t.Fatalf("保存失败 %d %s", save.Code, save.Body.String())
	}

	// 空密码与旧版掩码都不覆盖
	for _, body := range []string{
		`{"eqsl_username":"BA4SLT","eqsl_password":""}`,
		`{"eqsl_username":"BA4SLT","eqsl_password":"***"}`,
	} {
		rec := httptest.NewRecorder()
		c, _ = gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/settings/eqsl", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		h.SaveEqsl(c)
		if rec.Code != http.StatusOK {
			t.Fatalf("保存失败 %d %s", rec.Code, rec.Body.String())
		}
	}
	var stored model.SystemSetting
	if err := db.Where("key = ?", eqslKeyPassword).First(&stored).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Value != secret {
		t.Fatalf("空密码/掩码不应覆盖，实际 %q", stored.Value)
	}

	// 带换行的用户名必须拒绝
	bad := httptest.NewRecorder()
	c, _ = gin.CreateTestContext(bad)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/settings/eqsl", strings.NewReader(
		"{\"eqsl_username\":\"BA4SLT\\nEVIL\"}"))
	c.Request.Header.Set("Content-Type", "application/json")
	h.SaveEqsl(c)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("非法用户名应 400，实际 %d %s", bad.Code, bad.Body.String())
	}

	// 非法日期也要拒绝
	badDate := httptest.NewRecorder()
	c, _ = gin.CreateTestContext(badDate)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/settings/eqsl", strings.NewReader(
		`{"eqsl_since":"2020/01/01"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	h.SaveEqsl(c)
	if badDate.Code != http.StatusBadRequest {
		t.Fatalf("非法日期应 400，实际 %d %s", badDate.Code, badDate.Body.String())
	}

	get := httptest.NewRecorder()
	c, _ = gin.CreateTestContext(get)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/settings/eqsl", nil)
	h.GetEqsl(c)
	if strings.Contains(get.Body.String(), secret) {
		t.Fatalf("读取设置带回了密码: %s", get.Body.String())
	}

	var parsed struct {
		Data struct {
			Username string `json:"eqsl_username"`
			Password string `json:"eqsl_password"`
			Set      bool   `json:"eqsl_password_set"`
			Since    string `json:"eqsl_since"`
		} `json:"data"`
	}
	if err := json.Unmarshal(get.Body.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Data.Username != "BA4SLT" || parsed.Data.Password != "" || !parsed.Data.Set || parsed.Data.Since != "2020-01-01" {
		t.Fatalf("设置回显不对: %+v", parsed.Data)
	}
}

func TestUploadEqslMarksSent(t *testing.T) {
	const secret = "eqsl-pass-2"
	db := newTestDB(t)
	h := newEqslHandler(t, db, secret)
	first := createEqslQso(t, db, "QSO-000001", "JA1ABC", "2026-11-01", "16:05")
	second := createEqslQso(t, db, "QSO-000002", "K1XYZ", "2026-11-03", "01:00")

	var sawUser, sawPass, sawFile bool
	useEqslServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("上传必须用 POST，实际 %s", r.Method)
		}
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			t.Errorf("解析 multipart 失败: %v", err)
			return
		}
		if got := r.FormValue("EQSL_USER"); got != "BA4SLT" {
			t.Errorf("EQSL_USER 不对: %q", got)
		} else {
			sawUser = true
		}
		if got := r.FormValue("EQSL_PSWD"); got != secret {
			t.Errorf("EQSL_PSWD 不对: %q", got)
		} else {
			sawPass = true
		}
		f, _, err := r.FormFile("Filename")
		if err != nil {
			t.Errorf("文件字段必须叫 Filename: %v", err)
			return
		}
		defer f.Close()
		raw, _ := io.ReadAll(f)
		body := string(raw)
		sawFile = true
		if strings.Contains(body, secret) {
			t.Errorf("密码不能写进 ADIF")
		}
		if !strings.Contains(body, "<CALL:6>JA1ABC") || !strings.Contains(body, "<CALL:5>K1XYZ") {
			t.Errorf("ADIF 内容不全:\n%s", body)
		}
		io.WriteString(w, eqslTestMarker+"<html><body>Result: 2 out of 2 records added</body></html>")
	}), 0)

	rec := runEqslUpload(t, h)
	if rec.Code != http.StatusOK {
		t.Fatalf("上传应成功，实际 %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("响应里出现了密码: %s", rec.Body.String())
	}
	if !sawUser || !sawPass {
		t.Fatalf("账号密码必须放在表单字段里（user=%v pass=%v）", sawUser, sawPass)
	}
	if !sawFile {
		t.Fatal("mock 没收到 ADIF 文件")
	}
	got := parseEqslUploadResult(t, rec)
	if got.Candidates != 2 || got.Marked != 2 || got.Uploaded != 2 || got.Invalid != 0 {
		t.Fatalf("上传结果不对: %+v", got)
	}

	today := cstNow().Format("2006-01-02")
	for _, id := range []uint{first.ID, second.ID} {
		var row model.QsoRecord
		if err := db.First(&row, id).Error; err != nil {
			t.Fatal(err)
		}
		if !row.EqslQslSent || row.EqslQslSDate != today {
			t.Fatalf("QSO %d 没有标记已上传: %+v", id, row)
		}
	}

	var setting model.SystemSetting
	if err := db.Where("key = ?", eqslKeyLastUploadAt).First(&setting).Error; err != nil {
		t.Fatalf("应记录上次上传时间: %v", err)
	}
	if setting.Value == "" {
		t.Fatal("eqsl_last_upload_at 不应为空")
	}
}

func TestUploadEqslAcceptsDuplicateWarning(t *testing.T) {
	const secret = "eqsl-pass-3"
	db := newTestDB(t)
	h := newEqslHandler(t, db, secret)
	first := createEqslQso(t, db, "QSO-000101", "JA1ABC", "2026-11-01", "16:05")
	second := createEqslQso(t, db, "QSO-000102", "K1XYZ", "2026-11-03", "01:00")

	useEqslServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseMultipartForm(4 << 20)
		io.WriteString(w, eqslTestMarker+"<html><body>Result: 1 out of 2 records added<br>"+
			"Warning: JA1ABC 20261101 Duplicate QSO</body></html>")
	}), 0)

	rec := runEqslUpload(t, h)
	if rec.Code != http.StatusOK {
		t.Fatalf("重复也算成功，实际 %d %s", rec.Code, rec.Body.String())
	}
	got := parseEqslUploadResult(t, rec)
	if got.Marked != 2 {
		t.Fatalf("重复记录也应回写已上传，实际 %+v", got)
	}
	for _, id := range []uint{first.ID, second.ID} {
		var row model.QsoRecord
		db.First(&row, id)
		if !row.EqslQslSent {
			t.Fatalf("QSO %d 应标记已上传: %+v", id, row)
		}
	}
}

func TestUploadEqslStopsOnBlockingWarning(t *testing.T) {
	const secret = "eqsl-pass-4"
	db := newTestDB(t)
	h := newEqslHandler(t, db, secret)
	first := createEqslQso(t, db, "QSO-000201", "JA1ABC", "2026-11-01", "16:05")
	second := createEqslQso(t, db, "QSO-000202", "K1XYZ", "2026-11-03", "01:00")

	useEqslServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseMultipartForm(4 << 20)
		io.WriteString(w, eqslTestMarker+"<html><body>Result: 1 out of 2 records added<br>"+
			"Warning: Bad Mode: XXX</body></html>")
	}), 0)

	rec := runEqslUpload(t, h)
	if rec.Code != http.StatusOK {
		t.Fatalf("阻塞警告仍然是 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	got := parseEqslUploadResult(t, rec)
	if got.Marked != 0 {
		t.Fatalf("被拒的记录不能标已上传，实际 %+v", got)
	}
	if len(got.Warnings) == 0 || !strings.Contains(strings.Join(got.Warnings, " "), "Bad Mode") {
		t.Fatalf("警告应带回给前端，实际 %+v", got)
	}
	for _, id := range []uint{first.ID, second.ID} {
		var row model.QsoRecord
		db.First(&row, id)
		if row.EqslQslSent || row.EqslQslSDate != "" {
			t.Fatalf("QSO %d 不该被标记: %+v", id, row)
		}
	}
}

func TestUploadEqslRejectsBadAccountWithoutLeaking(t *testing.T) {
	const secret = "eqsl-pass-5"
	db := newTestDB(t)
	h := newEqslHandler(t, db, secret)
	first := createEqslQso(t, db, "QSO-000301", "JA1ABC", "2026-11-01", "16:05")

	useEqslServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseMultipartForm(4 << 20)
		io.WriteString(w, eqslTestMarker+"<html><body>Error: No match on eQSL_User/eQSL_Pswd</body></html>")
	}), 0)

	rec := runEqslUpload(t, h)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("账号错应 422，实际 %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("错误响应带回了密码: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "用户名或密码不正确") {
		t.Fatalf("应提示账号密码不正确: %s", rec.Body.String())
	}
	var row model.QsoRecord
	db.First(&row, first.ID)
	if row.EqslQslSent {
		t.Fatalf("账号错时不能标记已上传: %+v", row)
	}
}

func TestUploadEqslTimeout(t *testing.T) {
	const secret = "eqsl-pass-6"
	db := newTestDB(t)
	h := newEqslHandler(t, db, secret)
	createEqslQso(t, db, "QSO-000401", "JA1ABC", "2026-11-01", "16:05")

	useEqslServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(400 * time.Millisecond)
		io.WriteString(w, eqslTestMarker+"<html>Result: 1 out of 1 records added</html>")
	}), 150*time.Millisecond)

	rec := runEqslUpload(t, h)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("超时应 422，实际 %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "超时") {
		t.Fatalf("应提示超时: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("超时响应带回了密码: %s", rec.Body.String())
	}
}

func TestUploadEqslHTTPError(t *testing.T) {
	const secret = "eqsl-pass-7"
	db := newTestDB(t)
	h := newEqslHandler(t, db, secret)
	createEqslQso(t, db, "QSO-000501", "JA1ABC", "2026-11-01", "16:05")

	useEqslServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
	}), 0)

	rec := runEqslUpload(t, h)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("非 2xx 应 422，实际 %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "503") {
		t.Fatalf("错误里应带 HTTP 状态码: %s", rec.Body.String())
	}
}

func TestUploadEqslMissingMarker(t *testing.T) {
	const secret = "eqsl-pass-8"
	db := newTestDB(t)
	h := newEqslHandler(t, db, secret)
	createEqslQso(t, db, "QSO-000601", "JA1ABC", "2026-11-01", "16:05")

	useEqslServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "<html><body>maintenance "+secret+"</body></html>")
	}), 0)

	rec := runEqslUpload(t, h)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("缺标记应 422，实际 %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("未知页面带回了密码: %s", rec.Body.String())
	}
}

func TestUploadEqslRequiresAccount(t *testing.T) {
	db := newTestDB(t)
	invalidateSettingsCache()
	t.Cleanup(invalidateSettingsCache)
	h := NewSettingsHandler(db)

	rec := runEqslUpload(t, h)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("未配置账号应 422，实际 %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "请先配置 eQSL 账号密码") {
		t.Fatalf("应提示先配置账号: %s", rec.Body.String())
	}
}

func TestUploadEqslSkipsInvalidRecords(t *testing.T) {
	const secret = "eqsl-pass-9"
	db := newTestDB(t)
	h := newEqslHandler(t, db, secret)
	// 缺 MODE：本地就筛掉，不该出现在发给 eQSL 的 ADIF 里
	if err := db.Create(&model.QsoRecord{
		RecordCode: "QSO-000701", CallSign: "JA1ABC", Date: "2026-11-01",
		Time: "16:05", Band: "20m", Freq: "14.074",
	}).Error; err != nil {
		t.Fatal(err)
	}
	good := createEqslQso(t, db, "QSO-000702", "K1XYZ", "2026-11-03", "01:00")

	calls := 0
	useEqslServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		r.ParseMultipartForm(4 << 20)
		f, _, err := r.FormFile("Filename")
		if err != nil {
			t.Errorf("缺少 Filename: %v", err)
			return
		}
		defer f.Close()
		raw, _ := io.ReadAll(f)
		if strings.Contains(string(raw), "JA1ABC") {
			t.Errorf("无效记录不该上传:\n%s", string(raw))
		}
		io.WriteString(w, eqslTestMarker+"<html>Result: 1 out of 1 records added</html>")
	}), 0)

	rec := runEqslUpload(t, h)
	if rec.Code != http.StatusOK {
		t.Fatalf("应成功，实际 %d %s", rec.Code, rec.Body.String())
	}
	got := parseEqslUploadResult(t, rec)
	if got.Invalid != 1 || got.Marked != 1 || got.Candidates != 2 {
		t.Fatalf("无效记录应被筛掉: %+v", got)
	}
	if calls != 1 {
		t.Fatalf("只该发一次有效批次，实际 %d", calls)
	}
	var row model.QsoRecord
	db.First(&row, good.ID)
	if !row.EqslQslSent {
		t.Fatalf("有效记录应标记已上传: %+v", row)
	}
}
