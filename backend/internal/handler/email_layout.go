package handler

import (
	"html"
	"net/url"
	"strings"
)

// 终末地工业风邮件配色。邮件客户端不支持 CSS 变量，全部以常量内联。
const (
	mailInk       = "#191919"
	mailPaper     = "#ffffff"
	mailLine      = "#e0e0e0"
	mailAccent    = "#fffa00"
	mailAccentInk = "#191919"
	mailSuccess   = "#007f43"
	mailDanger    = "#de0909"
	mailWarning   = "#b74e00"
	mailInfo      = "#25759f"

	mailPage        = "#f2f2f2"
	mailFooterBg    = "#f2f2f2"
	mailMuted       = "#626262"
	mailSubtle      = "#8a8a8a"
	mailAddressBg   = "#fafafa"
	mailAddressLine = "#b3b3b3"
	mailFallbackInk = "#6b5d00"
	mailSuccessBg   = "#eaf4ee"
	mailDangerBg    = "#fcecec"
	mailWarningBg   = "#fbf1e8"
	mailInfoBg      = "#eaf2f6"
	mailAccentBg    = "#fffde0"

	mailFont = "Arial,'PingFang SC','Microsoft YaHei',sans-serif"
	mailMono = "Consolas,Menlo,Monaco,'Courier New',monospace"
)

const (
	mailFooterNote       = "本邮件由系统自动发送"
	mailDefaultPreheader = "QSL 卡片管理系统 · 换卡与寄送进度通知"
)

// emailDoc 统一邮件文档：600px 单列、表格布局、全内联样式。
// content 是已经转义好的 HTML 片段；title 与 preheader 在这里转义。
func emailDoc(title, preheader, content string) string {
	if strings.TrimSpace(preheader) == "" {
		preheader = mailDefaultPreheader
	}
	site := mailFooterSite(content)
	siteLink := `<span style="color:` + mailInk + `;font-weight:bold;">站点首页</span>`
	if site != "" {
		siteLink = `<a href="` + htmlEscape(site) + `" style="color:` + mailInk + `;font-weight:bold;text-decoration:underline;">站点首页</a>`
	}
	return `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="light only">
<meta name="supported-color-schemes" content="light only">
<title>` + htmlEscape(title) + `</title>
</head>
<body style="margin:0;padding:0;background:` + mailPage + `;">
<div style="display:none;font-size:1px;line-height:1px;max-height:0;max-width:0;opacity:0;overflow:hidden;mso-hide:all;color:` + mailPage + `;">` + htmlEscape(preheader) + `</div>
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" bgcolor="` + mailPage + `" style="width:100%;background:` + mailPage + `;border-collapse:collapse;">
<tr>
<td align="center" style="padding:24px 12px;">
<table role="presentation" width="600" cellpadding="0" cellspacing="0" border="0" bgcolor="` + mailPaper + `" style="width:600px;max-width:600px;background:` + mailPaper + `;border:1px solid ` + mailLine + `;border-radius:2px;border-collapse:collapse;">
<tr>
<td bgcolor="` + mailInk + `" style="background:` + mailInk + `;border-bottom:3px solid ` + mailAccent + `;padding:18px 24px;">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="width:100%;border-collapse:collapse;">
<tr>
<td style="font-family:` + mailFont + `;font-size:16px;font-weight:bold;line-height:1.35;letter-spacing:.04em;color:` + mailPaper + `;">` + htmlEscape(title) + `</td>
<td align="right" style="padding-left:12px;font-family:` + mailFont + `;font-size:10px;line-height:1.35;letter-spacing:.18em;color:` + mailSubtle + `;white-space:nowrap;">QSL // HAM RADIO</td>
</tr>
</table>
</td>
</tr>
<tr>
<td style="padding:24px;background:` + mailPaper + `;font-family:` + mailFont + `;font-size:14px;line-height:1.8;color:` + mailInk + `;">` + content + `</td>
</tr>
<tr>
<td bgcolor="` + mailFooterBg + `" style="background:` + mailFooterBg + `;border-top:1px solid ` + mailLine + `;padding:16px 24px;font-family:` + mailFont + `;font-size:11px;line-height:1.8;color:` + mailMuted + `;">
73 · ` + siteLink + `<br><span style="color:` + mailSubtle + `;">` + mailFooterNote + `</span>
</td>
</tr>
</table>
</td>
</tr>
</table>
</body>
</html>`
}

// mailFooterSite 页脚站点链接：优先取正文里第一个 http(s) 链接的站点根地址，
// 其次用 sendMail 读 SMTP 设置时已经加载进快照的 site_url。
// 两者都没有时页脚只显示文字，不凭空编造域名。
func mailFooterSite(content string) string {
	if site := mailSiteFromContent(content); site != "" {
		return site
	}
	settingsCache.mu.RLock()
	defer settingsCache.mu.RUnlock()
	return configuredSiteURL(settingsCache.data["site_url"])
}

func mailSiteFromContent(content string) string {
	rest := content
	for {
		i := strings.Index(rest, `href="`)
		if i < 0 {
			return ""
		}
		rest = rest[i+len(`href="`):]
		j := strings.IndexByte(rest, '"')
		if j < 0 {
			return ""
		}
		raw := html.UnescapeString(rest[:j])
		if u, err := url.Parse(raw); err == nil && u.User == nil && u.Host != "" {
			scheme := strings.ToLower(u.Scheme)
			if scheme == "http" || scheme == "https" {
				return scheme + "://" + u.Host
			}
		}
		rest = rest[j+1:]
	}
}
