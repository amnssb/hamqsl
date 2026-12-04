package handler

import (
	"fmt"
	"net/url"
	"strings"
)

// emailButton 表格实现的工业风按钮，并在下方保留一条纯文本链接兜底。
// href 只允许 http(s) 或站内绝对路径；javascript:/data: 等协议不会生成可点击链接。
func emailButton(label, href string) string {
	href = strings.TrimSpace(href)
	if href == "" {
		return ""
	}
	labelHTML := htmlEscape(label)
	safeHref, ok := mailSafeHref(href)
	inner := `<span style="display:inline-block;font-family:` + mailFont + `;font-size:13px;font-weight:bold;line-height:1.2;letter-spacing:.08em;text-transform:uppercase;color:` + mailAccentInk + `;">` + labelHTML + `</span>`
	fallback := `<div style="margin:8px 0 0;font-family:` + mailFont + `;font-size:11px;line-height:1.7;color:` + mailFallbackInk + `;word-break:break-all;">如按钮无法点击，请复制链接：` + htmlEscape(href) + `</div>`
	if ok {
		escapedHref := htmlEscape(safeHref)
		inner = `<a href="` + escapedHref + `" style="display:inline-block;font-family:` + mailFont + `;font-size:13px;font-weight:bold;line-height:1.2;letter-spacing:.08em;text-transform:uppercase;color:` + mailAccentInk + `;text-decoration:none;">` + labelHTML + `</a>`
		fallback = `<div style="margin:8px 0 0;font-family:` + mailFont + `;font-size:11px;line-height:1.7;color:` + mailFallbackInk + `;word-break:break-all;">如按钮无法点击，请复制链接：<a href="` + escapedHref + `" style="color:` + mailFallbackInk + `;text-decoration:underline;">` + escapedHref + `</a></div>`
	}
	return `<table role="presentation" cellpadding="0" cellspacing="0" border="0" align="center" style="margin:22px auto;border-collapse:separate;"><tr><td bgcolor="` + mailAccent + `" style="background:` + mailAccent + `;border-radius:2px;padding:12px 28px;font-family:` + mailFont + `;font-size:13px;font-weight:bold;line-height:1.2;letter-spacing:.08em;text-transform:uppercase;color:` + mailAccentInk + `;">` + inner + `</td></tr></table>` + fallback
}

// mailSafeHref 只放行 http(s) 和站内绝对路径，避免把用户输入拼成危险协议链接。
func mailSafeHref(raw string) (string, bool) {
	href := strings.TrimSpace(raw)
	if href == "" || strings.ContainsAny(href, "\r\n\t\\") {
		return "", false
	}
	lower := strings.ToLower(href)
	for _, bad := range []string{"javascript:", "vbscript:", "data:", "file:", "about:"} {
		if strings.HasPrefix(lower, bad) {
			return "", false
		}
	}
	if strings.HasPrefix(href, "/") && !strings.HasPrefix(href, "//") {
		return href, true
	}
	u, err := url.Parse(href)
	if err != nil || u.Host == "" || u.User != nil {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	return href, true
}

// emailCallout 状态提示块：左侧 3px 状态色 + 8% 同色底。
// innerHTML 由调用方拼好并完成转义。
func emailCallout(kind, innerHTML string) string {
	border := mailInfo
	bg := mailInfoBg
	switch kind {
	case "success":
		border, bg = mailSuccess, mailSuccessBg
	case "danger":
		border, bg = mailDanger, mailDangerBg
	case "warning":
		border, bg = mailWarning, mailWarningBg
	case "accent":
		border, bg = mailAccent, mailAccentBg
	}
	return `<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" bgcolor="` + bg + `" style="width:100%;margin:16px 0;background:` + bg + `;border-collapse:collapse;"><tr><td style="background:` + bg + `;border-left:3px solid ` + border + `;padding:12px 16px;font-family:` + mailFont + `;font-size:13px;line-height:1.8;color:` + mailInk + `;word-break:break-word;">` + innerHTML + `</td></tr></table>`
}

// emailAddressBlock 回寄地址块：保留换行，方便直接抄写。
func emailAddressBlock(text string) string {
	return `<div style="margin:14px 0;padding:14px 16px;background:` + mailAddressBg + `;border:1px dashed ` + mailAddressLine + `;border-radius:2px;font-family:` + mailFont + `;font-size:14px;line-height:1.8;color:` + mailInk + `;white-space:pre-wrap;word-break:break-word;">` + htmlEscape(text) + `</div>`
}

// emailSteps 01/02/03 步骤条：黄底墨字编号 + 文本。
func emailSteps(steps []string) string {
	if len(steps) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="width:100%;margin:14px 0;border-collapse:collapse;">`)
	for i, step := range steps {
		b.WriteString(`<tr><td width="28" valign="top" style="padding:0 0 10px;"><table role="presentation" cellpadding="0" cellspacing="0" border="0" style="border-collapse:collapse;"><tr><td width="24" height="24" align="center" bgcolor="` + mailAccent + `" style="width:24px;height:24px;background:` + mailAccent + `;font-family:` + mailMono + `;font-size:11px;font-weight:bold;line-height:24px;color:` + mailAccentInk + `;text-align:center;">` + fmt.Sprintf("%02d", i+1) + `</td></tr></table></td><td valign="top" style="padding:0 0 10px 10px;font-family:` + mailFont + `;font-size:13px;line-height:1.8;color:` + mailInk + `;">` + htmlEscape(step) + `</td></tr>`)
	}
	b.WriteString(`</table>`)
	return b.String()
}

// emailMetaRow 等宽小字信息条：左侧编号、右侧日期/状态。
func emailMetaRow(code, date string) string {
	return `<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" bgcolor="` + mailFooterBg + `" style="width:100%;margin:14px 0;background:` + mailFooterBg + `;border-collapse:collapse;"><tr><td style="padding:8px 12px;font-family:` + mailMono + `;font-size:11px;line-height:1.6;letter-spacing:.06em;color:` + mailMuted + `;word-break:break-all;">` + htmlEscape(code) + `</td><td align="right" style="padding:8px 12px;font-family:` + mailMono + `;font-size:11px;line-height:1.6;color:` + mailMuted + `;white-space:nowrap;">` + htmlEscape(date) + `</td></tr></table>`
}
