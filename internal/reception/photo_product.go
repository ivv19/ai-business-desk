package reception

import (
	"regexp"
	"strings"
)

var launchDeadline = regexp.MustCompile("(" + datePattern + "(?:" + periodPattern + ")?)(上架|开售|开播|发售|上线)(?:之)?前")

func productSubject(context string) bool {
	if includes(context, "主图", "产品拍摄", "商品照", "产品照", "商品图", "产品图", "详情页", "拍产品", "拍商品", "电商图", "电商拍摄", "拍美食", "美食摄影", "白底图") {
		return true
	}
	// A material or sales context plus a visual concern can identify a product shoot
	// even if the customer never mentions a catalogue or product page.
	return includes(context, "卖", "上架", "手工", "釉面", "釉色", "产品", "商品", "经销商") &&
		includes(context, "质感", "反光", "烫金", "亮面", "纹理", "白底", "卖点", "拍出")
}

// Product usage is a request from the customer, never evidence of an existing licence.
func productAdvice(text string, history []string) (PhotoAdvice, bool) {
	var p PhotoAdvice
	context := strings.Join(history, "\n") + "\n" + text
	if !productSubject(context) {
		return p, false
	}
	has := func(words ...string) bool { return includes(text, words...) }
	add := func(line string) { p.Lines = append(p.Lines, line) }
	bread := includes(context, "吐司", "面包", "烘焙")
	switch {
	case has("留白", "写字", "写新品名", "放标题", "加字", "留块地方") && has("摆", "位置", "构图", "光影", "水珠"):
		add("把主体放在左下，右上留一块干净的浅色背景写字。光从左后方斜照，水珠集中在主体旁边，别铺到文字区。")
	case has("深色", "深绿", "墨绿", "黑色", "暗色") && has("瓶", "玻璃", "闷", "暗"):
		add("深色瓶子可以放在浅灰背景前，从侧后方透一束光，让瓶沿亮起来。正面用白卡反一点光给标签，背景留几道斑驳的影子。")
	case bread && has("拉丝", "手撕", "松软", "柔软", "很软"):
		add("可以从侧后方打光，慢慢撕开面包，抓拍拉丝的瞬间。纤维一根根透着光，隔着屏幕也能看出松软的感觉。")
	case bread && has("纹路", "层次", "切面", "组织", "撕面"):
		add("那就让撕开的纹路占满画面，背景留干净。缩到手机商品列表那么小，再看层次还清不清楚。")
	case has("烫金", "金字", "小字") && has("反光", "全白", "过曝", "看不清"):
		surface := "表面"
		if has("釉面", "釉色") {
			surface = "釉面"
		}
		add("把柔光挪到侧上方，慢慢转动产品，让" + surface + "的反光移到字旁边。")
		if has("烫金", "金字") {
			add("再用一张黑卡挡住烫金字上那块白光，放大看笔画还清不清楚。")
		}
	case has("釉色", "釉面"):
		add("可以从侧面打柔光，让釉面留一条明暗渐变，再靠近拍手工纹理。旁边放张灰卡校准颜色，釉色会更接近实物。")
	case has("反光", "高光", "亮面", "玻璃", "金属"):
		add("亮面容易把周围的东西都映进去。可以用大块柔光从侧面照，留一道细亮边勾出轮廓，再挪机位避开反光。")
	case has("主图", "详情页", "卖点", "质感", "怎么拍", "咋拍"):
		p.General = true
		add("主图建议先给商品一个干净的近景，缩到手机列表大小看一眼，最想突出的细节还能看清才行。")
	}
	if has("别露脸", "不露脸", "别拍脸", "不要露脸", "只拍手") {
		add("只拍手和商品，脸留在画外。")
	}

	var uses []string
	if has("小黄车", "商品链接", "上架用", "挂车", "去上架", "用于上架", "自家网店", "自己店铺") {
		uses = append(uses, "自家店铺上架展示")
	}
	if has("联名", "合作方", "第三方", "其他品牌") && !has("不联名", "取消联名", "不再合作") {
		uses = append(uses, "第三方使用")
	}
	for _, clause := range splitClauses(text) {
		if includes(clause, "经销商", "代理商", "分销商") && !includes(clause, "先砍", "取消", "不要", "去掉", "算了", "不给") {
			uses = append(uses, "交给经销商宣传")
			break
		}
	}
	if has("千川", "投流", "投放", "广告") && !has("不投", "不做广告", "不要投流", "投流取消", "投流先算了") {
		uses = append(uses, "付费投流")
	}
	if has("海报", "印刷", "线下物料", "香氛卡", "宣传卡", "包装盒") && !has("海报先算", "海报算了", "不印", "不要海报", "海报不要", "不做海报", "取消海报") {
		uses = append(uses, "印刷")
	}
	if len(uses) > 0 {
		p.Policy = "commercial-use"
		label := strings.Join(uses, "、")
		if len(uses) > 1 {
			add(label + "这几种用途要分开看。")
		} else {
			add(label + "的使用权得一起核对。")
		}
		p.PolicyFallback = "要不要另收费，得看原报价里的授权范围。"
		if has("联名", "合作方", "第三方") {
			p.PolicyFallback = "你同意之外，还要核对原授权是否允许转给合作方使用、印成实物。"
		}
	}
	if m := budgetAmount.FindStringSubmatch(text); m != nil {
		p.Budget = true
		add("总预算" + m[1] + "元封顶。")
	}
	if has("几张", "多少张", "张数") {
		p.CheckPackage = true
		add("能做几张要看布景和精修要求。")
		if !has("别问", "直接说") {
			p.Question = "是同一套布景换角度，还是每张都要换场景？"
		}
	}
	if m := launchDeadline.FindStringSubmatch(text); m != nil && has("拿到", "给我", "出图", "来得及", "交图", "交片", "要用") {
		p.Delivery = true
		kind := "图"
		if has("白底") {
			kind = "白底图"
		}
		add(deliveryCount.FindString(text) + kind + "要赶在" + m[1] + m[2] + "前交，得先看能留多少时间拍和修。")
		if !has("别问", "直接说") {
			p.Question = "最早哪天能拿到样品？"
		}
	} else {
		p.deliveryRequest(text, history)
	}
	if StopsBooking(text) {
		add("先不订，也不占位。")
		p.Question = ""
	}
	return p, len(p.Lines) > 0
}
