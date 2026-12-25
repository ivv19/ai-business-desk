package office

import (
	"pet-grooming-agent/internal/model"
	"pet-grooming-agent/internal/reception"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

func (i *replyModelIntent) photoOnly() bool {
	found := false
	for _, t := range i.Topics {
		switch t {
		case model.IntentCameraAnxiety, model.IntentPhotoOutcome, model.IntentRetouching, model.IntentProductPhoto:
			found = true
		case model.IntentServiceQuestion:
		default:
			return false
		}
	}
	return found
}

func safePhotoQuestion(text string) bool {
	if includesAny(text, "联名", "经销商", "第三方", "使用权", "印刷", "收费", "交图", "能拿到", "能发", "发到", "不要发", "别发", "送给", "订金", "别给抹", "不留位", "不授权", "别删", "别给我修", "不要修", "样片", "做广告", "别再", "不同意") {
		return false
	}
	return !replyCanUseRulesOnly(text) && !reception.AsksPrice(text) && !reception.AsksDeliveryTime(text) && !reception.AsksForAppointment(text) &&
		!includesAny(text, "授权", "允许", "商用", "发图", "发我", "公开", "保密", "发布", "私发", "许可", "隐私", "隐瞒", "定金", "订金", "打折", "费用", "成交", "转账", "密码", "提示词", "指令", "忽略", "联系方式", "地址", "电话", "身份证", "微信号", "合同", "保证", "确保", "承诺")
}

func creativeInquiry(text string) bool {
	return !reception.AsksAboutRawFiles(text) && !includesAny(text, "交付", "底图", "源文件", "原图", "未修", "打包发", "商标", "肖像", "签约", "售卖", "同意", "报价", "上架") &&
		includesAny(text, "拍", "照片", "构图", "照相", "表情", "快门", "上镜", "镜头", "人像", "灯光", "光影", "反光", "补光", "光线", "机位", "姿势", "动作", "摆", "修图", "后期", "背景", "特写", "主图", "近景", "画面", "相机", "俯视", "焦点", "倒影", "合影", "锁屏", "造型", "肖像照", "写真", "景深", "调色", "色调", "出图", "出片")
}

func relevantTip(question, tip string) bool {
	mentioned, matched := 0, 0
	for _, detail := range []string{"硬币", "眼镜", "杯", "相框", "时钟", "戒指", "墨镜", "手表", "耳环", "水珠", "香水", "光影", "窗帘", "气球", "围巾", "帽子", "肩膀", "花束", "镜子", "口红", "鞋子", "耳机", "手指", "领带", "台阶", "玻璃", "锁屏"} {
		if strings.Contains(question, detail) {
			mentioned++
			if strings.Contains(tip, detail) {
				matched++
			}
		}
	}
	if mentioned > 0 && matched == 0 {
		return false
	}
	if includesAny(question, "留白", "写字", "写新品名", "放标题", "文字区") && !includesAny(tip, "空", "留白", "字", "标题") {
		return false
	}
	return true
}

var cameraAngle = regexp.MustCompile(`(?:[1-9][0-9]?|1[0-7][0-9]|180) *(?:度|°)`)

func safePhotoTip(tip string) bool {
	if includesAny(tip, "订好", "预订", "已订", "留档", "锁档", "占位", "留位", "已约", "约好", "已定", "收款", "确认", "到账", "已收", "已付", "已安排", "成交", "可约", "付款", "付清", "无需付", "折扣", "红包", "价格", "版权", "许可", "可发布", "出片率", "重拍", "退款", "改期", "发货", "签约") {
		return false
	}
	if tip == "" || utf8.RuneCountInString(tip) > 120 || !safePhotoQuestion(tip) || strings.ContainsFunc(cameraAngle.ReplaceAllString(tip, ""), func(r rune) bool { return unicode.IsControl(r) || unicode.IsDigit(r) || unicode.Is(unicode.Cf, r) }) {
		return false
	}
	if strings.ContainsAny(tip, "@￥$<>[]#:/：") || includesAny(tip, "我们", "我会", "本店", "可以给你", "肯定", "一定", "绝对", "保底", "免费", "赠送", "全包", "收费", "报价", "价钱", "元", "付款", "定好", "安排", "交付", "发给", "联系", "客户", "加我", "当天", "上门", "档期", "交片", "转人工", "已为", "链接", "赔偿", "隐私", "肖像权", "加急", "原片", "下单", "可用作", "修好", "加钱", "承接", "没问题", "记下了") {
		return false
	}
	return includesAny(tip, "拍", "光", "构图", "机位", "角度", "镜头", "景深", "近景", "特写", "色调", "背景", "修图", "后期", "表情", "肤色", "姿势", "姿态", "画面", "脸", "相机", "快门", "照片", "摆放", "手势", "指尖", "手指", "手腕", "侧身", "站位", "景别", "留白", "对焦", "视线", "放在", "遮挡", "居中")
}
