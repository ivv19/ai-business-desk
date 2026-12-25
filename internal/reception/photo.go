package reception

import (
	"regexp"
	"strings"
)

// PhotoAdvice separates creative suggestions from terms that need a published
// policy. History supplies preferences only, never a quote or permission.
type PhotoAdvice struct {
	General        bool
	Lines          []string
	Question       string
	Policy         string
	PolicyFallback string
	Budget         bool
	Delivery       bool
	CheckPackage   bool
}

var budgetAmount = regexp.MustCompile(`(?:预算|封顶|最多|上限|不超过|控制在|不超|总共)[^0-9零一二三四五六七八九十两，。]{0,6}([0-9零一二三四五六七八九十百千万两]{1,7})(?:块|元)?`)
var shootDay = regexp.MustCompile("(" + datePattern + "(?:" + periodPattern + ")?)" + `(?:才|要|去|来|想)?拍`)
var useDay = regexp.MustCompile("(" + datePattern + "(?:" + periodPattern + ")?(?:" + clockPattern + ")?(?:之前|前)?)" + `(?:就|得|必须|只|想|早|要|能|可|先|可以|需要|急着){0,5}(?:发|拿|交|出图|出片|用|给|挑|选|一张|见到|收到|精修)`)
var deliveryCount = regexp.MustCompile(`[零一二三四五六七八九十两0-9]{1,3}张`)

func (p *PhotoAdvice) deliveryRequest(text string, history []string) {
	current := useDay.FindStringSubmatch(text)
	correcting := includes(text, "那天要用", "那天用", "那天发", "交片时间", "是要用", "那天就要", "那天拿")
	if current == nil && !correcting {
		return
	}
	var previous string
	for i := len(history) - 1; i >= 0; i-- {
		if useDay.MatchString(history[i]) {
			previous = history[i]
			break
		}
	}
	deadline := ""
	if current != nil {
		deadline = current[1]
	}
	// A shorthand reference to the same delivery day keeps the earlier cutoff and quantity.
	sameDay := false
	if last := useDay.FindStringSubmatch(previous); last != nil && (deadline == "" && correcting || deadline == appointmentDate.FindString(last[1])) {
		deadline = last[1]
		sameDay = true
	}
	if deadline == "" {
		return
	}
	count := deliveryCount.FindString(text)
	if count == "" && sameDay {
		count = deliveryCount.FindString(previous)
	}
	format := ""
	if includes(text, "电子版") || sameDay && includes(previous, "电子版") {
		format = "电子版"
	}
	p.Delivery = true
	var line string
	switch {
	case sameDay && StopsBooking(text) && includes(text, "赶不上", "来不及", "做不到", "交不了"):
		line = "先看" + deadline + "能不能交" + count + format + "。"
		if count == "" {
			line = "先看" + deadline + "能不能交图。"
		}
	case correcting:
		line = deadline + "要用" + count + format + "，不是要约那天拍。"
		if !includes(previous, "拍摄", "拍照", "能拍") {
			p.Question = "你最早哪天能拍？"
		}
	case includes(text, "挑", "选片"):
		line = deadline + "先挑" + count + format + "，得看什么时候拍完、什么时候能看片。"
	case includes(text, "预告", "卡片", "生日卡"):
		purpose := "发预告"
		if includes(text, "卡片", "生日卡") {
			purpose = "做卡片"
		}
		line = deadline + "要" + count + format + purpose + "，可以把这部分排在前面修，具体交片时间还没定。"
	default:
		what := "用图"
		if count != "" {
			what = "先要" + count + format
		}
		line = deadline + what + "，能不能赶上还得看修图排期。"
		if s := shootDay.FindStringSubmatch(text); s != nil && s[1] != deadline {
			shoot := s[1]
			if last := AppointmentFrom(previous); last.Date == shoot && last.Time != "" {
				shoot = last.Window()
			}
			line = shoot + "拍，" + deadline + what + "。这两个时间分开算，先不按交图日排拍摄。"
		}
	}
	p.Lines = append(p.Lines, line)
}

func photoTopic(s string) bool {
	if includes(s, "相框", "合照", "锁屏", "手机壁纸", "臂弯", "拍动作", "后期", "给我抹", "洗衣房") {
		return true
	}
	if includes(s, "旅行照", "旅拍", "照片里", "相机", "快门", "抓拍", "镜片反光", "全身照", "风景照", "拍坐着", "照片怎么拍", "特写") {
		return true
	}
	if includes(s, "拍的", "拍个", "合影", "拍两张", "拍一张", "婚纱照", "母女照", "专辑封面", "团购封面", "家福", "新歌封面", "不露脸", "拍照建议", "拍出", "拍我们", "夜景光影", "拍得好", "拍了", "拍一场", "拍自己", "给我拍", "拍人像", "来拍", "拍她", "坐着拍") {
		return true
	}
	return includes(s, "拍照", "拍摄", "写真", "上镜", "出片", "摄影", "拍一组", "拍一套", "拍人", "客片", "样片", "外景", "拍得", "拍成", "重拍", "补拍", "镜头", "精修", "拍完", "半身照", "生日照", "形象照", "拍婚", "跟拍", "证件照", "拍个照", "拍我", "约拍", "妆发", "修图", "肖像", "拍出来", "拍法", "人像", "拍组", "拍点", "拍张", "晒图")
}

const styleQuestion = "你更喜欢这种电影感，还是闪光灯直打的派对感？"

func PhotoConsultation(text string, history []string) PhotoAdvice {
	return photoConsultation(text, history, true)
}

func photoConsultation(text string, history []string, resolveChoice bool) PhotoAdvice {
	if advice, ok := familyAdvice(text, history); ok {
		return advice
	}
	if advice, ok := productAdvice(text, history); ok {
		return advice
	}
	var p PhotoAdvice
	prior := strings.Join(history, "\n")
	if !photoTopic(text) && !photoTopic(prior) && !(includes(text, "照片", "背影", "打码") && includes(text, "发", "公开", "晒", "授权")) {
		return p
	}
	add := func(line string) { p.Lines = append(p.Lines, line) }
	has := func(keys ...string) bool { return includes(text, keys...) }
	context := prior + "\n" + text
	glasses := has("眼镜", "镜片") && has("反光", "白光", "白斑", "光斑", "亮斑", "摘了", "反射", "近视", "能留", "戴着", "不想摘", "隐形")
	birthday := includes(context, "生日", "蛋糕", "蜡烛")
	cover := includes(context, "团购", "封面", "店招", "商场", "投放", "广告", "商用")
	viral := has("上热门", "爆款", "流量", "涨粉", "必火", "多少赞")
	guarantee := has("包出片", "保证", "确保", "保出片", "一定能", "保底", "包好看", "包满意", "包出", "打包票", "稳出", "百分百", "能出片", "出得了片", "绝对好看", "能不能出片") && !AsksDeliveryTime(text)
	wary := has("不上镜", "不太上镜", "不自然", "紧张", "尴尬", "不会摆", "不会凹", "僵", "不会笑", "不敢看", "社恐", "引导", "表情管理", "不会拍", "不会站", "怎么摆", "手放哪")
	wantsProof := has("客片", "整组", "样片", "模特", "案例", "作品集", "看看你们拍") && !has("拿去", "不许", "不准", "不授权", "不同意", "别发", "不想被", "做样片", "当样片")
	privacy := has("不接受", "别发", "别晒", "不发", "不许", "不想", "不可以", "不同意", "不给", "不能发", "拒绝", "不准", "不授权", "不允许", "不要", "不公开", "别用", "禁止", "不拿", "别拿") && has("公开", "晒", "授权", "朋友圈", "小红书", "发出去", "打码", "背影", "展示", "宣传", "样片", "客片", "外传", "发图", "发照片", "发我照片", "发网上")
	retouch := has("拉长", "痣", "修脸", "瘦脸", "修太", "别修", "别p", "磨皮", "保留纹理", "不像我", "不像自己", "液化", "网红脸", "修成", "修得", "修图", "过度美颜")
	reshoot := has("重拍", "全都看不上", "都不喜欢", "都不满意", "拍砸", "一张都没", "一张都不", "不满意怎么", "不满意咋") || has("补拍") && has("免费", "收费", "上次", "漏拍", "没拍到", "加钱")
	family := includes(context, "妈妈", "父母", "爸爸", "母女", "母子", "我妈", "我爸", "家人", "全家福", "家属", "爷爷", "奶奶", "外婆", "姥姥")
	solo := has("我自己拍", "我一个人拍", "只拍我", "改成单人", "就我一个", "只拍自己", "就我自己来")
	seated := has("坐着", "坐下", "坐轮椅", "站不了", "站久", "不方便站", "不能站", "不想站", "站不住")
	music := includes(context, "专辑", "乐队", "歌名", "吉他", "流媒体", "发新歌", "单曲")
	sales := has("商用", "商场", "广告", "投放", "使用权", "买断", "版权", "授权范围", "商业用途") && !has("不投", "先不", "撤掉", "不做广告", "不商用", "取消广告")
	promise := guarantee && !reshoot && !privacy && !sales && !viral && !has("没要保证", "不是要保证", "不用保证", "不要求保证", "不需要保证", "没让你保证")
	wantsPreview := has("先看两张", "现场看", "当场看", "先看一张", "边拍边看", "当场换", "试拍能看", "中途看")
	concern := has("放心", "挑不出", "白花钱", "白花了", "白拍", "能用的都没", "怕翻车", "拍不好怎么办")
	if viral {
		if cover {
			add("上热门保证不了。封面缩到手机列表那么小，还能一眼看清人和店名，比堆满字更有用。")
		} else {
			add("上热门保证不了。可以先把图缩到手机列表大小，看第一眼还能不能认出主角。")
		}
	} else if promise {
		if includes(prior, "保证", "确保", "包出片", "保出片") || has("直接说", "就说", "别绕", "别扯") {
			add("不能保证。可以先看同一组里几张不同角度的照片，再决定值不值得拍。")
			promise = false
		}
	}

	last := ""
	if len(history) > 0 {
		last = history[len(history)-1]
	}
	// Resolve a short answer only against the immediately preceding style choice.
	choice := strings.Trim(text, " ，。？！?!~～")
	wasChoice := resolveChoice && last != "" && includes(choice, "第二个", "后一个", "后者", "第二种", "第一个", "前一个", "前者", "第一种") &&
		!includes(choice, "套餐", "时间", "日期", "报价") && !RequiresHuman(last) && !RestrictedRequest(last) &&
		photoConsultation(last, history[:len(history)-1], false).Question == styleQuestion
	switch {
	case has("路人", "路过", "背景里的人", "入镜的人", "杂物") && has("去掉", "修掉", "删掉", "去除", "抹掉", "消除", "p掉"):
		retouch = false
		if has("别", "不动", "不要", "保留") && has("脸", "五官") {
			add("脸型保持原样。")
		}
		add("背景里的路人能不能修得自然，得看有没有挡住你和身后的细节。")
		p.Policy = "background-cleanup"
		p.PolicyFallback = "这类局部处理是否包含在精修里，还要核对套餐。"
	case seated && !family && has("精神", "姿势", "显高", "姿态", "挺拔"):
		add("坐稳后把背轻轻挺起来，肩膀放松，眼睛看向窗边亮一点的地方。镜头放在视线的高度，拍半身就很精神，不用走动。")
	case glasses:
		add("眼镜可以戴着。把光源往侧上方移一点，转头试两个角度，看镜片上的白光有没有挡住眼睛。")
		retouch = false
	case has("印子", "胎记", "痣", "疤", "雀斑") && has("别抹", "别给抹", "别去", "别动", "别修掉", "不要淡化", "不要去掉", "不要抹", "别淡化"):
		retouch = false
		add("这处标志就原样留着，不抹掉也不淡化。修其他地方之前，可以先把这里圈起来。")
	case has("锁屏", "手机壁纸"):
		add("竖着拍，上面三分之一留给时间，眼睛放在画面中间。手上的东西放在胸前偏上，拍完套进锁屏预览，看看有没有被挡住。")
	case has("连着", "连续", "连贯", "一套动作", "动作") && has("硬币", "零钱", "投币"):
		add("先低头用指尖转一转硬币，再把手伸向投币口，眼神跟着手走。两张从同一侧拍，连起来就像一小段电影。")
	case has("洗衣房", "洗衣店", "洗衣机") && has("写真", "动作", "拍", "姿势"):
		add("把筐放在一边，人靠着洗衣机，侧头看滚筒里的衣服转。再隔着圆玻璃拍一张倒影，复古感会更自然。")
	case has("相框", "玻璃框") && has("反光", "照清楚", "看清"):
		add("让相框靠近两个人的脸，尽量在同一个平面上。框轻轻往下倾，直到玻璃里看不到亮窗，再收一点光圈，人和照片都容易拍清楚。")
	case has("老照片", "旧照", "当年", "以前的合照") && has("呼应", "复刻", "对比", "重现", "还原"):
		add("场地换了也能呼应。找一处线条相似的背景，照着旧照里的站位、手势和视线再拍一次，把两张并排看。")
	case has("爸妈", "父母", "老两口", "他俩", "夫妻") && has("亲密", "很亲", "搂", "靠近", "拌嘴", "结婚"):
		add("不用让他们搂在一起。请一个人帮另一个人理理衣领，再聊聊当年谁先追的谁，拍他们对视笑场的那一下。")
	case has("痘", "痘印", "雀斑", "小斑点") && has("修", "去", "保留", "留下", "淡化", "磨"):
		retouch = false
		if has("痘") && has("雀斑") && has("雀斑全留", "留着雀斑", "保留雀斑", "雀斑别动", "雀斑留", "雀斑都留") {
			add("只淡化临时冒出来的痘，雀斑和皮肤纹理都留着。这样近看也还是你自己。")
		} else {
			add("可以先圈出想调整的地方，只动那几处，其他皮肤纹理保留。")
		}
	case has("阴天", "阴了", "没太阳", "下雨", "阴雨", "没日落"):
		p.General = !has("日落", "晚霞", "暖色", "太阳")
		add("阴天的光反而柔和，脸上不容易有硬阴影。想要暖一点，可以借傍晚的灯光，再把色调调暖，真日落就得看天气了。")
	case has("河边", "江边", "湖边", "海边") && !has("不要去", "不去", "不想去", "不在"):
		add("找一段人少的临水步道，边走边拍，水面的反光当背景就很干净。")
		if has("眼镜", "镜片") {
			add("眼镜照戴，侧过一点脸就能避开不少反光。")
		}
	case wantsPreview:
		p.Policy = "on-site-preview"
		p.PolicyFallback = "现场能不能先看两张、当场调整，要看这次拍摄怎么安排。建议开拍前就把这一步说定。"
		if has("黑", "暗", "逆光", "看不清") {
			add("脸太暗可以先转向亮处，或者在镜头旁边补一点光，眼睛亮起来就不用靠后期硬拉。")
		}
	case has("傍晚的太阳", "夕阳", "落日", "太阳光", "侧逆光", "阳光", "脸太暗", "一团黑", "黑乎乎", "看不清脸"):
		if has("方图", "留白") || includes(last, "专辑封面", "方图") {
			add("方图和留白都可以保留。")
		}
		add("想让人一眼认出你，可以让傍晚的阳光从侧面照过来，脸稍微转向太阳，阴影那边用反光板补一点光。")
	case has("闪光灯", "派对感", "直闪") && !has("不要闪", "不用闪", "别用闪", "不喜欢闪") || wasChoice && includes(choice, "第二个", "后一个", "后者", "第二种"):
		if wary {
			add("那就用闪光灯抓拍。你先背对镜头，听到喊你再转身，眼睛看旁边的朋友就行，不用盯着镜头等快门。")
		} else {
			add("那就试直闪。挑面干净的墙，转身时拍，让影子也进画面，像在派对上被朋友随手拍到。")
		}
	case wasChoice && includes(choice, "第一个", "前一个", "前者", "第一种"):
		add("电影感可以试试傍晚的橱窗。人靠近玻璃，拍一张侧脸和街上倒影叠在一起的近景。")
	case wantsProof:
		add("看同一场的远景、近景和抓拍，确实比看一张精选更有用。能给你看的只限本人同意展示的部分，整组也得有授权。")
	case reshoot:
		p.Policy = "reshoot"
		p.PolicyFallback = "免费重拍得看约定，不能直接答应。更稳妥的是开拍先试两张，光线、角度不喜欢就当场调整。"
	case solo && len(history) > 0:
		add("那就拍你一个人。靠窗坐着翻翻书，低头那一瞬间就很自然，不用刻意摆姿势。")
	case seated || family && wary:
		if family {
			add("坐着拍就很好。你俩并排坐在窗边，翻翻旧照片，聊到好玩的地方看对方就行，不用冲镜头笑。")
		} else {
			add("坐着拍完全可以。把镜头放到跟眼睛一样高，身体稍微侧一点，手自然搭在膝盖上就好。")
		}
		if has("双人", "几个人", "加钱", "怎么算", "合影算", "算两") {
			add("只合拍一张算不算双人，要看套餐有没有包含家属合影。")
			p.CheckPackage = true
		}
	case family && has("母女", "平常", "日常", "自然", "合影", "全家福", "一起拍") && !retouch:
		p.General = true
		add("就按平常的样子拍。你们可以边喝茶边聊天，拍一张递茶时对视的照片，比坐直了看镜头更像你们。")
	case has("不露脸", "不想露脸", "不要脸部", "只拍手", "不拍脸", "只留手", "不露正脸", "就留手"):
		if music {
			layout := "画面上方留给歌名。"
			if has("右边", "右侧") {
				layout = "手放在左边，右边留给歌名。"
			} else if has("左边", "左侧") {
				layout = "手放在右边，左边留给歌名。"
			}
			add("镜头只收拨弦的手和吉他，脸留在画外。" + layout)
		} else {
			add("可以把脸留在画外，只拍手上的动作和衣服的细节。镜面和玻璃里的倒影也要避开。")
		}
	case music && has("专辑", "封面", "新歌", "单曲"):
		add("专辑封面可以直接按方图拍。让一束霓虹从侧面扫过来，人物只留轮廓，暗处给歌名留白，缩成播放页的小图也能认出来。")
	case has("裁", "店招", "招牌", "横竖", "缩略图") && cover:
		add("人站在店招侧下方，别挡字。脸和店名都往画面中间收，四边多留点空，再缩到手机上看裁完还剩多少。")
	case has("团购封面", "门店封面", "店铺封面", "老板半身", "店铺主页"):
		add("团购封面我会建议拍一张你在吧台忙着的半身照，店招放在肩膀旁边。四周多留一点，手机裁成方图也好调整。")
	case wary && birthday:
		add("生日照不用对着镜头硬笑。先低头点蜡烛，许完愿抬头那一下，比端着蛋糕看镜头更自然。")
	case wary:
		p.General = true
		add("不用盯着镜头笑。试试边走边整理袖口，听到有人叫你再回头，手和眼神都有地方放。")
	case has("街边", "街头", "街拍", "马路边", "街景") && !has("不要街", "不想在街", "不拍街"):
		add("在街边可以借橱窗的倒影拍一张侧脸，再拍你走过路口时回头的瞬间。")
	case has("夜景", "天台", "霓虹", "夜拍", "夜里", "夜晚") && !has("恐高", "不要天台", "不拍夜", "不要夜"):
		if birthday {
			add("夜景生日照可以让远处的灯虚成光点，近处用烛光照亮脸，拍吹蜡烛前那一秒。")
		} else {
			add("夜景可以借路边的霓虹给脸留一道侧光，拍你转头的瞬间，背景的车灯拉成光线。")
		}
	case has("电影感", "电影风", "冷调", "酷一点", "酷飒", "暗黑", "氛围感", "高级感"):
		add("想拍出电影感，可以站在窗边只亮半张脸，视线看向窗外。画面空出一半，比正对镜头摆姿势更有故事。")
	case has("自然一点", "松弛", "自然点", "生活感", "日常感", "随意点", "抓拍", "不要摆拍", "纪实"):
		p.General = true
		add("那就从日常动作开始，靠窗翻书、走路时回头都行，抓动作中间那一下，别停下来等快门。")
	case !viral && !sales && !privacy && !retouch && (guarantee || has("牛逼", "牛批", "炸裂", "大片", "游客照", "好看点", "怎么拍", "建议", "拍好看", "拍什么风格", "特别一点")):
		if len(p.Lines) == 0 {
			p.General = true
			if has("游客照") {
				add("想避开游客照的感觉，可以背对风景，逆光拍个回头的近景。")
			} else {
				add("我会试试逆光拍个回头的近景。背景压暗，发丝边缘留一圈光。")
			}
			if !has("别问", "不用问", "直接说", "就说") && !AsksForAppointment(text) && !AsksPrice(text) {
				p.Question = styleQuestion
			}
		}
	}
	if concern && !wantsPreview && !reshoot && !promise {
		add("最怕拍完才发现没一张想发的。建议先试一张近景、一张半身，看看表情和光线，喜欢哪个方向再接着拍。")
	}
	if promise && !wantsPreview {
		p.General = false
		add("效果没法保证，建议先试两张，不对味就换角度。")
	}
	if retouch && !wantsProof {
		switch {
		case has("痣") && has("留", "别去", "不要去", "别修"):
			add("修图可以只调光和颜色，脸上的痣留着，腿也按原来的比例。")
		case has("不想", "不要", "不修", "别", "保留", "不像", "不喜欢", "怕"):
			add("可以把修图范围定在光线和肤色，五官、身形和皮肤纹理都保留。")
		default:
			add("修图可以先从光线和肤色入手，再看局部要不要动。")
		}
	}
	if privacy {
		detail := "拍照和同意公开是两回事。你这组按不公开来沟通。"
		switch {
		case has("背影"):
			detail = "你这组不授权公开，背影也算在内。"
		case has("打码"):
			detail = "你这组不授权公开，打了码也一样。"
		case has("优惠", "折扣"):
			detail = "你不同意当样片，打折也不例外。"
		}
		add(detail)
	} else if has("流媒体", "发行", "上架音乐", "音乐平台") {
		p.Policy = "commercial-use"
		p.PolicyFallback = "发到流媒体就涉及公开发行，不能默认按个人自用算。收入多少是一回事，授权范围里有没有包含数字发行才是关键。"
	} else if has("卖", "出售", "售卖", "销售", "印刷", "售出") && has("印", "明信片", "周边", "海报", "实体") {
		p.Policy = "commercial-use"
		p.PolicyFallback = "印成实物再卖需要单独核对印刷和销售授权。即使能做线上封面，也不能默认拿去卖明信片。"
	} else if sales || (cover && has("授权", "能发", "能用吗")) {
		p.Policy = "commercial-use"
		if has("不签", "没签", "不用签", "不授权") {
			p.PolicyFallback = "不能默认有发布权。哪怕只上团购，也得先确认照片的使用范围和出镜人的授权。"
		} else {
			p.PolicyFallback = "个人写真价不能直接当广告全包价。商业投放要分开看使用范围、期限和费用。"
			if !has("期限", "一年", "个月", "永久", "买断", "别问") {
				p.Question = "这批图打算用多久？"
			}
		}
	}
	if m := budgetAmount.FindStringSubmatch(text); m != nil {
		p.Budget = true
		if includes(context, "妆发", "化妆", "造型") {
			add("按含妆发一共不超过" + m[1] + "元来算，光看拍摄价不够，还得把造型和加修的费用一起核清。")
		} else {
			add(m[1] + "元是你的预算上限，得把拍摄和精修加在一起看。")
		}
	}
	if p.Budget || has("别问", "直接说") {
		p.Question = ""
	}
	if !privacy {
		p.deliveryRequest(text, history)
	}
	if StopsBooking(text) {
		add("先不订，也不占位。")
		p.Question = ""
	}
	if has("别问", "直接说") {
		p.Question = ""
	}
	return p
}
