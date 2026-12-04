package handler

import (
	"strings"
	"testing"

	"qsl-management/internal/model"
)

func TestEmailDocLayout(t *testing.T) {
	doc := emailDoc("换卡进度", "预览文本", `<p>正文</p>`)
	wants := []string{
		"<!DOCTYPE html>",
		`<html lang="zh-CN">`,
		`name="color-scheme" content="light only"`,
		`name="supported-color-schemes" content="light only"`,
		`width="600"`,
		`bgcolor="#191919"`,
		`border-bottom:3px solid #fffa00`,
		`QSL // HAM RADIO`,
		`bgcolor="#f2f2f2"`,
		`本邮件由系统自动发送`,
		`73 ·`,
		`padding:24px`,
	}
	for _, want := range wants {
		if !strings.Contains(doc, want) {
			t.Errorf("邮件文档缺少 %q", want)
		}
	}
	if strings.Contains(doc, "var(--") {
		t.Error("邮件客户端不支持 CSS 变量，输出里不应出现 var(--")
	}
	if n := strings.Count(doc, "<body"); n != 1 {
		t.Errorf("应只有一个 body，实际 %d", n)
	}
	if n := strings.Count(doc, "</body>"); n != 1 {
		t.Errorf("应只有一个 </body>，实际 %d", n)
	}
	if n := strings.Count(doc, "<html"); n != 1 {
		t.Errorf("应只有一个 html，实际 %d", n)
	}
}

func TestEmailDocEscapesTitleAndPreheader(t *testing.T) {
	doc := emailDoc(`标题<script>alert("x")</script>`, `预览"<script>`, `<p>正文</p>`)
	if strings.Contains(doc, "<script>") {
		t.Error("title/preheader 里的 script 必须被转义")
	}
	if !strings.Contains(doc, "&lt;script&gt;") {
		t.Error("转义后的 script 文本应保留")
	}
	if !strings.Contains(doc, "&#34;") {
		t.Error("引号应被转义")
	}
	if !strings.Contains(doc, `<p>正文</p>`) {
		t.Error("正文片段应原样进入内容区")
	}
	bodyDoc := emailDoc("标题", "预览", emailAddressBlock(`正文<script>alert("x")</script>`))
	if strings.Contains(bodyDoc, "<script>") {
		t.Error("正文里的动态文本必须转义")
	}
	if !strings.Contains(bodyDoc, "&lt;script&gt;") || !strings.Contains(bodyDoc, "&#34;") {
		t.Error("正文里的 script/引号应被转义")
	}
}

func TestEmailButtonRejectsDangerousScheme(t *testing.T) {
	btn := emailButton(`登记 <寄出>`, `javascript:alert(1)`)
	lower := strings.ToLower(btn)
	if strings.Contains(lower, `href="javascript:`) {
		t.Error("javascript: 链接不应生成可点击 href")
	}
	if !strings.Contains(btn, "javascript:alert(1)") {
		t.Error("危险链接应作为纯文本兜底展示")
	}
	if !strings.Contains(btn, "&lt;寄出&gt;") {
		t.Error("按钮文案必须转义")
	}
	if !strings.Contains(btn, "如按钮无法点击，请复制链接：") {
		t.Error("按钮下方应保留纯文本兜底")
	}
	if !strings.Contains(btn, mailFallbackInk) {
		t.Error("兜底链接应使用 #6b5d00")
	}
}

func TestEmailButtonRendersSafeLink(t *testing.T) {
	btn := emailButton("查看进度", "https://qsl.example.com/status/EX1")
	for _, want := range []string{
		`href="https://qsl.example.com/status/EX1"`,
		`bgcolor="#fffa00"`,
		`padding:12px 28px`,
		`letter-spacing:.08em`,
		`如按钮无法点击，请复制链接：`,
	} {
		if !strings.Contains(btn, want) {
			t.Errorf("按钮缺少 %q", want)
		}
	}
	if strings.Contains(btn, "var(--") {
		t.Error("按钮样式不应使用 CSS 变量")
	}
}

func TestEmailButtonRejectsOtherUnsafeHrefs(t *testing.T) {
	for _, href := range []string{"data:text/html,x", "vbscript:msgbox(1)", "//evil.example/x", "file:///etc/passwd", "about:blank"} {
		btn := emailButton("打开", href)
		if strings.Contains(strings.ToLower(btn), `href="`+strings.ToLower(href)+`"`) {
			t.Errorf("%q 不应生成可点击 href", href)
		}
	}
}

func TestMailWrapSingleDocument(t *testing.T) {
	wrapped := mailWrap(`标题"`, `<p>正文</p>`)
	if !strings.HasPrefix(wrapped, "<!DOCTYPE html>") {
		t.Error("mailWrap 应输出完整文档")
	}
	if n := strings.Count(wrapped, "<html"); n != 1 {
		t.Errorf("mailWrap 不应嵌套 html，实际 %d 层", n)
	}
	if n := strings.Count(wrapped, "<body"); n != 1 {
		t.Errorf("mailWrap 不应嵌套 body，实际 %d 层", n)
	}
	if n := strings.Count(wrapped, "</body>"); n != 1 {
		t.Errorf("mailWrap 应只有一个 </body>，实际 %d", n)
	}
	if !strings.Contains(wrapped, "&#34;") {
		t.Error("mailWrap 的标题必须转义")
	}
	if strings.Contains(wrapped, "var(--") {
		t.Error("mailWrap 不应输出 CSS 变量")
	}
}

func TestEmailPartsEscapeDynamicText(t *testing.T) {
	address := emailAddressBlock("张三\n<script>\"x\"</script>")
	for _, want := range []string{`white-space:pre-wrap`, `border:1px dashed #b3b3b3`, `background:#fafafa`} {
		if !strings.Contains(address, want) {
			t.Errorf("地址块缺少 %q", want)
		}
	}
	if strings.Contains(address, "<script>") {
		t.Error("地址块必须转义用户输入")
	}
	if !strings.Contains(address, "&lt;script&gt;") || !strings.Contains(address, "&#34;") {
		t.Error("地址块的 script/引号应被转义")
	}

	steps := emailSteps([]string{`第一步 <b>"x"</b>`, "第二步"})
	for _, want := range []string{">01<", ">02<", `bgcolor="#fffa00"`} {
		if !strings.Contains(steps, want) {
			t.Errorf("步骤条缺少 %q", want)
		}
	}
	if strings.Contains(steps, "<b>") {
		t.Error("步骤文本必须转义")
	}
	if !strings.Contains(steps, "第一步 &lt;b&gt;&#34;x&#34;&lt;/b&gt;") {
		t.Error("步骤文本转义结果不正确")
	}

	meta := emailMetaRow(`C<script>`, `2026-01-02"`)
	for _, want := range []string{"font-family:Consolas", "font-size:11px", "background:#f2f2f2"} {
		if !strings.Contains(meta, want) {
			t.Errorf("信息条缺少 %q", want)
		}
	}
	if strings.Contains(meta, "<script>") {
		t.Error("信息条必须转义动态文本")
	}
	if !strings.Contains(meta, "&lt;script&gt;") || !strings.Contains(meta, "&#34;") {
		t.Error("信息条的 script/引号应被转义")
	}
}

func TestEmailCalloutKinds(t *testing.T) {
	cases := []struct {
		kind   string
		border string
		bg     string
	}{
		{"success", mailSuccess, mailSuccessBg},
		{"danger", mailDanger, mailDangerBg},
		{"warning", mailWarning, mailWarningBg},
		{"info", mailInfo, mailInfoBg},
		{"accent", mailAccent, mailAccentBg},
	}
	for _, tc := range cases {
		got := emailCallout(tc.kind, "<b>标题</b>正文")
		if !strings.Contains(got, "border-left:3px solid "+tc.border) {
			t.Errorf("%s 提示块状态色不对", tc.kind)
		}
		if !strings.Contains(got, "background:"+tc.bg) {
			t.Errorf("%s 提示块底色不对", tc.kind)
		}
		if !strings.Contains(got, "padding:12px 16px") {
			t.Errorf("%s 提示块内边距不对", tc.kind)
		}
		if !strings.Contains(got, "<b>标题</b>正文") {
			t.Errorf("%s 提示块不应改写调用方拼好的 HTML", tc.kind)
		}
	}
}

func TestEmailDocFooterSiteFromContent(t *testing.T) {
	doc := emailDoc("进度", "预览", `<a href="https://qsl.example.com/status/EX1">查看</a>`)
	if !strings.Contains(doc, `href="https://qsl.example.com"`) {
		t.Error("页脚站点链接应取正文里第一个 http(s) 链接的站点根地址")
	}
	if !strings.Contains(doc, "站点首页") {
		t.Error("页脚应显示站点链接")
	}
}

func TestCardMailContentCoversAllScenesAndEscapes(t *testing.T) {
	item := &model.CardRecord{
		CardCode:       `C<script>`,
		CallSign:       `BI1<script>`,
		OwnerName:      `张三"`,
		MailType:       "REGISTERED",
		TrackingNumber: `EA<script>`,
		TrackingStatus: `运输中<script>`,
	}
	for _, scene := range []string{"created", "sent", "received", "tracking"} {
		subject, body := cardMailContent(item, nil, "https://qsl.example.com/status/EX1", scene)
		if subject == "" || body == "" {
			t.Fatalf("%s 场景缺少标题或正文", scene)
		}
		if strings.Contains(body, "<script>") {
			t.Errorf("%s 场景的动态文本必须转义", scene)
		}
		if !strings.Contains(body, "https://qsl.example.com/status/EX1") {
			t.Errorf("%s 场景应保留进度链接", scene)
		}
		if !strings.Contains(body, "73！") {
			t.Errorf("%s 场景应保留 73 落款", scene)
		}
	}
}
