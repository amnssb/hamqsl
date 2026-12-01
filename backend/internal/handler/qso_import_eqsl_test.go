package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"qsl-management/internal/model"
)

// eQSL InBox 和 LoTW 的差别：时间是 UTC，只有 BAND 没有 FREQ，
// 而且是「对方已经给我确认」的列表——只能升级本地已有记录，不能新建。
// 这些用例把匹配键、UTC 换算和只升不降三条钉死。

func eqslInBox(records ...string) string {
	return "eQSL.cc DownloadInBox\n<ADIF_VER:5>3.1.4<PROGRAMID>eQSL.cc DownloadInBox<EOH>\n" +
		strings.Join(records, "")
}

func TestImportEqslInBoxMatchesByBandAndDoesNotCreate(t *testing.T) {
	db := newTestDB(t)
	db.Create(&model.QsoRecord{
		RecordCode: "QSO-000001", CallSign: "JA1ABC", Date: "2024-01-01", Time: "20:00",
		Freq: "14.074", Band: "20m", Mode: "FT8", SceneType: "QSO",
	})

	raw := eqslInBox(
		"<CALL:6>JA1ABC<QSO_DATE:8>20240101<TIME_ON:4>1200<BAND:3>20M<MODE:3>FT8" +
			"<EQSL_QSL_RCVD:1>Y<EQSL_QSLRDATE:8>20240105<EQSL_AG:1>Y<EOR>")

	got, err := importADIF(db, []byte(raw))
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	// 12:00 UTC = 20:00 UTC+8；只有 BAND，所以要按 呼号+日期+波段+模式 匹配
	if got.Imported != 0 || got.Updated != 1 || got.Skipped != 0 || got.Failed != 0 || got.Unmatched != 0 {
		t.Fatalf("期望更新 1 条、不新建，实际 %+v", got)
	}

	var count int64
	db.Model(&model.QsoRecord{}).Count(&count)
	if count != 1 {
		t.Fatalf("InBox 不能新建 QSO，库里应仍是 1 行，实际 %d", count)
	}
	var row model.QsoRecord
	db.Where("call_sign = ?", "JA1ABC").First(&row)
	if !row.EqslQslRcvd || row.EqslQslDate != "2024-01-05" || !row.EqslAg {
		t.Fatalf("应写入 eQSL 确认/日期/AG，实际 %+v", row)
	}
	if row.LotwQslRcvd {
		t.Fatalf("eQSL 确认不能写成 LoTW 确认: %+v", row)
	}
	if row.RecordCode != "QSO-000001" {
		t.Fatalf("应更新原记录，实际编号 %q", row.RecordCode)
	}
}

func TestImportEqslInBoxDoesNotDowngrade(t *testing.T) {
	db := newTestDB(t)
	db.Create(&model.QsoRecord{
		RecordCode: "QSO-000001", CallSign: "JA1ABC", Date: "2024-01-01", Time: "20:00",
		Freq: "14.074", Band: "20m", Mode: "FT8", SceneType: "QSO",
		EqslQslRcvd: true, EqslQslDate: "2024-01-05", EqslAg: true,
	})

	raw := eqslInBox(
		"<CALL:6>JA1ABC<QSO_DATE:8>20240101<TIME_ON:4>1200<BAND:3>20M<MODE:3>FT8" +
			"<EQSL_QSL_RCVD:1>N<EQSL_AG:1>N<EOR>")

	got, err := importADIF(db, []byte(raw))
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	// 已确认的记录遇到未确认副本：不降级，计 skipped
	if got.Updated != 0 || got.Skipped != 1 || got.Unmatched != 0 {
		t.Fatalf("期望跳过 1 条、不更新，实际 %+v", got)
	}
	var row model.QsoRecord
	db.Where("call_sign = ?", "JA1ABC").First(&row)
	if !row.EqslQslRcvd || row.EqslQslDate != "2024-01-05" || !row.EqslAg {
		t.Fatalf("未确认副本不能把已确认打回去: %+v", row)
	}
}

func TestImportEqslSkipsSWLReports(t *testing.T) {
	db := newTestDB(t)
	db.Create(&model.QsoRecord{
		RecordCode: "QSO-000001", CallSign: "JA1ABC", Date: "2024-01-01", Time: "20:00",
		Freq: "14.074", Band: "20m", Mode: "FT8", SceneType: "QSO",
	})

	raw := eqslInBox(
		"<CALL:6>JA1ABC<QSO_DATE:8>20240101<TIME_ON:4>1200<BAND:3>20M<MODE:3>FT8" +
			"<EQSL_QSL_RCVD:1>Y<EQSL_QSLRDATE:8>20240105<APP_EQSL_SWL:1>Y<EOR>")

	got, err := importADIF(db, []byte(raw))
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	if got.Skipped != 1 || got.Updated != 0 || got.Imported != 0 {
		t.Fatalf("SWL 报告应整条跳过，实际 %+v", got)
	}
	var row model.QsoRecord
	db.Where("call_sign = ?", "JA1ABC").First(&row)
	if row.EqslQslRcvd {
		t.Fatalf("SWL 报告不能确认 QSO: %+v", row)
	}
}

// LoTW 已确认不代表 eQSL 已确认。挑选 eQSL 候选时只能看 eqsl_* 字段，
// 否则 LoTW 确认过的 QSO 永远补不上 eQSL 确认。
func TestImportEqslConfirmsLotwConfirmedQso(t *testing.T) {
	db := newTestDB(t)
	db.Create(&model.QsoRecord{
		RecordCode: "QSO-000001", CallSign: "JA1ABC", Date: "2024-01-01", Time: "20:00",
		Freq: "14.074", Band: "20m", Mode: "FT8", SceneType: "QSO",
		LotwQslRcvd: true, LotwQslDate: "2024-01-02",
	})

	raw := eqslInBox(
		"<CALL:6>JA1ABC<QSO_DATE:8>20240101<TIME_ON:4>1200<BAND:3>20M<MODE:3>FT8" +
			"<EQSL_QSL_RCVD:1>Y<EQSL_QSLRDATE:8>20240105<EOR>")

	got, err := importADIF(db, []byte(raw))
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	if got.Updated != 1 || got.Skipped != 0 {
		t.Fatalf("LoTW 已确认的 QSO 仍应补上 eQSL 确认，实际 %+v", got)
	}
	var row model.QsoRecord
	db.Where("call_sign = ?", "JA1ABC").First(&row)
	if !row.EqslQslRcvd || row.EqslQslDate != "2024-01-05" {
		t.Fatalf("应写入 eQSL 确认，实际 %+v", row)
	}
	if !row.LotwQslRcvd || row.LotwQslDate != "2024-01-02" {
		t.Fatalf("不能改动 LoTW 确认字段: %+v", row)
	}
}

// 已 eQSL 确认且有日期、这次也没有新的 AG 可升，重复导入只能计 skipped。
func TestImportEqslRepeatIsSkipped(t *testing.T) {
	db := newTestDB(t)
	db.Create(&model.QsoRecord{
		RecordCode: "QSO-000001", CallSign: "JA1ABC", Date: "2024-01-01", Time: "20:00",
		Freq: "14.074", Band: "20m", Mode: "FT8", SceneType: "QSO",
		EqslQslRcvd: true, EqslQslDate: "2024-01-05",
	})

	raw := eqslInBox(
		"<CALL:6>JA1ABC<QSO_DATE:8>20240101<TIME_ON:4>1200<BAND:3>20M<MODE:3>FT8" +
			"<EQSL_QSL_RCVD:1>Y<EQSL_QSLRDATE:8>20240105<EOR>")

	got, err := importADIF(db, []byte(raw))
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	if got.Updated != 0 || got.Skipped != 1 {
		t.Fatalf("重复导入应计 skipped=1，实际 %+v", got)
	}
	var row model.QsoRecord
	db.Where("call_sign = ?", "JA1ABC").First(&row)
	if !row.EqslQslRcvd || row.EqslQslDate != "2024-01-05" {
		t.Fatalf("日期不应被改写: %+v", row)
	}
}

// 已确认但有日期时，AG=Y 仍然要能把 eqsl_ag 从 false 升成 true。
func TestImportEqslUpgradesAGOnly(t *testing.T) {
	db := newTestDB(t)
	db.Create(&model.QsoRecord{
		RecordCode: "QSO-000001", CallSign: "JA1ABC", Date: "2024-01-01", Time: "20:00",
		Freq: "14.074", Band: "20m", Mode: "FT8", SceneType: "QSO",
		EqslQslRcvd: true, EqslQslDate: "2024-01-05",
	})

	raw := eqslInBox(
		"<CALL:6>JA1ABC<QSO_DATE:8>20240101<TIME_ON:4>1200<BAND:3>20M<MODE:3>FT8" +
			"<EQSL_QSL_RCVD:1>Y<EQSL_QSLRDATE:8>20240105<EQSL_AG:1>Y<EOR>")

	got, err := importADIF(db, []byte(raw))
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	if got.Updated != 1 || got.Skipped != 0 {
		t.Fatalf("AG 升级应计 updated=1，实际 %+v", got)
	}
	var row model.QsoRecord
	db.Where("call_sign = ?", "JA1ABC").First(&row)
	if !row.EqslAg || !row.EqslQslRcvd || row.EqslQslDate != "2024-01-05" {
		t.Fatalf("只应升级 AG，实际 %+v", row)
	}
}

func TestImportEqslInBoxShiftsUTC8AcrossDate(t *testing.T) {
	db := newTestDB(t)
	// 本地时间 2024-01-02 00:00，对应 UTC 2024-01-01 16:00
	db.Create(&model.QsoRecord{
		RecordCode: "QSO-000001", CallSign: "K1XYZ", Date: "2024-01-02", Time: "00:00",
		Freq: "7.074", Band: "40m", Mode: "FT8", SceneType: "QSO",
	})

	raw := eqslInBox(
		"<CALL:5>K1XYZ<QSO_DATE:8>20240101<TIME_ON:4>1600<BAND:3>40M<MODE:3>FT8" +
			"<EQSL_QSL_RCVD:1>Y<EQSL_QSLRDATE:8>20240103<EOR>")

	got, err := importADIF(db, []byte(raw))
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	if got.Updated != 1 || got.Unmatched != 0 {
		t.Fatalf("UTC 16:00 应换算成次日 00:00 并匹配，实际 %+v", got)
	}
	var row model.QsoRecord
	db.Where("call_sign = ?", "K1XYZ").First(&row)
	if !row.EqslQslRcvd || row.EqslQslDate != "2024-01-03" {
		t.Fatalf("跨日匹配后应写入确认: %+v", row)
	}
}

func TestImportEqslUnmatchedDoesNotCreate(t *testing.T) {
	db := newTestDB(t)
	db.Create(&model.QsoRecord{
		RecordCode: "QSO-000001", CallSign: "JA1ABC", Date: "2024-01-01", Time: "20:00",
		Freq: "14.074", Band: "20m", Mode: "FT8", SceneType: "QSO",
	})

	raw := eqslInBox(
		"<CALL:5>N0NEW<QSO_DATE:8>20240101<TIME_ON:4>1200<BAND:3>15M<MODE:3>FT8" +
			"<EQSL_QSL_RCVD:1>Y<EQSL_QSLRDATE:8>20240105<EOR>")

	got, err := importADIF(db, []byte(raw))
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	if got.Unmatched != 1 || got.Imported != 0 || got.Updated != 0 {
		t.Fatalf("未匹配应计入 unmatched 且不新建，实际 %+v", got)
	}
	var count int64
	db.Model(&model.QsoRecord{}).Count(&count)
	if count != 1 {
		t.Fatalf("未匹配的 InBox 记录不能落库，实际 %d 行", count)
	}
}

func TestImportEqslPrefersNearestTime(t *testing.T) {
	db := newTestDB(t)
	// 同一天同一波段两条 FT8，InBox 的 TIME_ON 更接近第二条
	db.Create(&model.QsoRecord{
		RecordCode: "QSO-000001", CallSign: "JA1ABC", Date: "2024-01-01", Time: "18:00",
		Freq: "14.074", Band: "20m", Mode: "FT8", SceneType: "QSO",
	})
	db.Create(&model.QsoRecord{
		RecordCode: "QSO-000002", CallSign: "JA1ABC", Date: "2024-01-01", Time: "20:50",
		Freq: "14.074", Band: "20m", Mode: "FT8", SceneType: "QSO",
	})

	raw := eqslInBox(
		"<CALL:6>JA1ABC<QSO_DATE:8>20240101<TIME_ON:4>1255<BAND:3>20M<MODE:3>FT8" +
			"<EQSL_QSL_RCVD:1>Y<EQSL_QSLRDATE:8>20240105<EOR>")

	got, err := importADIF(db, []byte(raw))
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	if got.Updated != 1 {
		t.Fatalf("应更新最接近的那一条，实际 %+v", got)
	}
	var near, far model.QsoRecord
	db.Where("record_code = ?", "QSO-000002").First(&near)
	db.Where("record_code = ?", "QSO-000001").First(&far)
	if !near.EqslQslRcvd || near.EqslQslDate != "2024-01-05" {
		t.Fatalf("应确认时间最接近的 QSO-000002: %+v", near)
	}
	if far.EqslQslRcvd {
		t.Fatalf("不能确认另一条: %+v", far)
	}
}

func TestListQsoFiltersEqsl(t *testing.T) {
	db := newTestDB(t)
	db.Create(&model.QsoRecord{RecordCode: "QSO-000001", CallSign: "AAA", Date: "2026-11-01", EqslQslRcvd: true, EqslQslDate: "2026-11-02"})
	db.Create(&model.QsoRecord{RecordCode: "QSO-000002", CallSign: "BBB", Date: "2026-11-03"})

	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/qso-records?eqsl_qsl=yes", nil)
	NewQsoHandler(db).List(c)

	var body struct {
		Data struct {
			Items []model.QsoRecord `json:"items"`
			Total int64             `json:"total"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应失败: %v body=%s", err, rec.Body.String())
	}
	if body.Data.Total != 1 || len(body.Data.Items) != 1 || body.Data.Items[0].CallSign != "AAA" || !body.Data.Items[0].EqslQslRcvd {
		t.Fatalf("eqsl_qsl=yes 应只返回已确认的 AAA，实际 %+v", body.Data.Items)
	}
}
