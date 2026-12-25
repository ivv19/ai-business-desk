package reception

import "strings"

// Draft a response about a customer's wishes. Neither this turn nor previous
// messages count as a release to publish an image.
func familyAdvice(text string, history []string) (PhotoAdvice, bool) {
	prior := strings.Join(history, "\n")
	context := prior + "\n" + text
	if !photoTopic(context) && !includes(context, "照片", "亲子照", "儿童照", "宝宝照", "入镜", "拍套", "成片", "背影", "单人照", "闪光灯", "闪灯", "百日照", "合成一张", "只拍手", "小手") {
		return PhotoAdvice{}, false
	}
	child := includes(context, "亲子", "小孩", "孩子", "小朋友", "宝宝", "我家娃", "娃儿", "儿子", "女儿", "小宝", "小家伙", "双胞胎", "龙凤胎", "两娃", "新生儿", "百日照", "百天照")
	var advice PhotoAdvice
	if line, question := publicationWishes(text, prior, child); line != "" {
		advice.Lines = append(advice.Lines, line)
		advice.Question = question
	}
	stop := StopsBooking(text)
	if child {
		skipComposite := includes(text, "不合成", "别合成", "合成的就算了", "合成算了", "不用合成", "不拼", "不要合成")
		switch {
		case stop && includes(text, "发烧", "烧起来", "生病", "不舒服", "感冒", "身体不适"):
			advice.Lines = append(advice.Lines, "先让孩子好好休息，等舒服了再聊拍照的事。")
		case includes(text, "小手", "手部特写", "只拍手", "拍手指") && includes(text, "拍", "特写", "腕带"):
			if skipComposite {
				advice.Lines = append(advice.Lines, "那就不合成了。")
			}
			line := "只拍小手的特写就挺好，手指自然碰在一起的那一下很可爱。"
			if includes(text, "腕带", "手环", "手带") {
				line += "镜头收到手掌为止，把腕带和名字留在画面外，拍前再看一眼取景框。"
			}
			advice.Lines = append(advice.Lines, line)
		case skipComposite:
			advice.Lines = append(advice.Lines, "那就不合成了，分开拍的照片也可以并排放进相册。")
		case includes(text, "合成", "拼成一张", "拼在一起", "拼到一起"):
			advice.Lines = append(advice.Lines, "可以等各自醒了再分开拍。机位、背景和光线尽量保持一致，阴影才自然，但没法保证完全看不出拼接。")
			advice.Policy = "photo-composite"
			advice.PolicyFallback = "这次能不能做合成、是否另外收费，还得先核对套餐。"
		case includes(text, "闪灯", "闪光灯", "打闪", "直闪") && includes(text, "怕", "不", "别", "反应", "敏感", "避免", "吓", "哭", "刺眼"):
			advice.Lines = append(advice.Lines, "可以不用闪光灯。选窗边有柔和自然光的地方，光太强就拉一层纱帘，孩子舒服的时候再拍。")
		case includes(text, "接着拍", "续拍", "接着来", "分两次", "分两天", "剩下的拍") &&
			includes(text, "隔天", "改天", "另一天", "第二天", "下次", "分两", "换天", "跨天"):
			advice.Lines = append(advice.Lines, "孩子要是累了，先停一会儿，抱一抱，缓过来再继续。")
			advice.Policy = "split-session"
			advice.PolicyFallback = "剩下的能不能隔天接着拍、会不会另外收费，得看套餐约定，最好订之前就说定。"
		case includes(text, "一家三口", "三个人", "我们仨", "爸爸也", "爸爸想", "妈妈也", "妈妈想") && includes(text, "拍", "入镜", "同框", "摆", "怀里", "合影"):
			line := "你抱着孩子就好，让另一位家长靠过来翻绘本，拍你们三个一起看书的样子，不用特意摆姿势。"
			if includes(text, "爸爸也", "爸爸想") {
				line = "让孩子窝在你怀里，爸爸从旁边探头跟孩子躲猫猫。你们三个自然就同框了，谁都不用看镜头。"
			}
			advice.Lines = append(advice.Lines, line)
		case includes(text, "怕生", "认生", "见生人", "陌生人", "不配合", "哭", "闹", "不看镜头", "不肯笑", "不让碰"):
			advice.Lines = append(advice.Lines, "不用让孩子看镜头，也别围着逗。你先陪孩子玩熟悉的玩具，摄影师离远一点，拍你们俩玩起来的样子。")
		}
	}
	if len(advice.Lines) == 0 {
		return PhotoAdvice{}, false
	}
	if stop {
		advice.Lines = append(advice.Lines, "先不订，也不留位。")
		advice.Question = ""
	}
	return advice, true
}

func publicationWishes(text, prior string, child bool) (string, string) {
	sharing := includes(text, "别发", "不要发", "发图", "发照片", "公开", "不发", "可以发", "能发", "只发", "私发", "发我", "展示", "放网上", "授权", "发出去", "样片", "晒", "不外传", "撤回同意")
	if !sharing {
		return "", ""
	}
	private := includes(text, "私发给我", "私发我", "只发给我", "只给我本人", "只发我本人", "私信发我")
	withdraw := includes(text, "撤回授权", "撤销授权", "收回授权", "撤回同意", "我那份也别发", "我那张也别发", "我的也别发", "也别发了", "全都别发", "都不公开")
	if private && !includes(text, "不要私发", "别私发", "不只发", "不能只发") {
		prefix := ""
		if withdraw && child && includes(prior, "单人照", "发我的") {
			prefix = "你的单人照也不公开了。"
		}
		if includes(text, "群") && includes(text, "别", "不要", "不发", "不许") {
			return prefix + "成片只私发给你，不往群里发。", ""
		}
		if includes(text, "只发给我", "只给我本人", "只发我本人", "不外传", "不公开") {
			return prefix + "成片只私发给你，不公开展示。", ""
		}
	}
	if withdraw {
		return "那就按你现在的意思，这组不公开。", ""
	}
	if child && includes(text, "孩子", "宝宝", "小孩", "小朋友", "娃") && includes(text, "别放", "不能发", "别发", "不发", "不行", "不要发", "不公开", "不许", "不同意") {
		if includes(text, "我的单人照", "我自己的单人照", "单独拍我", "只发我一个人", "我一个人的", "只发我的照片") &&
			!includes(text, "我的也别", "我也不", "我的单人照也不", "不要发我的", "我的照片也别") {
			return "孩子入镜的都不公开，侧脸、背影也包括在内。你的单人照单独选，发哪张、发在哪儿都先跟你确认。", ""
		}
		return "孩子的照片按不公开处理，侧脸和背影也算在内。", ""
	}
	// Keep text about the picture separate from restrictions on a channel.
	// A negated “不可以发” must never be read as permission.
	if includes(text, "背影") {
		var backOnly, faceOnly bool
		for _, clause := range splitClauses(text) {
			if includes(clause, "不可以", "不能", "不要", "别发", "不行", "不发", "不许", "不同意", "不接受", "不允许", "不只", "可以发吗", "能发吗") ||
				!includes(clause, "可以发", "只发", "能发", "允许发", "只同意", "可以用", "可以晒") {
				continue
			}
			backOnly = backOnly || includes(clause, "背影")
			faceOnly = faceOnly || includes(clause, "正脸", "正面") && !includes(clause, "不露正脸", "没有正脸")
		}
		if backOnly && !faceOnly {
			if includes(text, "小红书也不行", "小红书不行", "不发小红书", "小红书别发", "不要发小红书") {
				return "只考虑你选的那张背影，正脸不公开。", "小红书连这张背影也不发，对吗？"
			}
			return "只考虑你选的背影照，正脸不公开。", "这张背影照你希望用在哪儿？"
		}
		if faceOnly && !backOnly {
			return "只考虑你选的正面照，背影不公开。", "这张正面照你希望用在哪儿？"
		}
	}
	return "", ""
}
