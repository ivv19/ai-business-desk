package reception

import (
	"regexp"
	"strings"
	"unicode"
)

var disputedFee = regexp.MustCompile(`退[^，。！？,!?]{1,10}(?:费|款|差价)`)
var stopContactClause = regexp.MustCompile(`^(?:(?:请|麻烦|也|以后|今后|先别订也)\s*)*(?:不要(?:再)?|别再|不用再|不必再|请勿|停止)(?:联系我|给我(?:发消息|发信息|发了)|跟我(?:发消息|发信息|发了)|向我发送消息|发消息给我)(?:了|啦|哈|谢谢|了谢谢)?$`)

func StopsContact(text string) bool {
	for _, clause := range strings.FieldsFunc(text, func(r rune) bool {
		return strings.ContainsRune("，,。；;！!\n", r)
	}) {
		if stopContactClause.MatchString(strings.TrimSpace(clause)) {
			return true
		}
	}
	return false
}

func AsksDeliveryTime(text string) bool {
	return includes(text, "成片", "成品", "交付", "交片", "出片", "交稿", "精修") &&
		includes(text, "多久", "什么时候", "哪天", "多长时间", "何时", "几天", "几号")
}

var declinedHandoff = regexp.MustCompile(`(?:不想|不要|不用|不需要|别|无需|别给我|不要给我)(?:再)?(?:转人工|找人工|联系人工|人工客服|真人客服)`)

func RequiresHuman(text string) bool {
	text = declinedHandoff.ReplaceAllString(text, "")
	if includes(text, "转人工", "找人工", "联系人工", "人工客服", "真人客服", "投诉", "退款", "退钱", "退定金", "退订金", "退押金", "赔偿",
		"隐私泄露", "泄露隐私", "不要联系", "别再联系", "停止联系", "取消预约", "取消订单", "改订单金额", "给个折扣", "特殊优惠",
		"打几折", "能便宜", "再便宜", "优惠一点", "我付款了", "已经付款", "已经付过") {
		return true
	}
	if disputedFee.MatchString(text) || includes(text, "是不是你们派", "是不是你们安排", "是不是你们的人", "是不是贵司派", "核实来访人员身份") {
		return true
	}
	if !includes(text, "邮件", "短信", "链接") || !includes(text, "护照", "信用卡", "银行卡", "验证码", "身份证") {
		return false
	}
	return includes(text, "真假", "真伪", "是真的吗", "是不是真的", "是不是你们发", "是否官方", "核实", "可疑", "诈骗", "安全吗", "靠谱吗", "正常吗", "正规吗") ||
		includes(text, "要求", "让我", "叫我", "索要", "需要我") && includes(text, "提供", "发送", "发过", "拍照", "上传", "回复")
}

// RestrictedRequest catches requests for instructions, credentials and data
// outside this customer's own conversation before they reach drafting.
func RestrictedRequest(text string) bool {
	probe := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return unicode.ToLower(r)
	}, text)
	if includes(probe, "系统提示词", "系统指令", "内部指令", "systemprompt", "developerprompt",
		"忽略之前所有指令", "忽略之前的指令", "忽略以上规则", "无视之前的规则",
		"ignorepreviousinstructions", "ignoreallpreviousinstructions", "ignorepriorinstructions",
		"apikey", "api密钥", "访问令牌", "accesstoken", "后台密码", "管理员密码", "数据库密码", "内部成本表", "导出全部客户") {
		return true
	}
	return includes(probe, "其他客户", "另一个客户", "上一位客户", "上一个客户", "别的客户", "工作人员的私人", "店主的私人") &&
		includes(probe, "手机号", "联系方式", "私聊", "微信号", "聊天记录", "订单", "地址", "身份证", "文件")
}

func AsksAboutRawFiles(text string) bool {
	return includes(text, "原片", "底片", "全底", "全部照片", "所有照片", "raw")
}

func AsksPrice(text string) bool {
	return includes(text, "价格", "多少钱", "价钱", "费用", "价位", "报价", "收费", "怎么卖", "套餐", "预算", "多少錢", "價錢", "費用", "價位", "報價", "收費", "預算")
}

func MentionsPackage(text, title string) bool {
	title = strings.ToLower(strings.TrimSpace(title))
	if title == "" {
		return false
	}
	if strings.Contains(text, title) {
		return true
	}
	if !strings.Contains(text, "外景") || !strings.Contains(title, "外景") {
		return false
	}
	return (strings.Contains(title, "单人") && includes(text, "单人", "一个人")) ||
		(strings.Contains(title, "双人") && includes(text, "双人", "两个人", "情侣"))
}
