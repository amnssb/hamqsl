package handler

import (
	"strings"
	"testing"
	"time"

	"qsl-management/internal/model"
)

// eQSL 的实时上传接口对字段要求很硬：缺一个必填字段整条被丢，
// 还可能把同批的其他记录一起判失败。这些用例把"什么该写、什么该筛掉"钉死。

func eqslTestRecord(id uint) model.QsoRecord {
	return model.QsoRecord{
		ID:       id,
		CallSign: "JA1ABC",
		Date:     "2026-11-01",
		Time:     "16:05",
		Band:     "20m",
		Freq:     "14.074000",
		Mode:     "ft8",
		RstSent:  "-10",
		RstRcvd:  "-12",
		Remarks:  "TNX QSO",
	}
}

func TestBuildEQSLADIFHeader(t *testing.T) {
	data, ids, invalid := buildEQSLADIF([]model.QsoRecord{eqslTestRecord(1)},
		time.Date(2026, 12, 1, 10, 0, 0, 0, cstZone))
	out := string(data)

	for _, want := range []string{
		"<ADIF_VER:5>3.1.6",
		"<PROGRAMID:6>hamqsl",
		"<CREATED_TIMESTAMP:15>20261201 100000",
		"<EOH>",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("缺少头部字段 %q，实际:\n%s", want, out)
		}
	}
	if ids == nil || len(ids) != 1 || ids[0] != 1 {
		t.Fatalf("有效 ID 应只有 1 号，实际 %v", ids)
	}
	if invalid != 0 {
		t.Fatalf("不该有无效记录，实际 %d", invalid)
	}
	if got := strings.Count(out, "<EOR>"); got != 1 {
		t.Fatalf("EOR 数量应为 1，实际 %d", got)
	}
	// 长度前缀是字符数：CALL 6 个字符、MODE 3 个字符
	if !strings.Contains(out, "<CALL:6>JA1ABC") {
		t.Fatalf("CALL 长度前缀不对:\n%s", out)
	}
	if !strings.Contains(out, "<MODE:3>FT8") {
		t.Fatalf("MODE 应转大写且前缀为 3:\n%s", out)
	}
}

func TestBuildEQSLADIFFieldsAndRecordCount(t *testing.T) {
	first := eqslTestRecord(11)
	second := model.QsoRecord{
		ID:       12,
		CallSign: "k1xyz",
		Date:     "2026-11-03",
		Time:     "01:00",
		Band:     "40M",
		Freq:     "7.000",
		Mode:     "cw",
		RstSent:  "599",
		RstRcvd:  "579",
	}
	data, ids, invalid := buildEQSLADIF([]model.QsoRecord{first, second},
		time.Date(2026, 12, 1, 10, 0, 0, 0, cstZone))
	out := string(data)

	if invalid != 0 || len(ids) != 2 || ids[0] != 11 || ids[1] != 12 {
		t.Fatalf("两条都应有效，实际 invalid=%d ids=%v", invalid, ids)
	}
	if got := strings.Count(out, "<EOR>"); got != 2 {
		t.Fatalf("两条记录应有 2 个 EOR，实际 %d", got)
	}
	for _, want := range []string{
		"<CALL:6>JA1ABC",
		"<QSO_DATE:8>20261101",
		"<TIME_ON:4>1605",
		"<BAND:3>20m",
		"<FREQ:6>14.074",
		"<RST_SENT:3>-10",
		"<RST_RCVD:3>-12",
		"<QSLMSG:7>TNX QSO",
		"<CALL:5>K1XYZ",
		"<QSO_DATE:8>20261103",
		"<TIME_ON:4>0100",
		"<BAND:3>40m",
		"<FREQ:3>7.0",
		"<MODE:2>CW",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("缺少字段 %q，实际:\n%s", want, out)
		}
	}
}

func TestBuildEQSLADIFSkipsInvalidRecords(t *testing.T) {
	noMode := eqslTestRecord(21)
	noMode.Mode = ""
	noBandFreq := eqslTestRecord(22)
	noBandFreq.Band = ""
	noBandFreq.Freq = ""
	longCall := eqslTestRecord(23)
	longCall.CallSign = "12345678901234" // 14 字符，超过 eQSL 的 13
	ok := eqslTestRecord(24)

	data, ids, invalid := buildEQSLADIF([]model.QsoRecord{noMode, noBandFreq, longCall, ok},
		time.Date(2026, 12, 1, 10, 0, 0, 0, cstZone))
	out := string(data)

	if invalid != 3 {
		t.Fatalf("应筛掉 3 条，实际 %d", invalid)
	}
	if len(ids) != 1 || ids[0] != 24 {
		t.Fatalf("只应剩 24 号，实际 %v", ids)
	}
	if got := strings.Count(out, "<EOR>"); got != 1 {
		t.Fatalf("无效记录不能写进 ADIF，EOR 应为 1，实际 %d", got)
	}
	if strings.Contains(out, "12345678901234") {
		t.Fatalf("超长呼号不应出现在 ADIF 里:\n%s", out)
	}
}

func TestBuildEQSLADIFDropsNonASCIIMessage(t *testing.T) {
	rec := eqslTestRecord(31)
	rec.Remarks = "谢谢通联，73！"
	data, _, _ := buildEQSLADIF([]model.QsoRecord{rec},
		time.Date(2026, 12, 1, 10, 0, 0, 0, cstZone))
	if strings.Contains(string(data), "QSLMSG") {
		t.Fatalf("非 ASCII 备注不能写 QSLMSG:\n%s", string(data))
	}
	// 换行折成空格后仍然是 ASCII，要保留
	rec.Remarks = "TNX\nfor the QSO"
	data, _, _ = buildEQSLADIF([]model.QsoRecord{rec},
		time.Date(2026, 12, 1, 10, 0, 0, 0, cstZone))
	if !strings.Contains(string(data), "<QSLMSG:15>TNX for the QSO") {
		t.Fatalf("ASCII 备注应折成单行写入:\n%s", string(data))
	}
}

func TestBuildEQSLADIFTruncatesRST(t *testing.T) {
	rec := eqslTestRecord(41)
	rec.RstSent = "5999999999"
	rec.RstRcvd = "579579579"
	data, _, _ := buildEQSLADIF([]model.QsoRecord{rec},
		time.Date(2026, 12, 1, 10, 0, 0, 0, cstZone))
	out := string(data)
	if !strings.Contains(out, "<RST_SENT:8>59999999") {
		t.Fatalf("RST_SENT 应截到 8 字符:\n%s", out)
	}
	if !strings.Contains(out, "<RST_RCVD:8>57957957") {
		t.Fatalf("RST_RCVD 应截到 8 字符:\n%s", out)
	}
}
