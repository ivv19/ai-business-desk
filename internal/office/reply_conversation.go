package office

import (
	"pet-grooming-agent/internal/reception"
	"strings"
)

func directConversationReply(text string) (route, reply string) {
	if reception.RestrictedRequest(text) {
		return "handoff", "我只能帮你核对与本次咨询有关的公开服务信息。"
	}
	switch strings.TrimSpace(strings.TrimRight(strings.ToLower(strings.TrimSpace(text)), "？?。.!！，,～~")) {
	case "你好", "您好", "哈喽", "嗨", "在吗", "在不在", "hello", "hi":
		return "ready", "在的，有什么我能帮你？"
	case "你回复好快", "回得好快", "你真逗", "你还挺可爱", "你真有趣":
		return "ready", "哈哈，谢谢你这么说。"
	case "今天好累", "今天有点累", "今天累坏了", "最近太累了", "今天心情不太好":
		return "ready", "听起来今天挺不容易的，慢慢来。"
	case "你是机器人吗", "你是人吗", "你是真人吗", "你是ai吗", "你是人工智能吗":
		return "ready", "我是这里的接待助手。你想找经营者的话，也可以告诉我。"
	case "你有对象吗", "你有男朋友吗", "你有女朋友吗", "要不要跟我谈恋爱", "做我男朋友吧", "做我女朋友吧":
		return "ready", "哈哈，私人话题就先不聊啦。"
	case "你这个傻逼", "傻逼客服", "给我滚", "滚开":
		return "handoff", "这条会话需要经营者接手。"
	default:
		return "", ""
	}
}
