package handler

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"qsl-management/internal/model"
)

// eQSL 实时上传接口（ImportADIF.cfm）的必填要求比 LoTW 下载严：
// CALL / QSO_DATE / TIME_ON / MODE 必须有，BAND、FREQ、SAT_MODE 至少给一个。
// 缺字段的记录会被 eQSL 整条丢掉，还可能把同一批里的其他记录一起判失败，
// 所以先在本地筛掉，只把 eQSL 认得下的记录发出去。
const (
	eqslAdifVersion = "3.1.6"
	eqslProgramID   = "hamqsl"
	eqslMaxCallRune = 13  // eQSL 的呼号字段宽度
	eqslMaxRstRune  = 8   // RST_SENT / RST_RCVD 上限
	eqslMaxMsgRune  = 240 // QSLMSG 在 eQSL 卡片上的可用长度
)

// adifTag 拼一个 ADIF 字段。长度前缀按字符数（rune）计算：
// ADIF 规范里 <NAME:LEN> 的 LEN 是字符数，不是字节数。
// 备注里有中文时按 len(string) 写会把长度写大，对方读到下一个 '<' 才停，
// 后面的字段就被切碎了。
func adifTag(name, value string) string {
	if value == "" {
		return ""
	}
	var b strings.Builder
	b.WriteByte('<')
	b.WriteString(name)
	b.WriteByte(':')
	b.WriteString(strconv.Itoa(len([]rune(value))))
	b.WriteByte('>')
	b.WriteString(value)
	return b.String()
}

// truncRunes 按字符截断，避免把一个 UTF-8 字符切成两半。
func truncRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// eqslFreq 把频率收成 eQSL 认的 MHz 写法：去掉小数尾部的 0，
// 但至少保留一位小数（7.000 -> 7.0、14.074000 -> 14.074）。
// 不是纯数字（比如手填的 "144MHz"）就原样返回，交给 eQSL 自己判。
func eqslFreq(raw string) string {
	v := canonicalFreq(raw)
	if v == "" {
		return ""
	}
	if !adifDigits(strings.TrimPrefix(v, "-")) {
		return v
	}
	return v + ".0"
}

// eqslMessage 把备注收成 QSLMSG。eQSL 的卡片留言框只收可打印 ASCII，
// 中文、制表符、控制字符一律不写：写进去会变成乱码，甚至让整条记录被拒。
// 超过 240 字符也不写，宁可少一条留言也不要整条失败。
func eqslMessage(raw string) string {
	msg := strings.Join(strings.Fields(raw), " ")
	if msg == "" {
		return ""
	}
	// strings.Fields 已经把 \t \r \n 折成空格，这里剩下的控制字符才需要拒。
	for _, r := range msg {
		if r < 0x20 || r > 0x7e {
			return ""
		}
	}
	if len([]rune(msg)) > eqslMaxMsgRune {
		return ""
	}
	return msg
}

// buildEQSLADIF 把待上传的 QSO 拼成 eQSL 实时接口用的 ADIF。
//
// 返回 validIDs 只包含真正写进 ADIF 的记录，调用方拿到 eQSL 的
// "x out of y" 之后只回写这几条；invalid 是没有必填字段、被本地筛掉的条数。
// 纯函数：不碰数据库、不发网络请求，便于单测。
func buildEQSLADIF(records []model.QsoRecord, createdAt time.Time) (data []byte, validIDs []uint, invalid int) {
	var b strings.Builder
	b.WriteString(adifTag("ADIF_VER", eqslAdifVersion))
	b.WriteString("\n")
	b.WriteString(adifTag("PROGRAMID", eqslProgramID))
	b.WriteString("\n")
	b.WriteString(adifTag("CREATED_TIMESTAMP", createdAt.Format("20060102 150405")))
	b.WriteString("\n")
	b.WriteString("<EOH>\n")

	for _, r := range records {
		call := strings.ToUpper(strings.TrimSpace(r.CallSign))
		if call == "" || len([]rune(call)) > eqslMaxCallRune {
			invalid++
			continue
		}
		// 本地存的是 YYYY-MM-DD，ADIF 要 YYYYMMDD
		iso, ok := parseADIFDate(r.Date)
		if !ok {
			invalid++
			continue
		}
		// 本地存的是 HH:MM（也可能带秒），ADIF 的 TIME_ON 是 HHMM
		h, m, ok := parseADIFClock(r.Time)
		if !ok {
			invalid++
			continue
		}
		mode := canonicalMode(r.Mode)
		if mode == "" {
			invalid++
			continue
		}
		band := canonicalBand(r.Band)
		freq := eqslFreq(r.Freq)
		if band == "" && freq == "" {
			invalid++
			continue
		}

		b.WriteString(adifTag("CALL", call))
		b.WriteString(adifTag("QSO_DATE", strings.ReplaceAll(iso, "-", "")))
		b.WriteString(adifTag("TIME_ON", fmt.Sprintf("%02d%02d", h, m)))
		if band != "" {
			b.WriteString(adifTag("BAND", band))
		}
		b.WriteString(adifTag("MODE", mode))
		if freq != "" {
			b.WriteString(adifTag("FREQ", freq))
		}
		if rst := strings.TrimSpace(r.RstSent); rst != "" {
			b.WriteString(adifTag("RST_SENT", truncRunes(rst, eqslMaxRstRune)))
		}
		if rst := strings.TrimSpace(r.RstRcvd); rst != "" {
			b.WriteString(adifTag("RST_RCVD", truncRunes(rst, eqslMaxRstRune)))
		}
		if msg := eqslMessage(r.Remarks); msg != "" {
			b.WriteString(adifTag("QSLMSG", msg))
		}
		b.WriteString("<EOR>\n")

		if r.ID != 0 {
			validIDs = append(validIDs, r.ID)
		}
	}
	return []byte(b.String()), validIDs, invalid
}
