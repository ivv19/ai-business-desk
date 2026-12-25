package reception

import (
	"strings"
	"testing"
)

func TestFamilyAdviceHistory(t *testing.T) {
	var history []string
	for _, turn := range []struct{ message, want, avoid string }{
		{"想给我家两岁半的小朋友拍套亲子照，他见生人就哭。上次俩人围着他逗，越逗越崩，这回能别逼他看镜头吗？", "不用 围着 玩具", "约哪天"},
		{"他只肯窝我怀里，爸爸也想入镜，能拍出一家三口都在、又不那么摆的感觉吗？", "怀里 爸爸 同框", "围着 玩具"},
		{"我能接受你们发我自己的单人照，孩子的照片一张都别放网上，侧脸、背影也不行。", "孩子 单人照 侧脸 背影 不公开", "已授权"},
		{"刚想了下，我那份也别发了哈。成片就私发给我，别往家长群里丢。", "单人照 私发给你 不往群", "发哪张 已删除"},
		{"本来想周日上午十点拍的，娃刚烧起来，先别留位了。等他好了再问。", "休息 不留位", "确认 取消 ？"},
		{"对了，我没交钱，也没订上。要是下次拍一半他又闹了，剩下的能隔天接着拍吗，要另算钱不？", "停 隔天 另外收费", "免费 已订"},
	} {
		a, ok := familyAdvice(turn.message, history)
		answer := strings.Join(a.Lines, "") + a.PolicyFallback + a.Question
		if !ok || includes(answer, strings.Fields(turn.avoid)...) {
			t.Errorf("bad reply to %s: %s", turn.message, answer)
		}
		for _, part := range strings.Fields(turn.want) {
			if !strings.Contains(answer, part) {
				t.Errorf("reply %q missing %q", answer, part)
			}
		}
		if len(history) == 5 && a.Policy != "split-session" {
			t.Error("must use published split-session terms")
		}
		history = append(history, turn.message)
	}
}

func TestPhotoPartialConsent(t *testing.T) {
	for _, turn := range []struct{ message, want, avoid string }{
		{"还有我临时改主意了，可以发那张不露脸的背影，正脸的别发，小红书也不行。", "背影 正脸不公开 小红书", "背影也算"},
		{"照片可以发正面，背影别发", "正面照 背影不公开", "正脸不公开"},
		{"照片只发给我，不外传", "私发给你 不公开", "单人照"},
		{"只发我的照片，孩子的别发", "单人照 孩子", "私发给你"},
		{"只发那张背影，不露正脸", "背影 正脸不公开", "正面照"},
		{"照片都别发，正脸不行，背影也不可以发", "", "只考虑"},
		{"能给我看看普通人的背影照样片吗？", "", "只考虑"},
	} {
		a, ok := familyAdvice(turn.message, nil)
		reply := strings.Join(a.Lines, "") + a.Question
		if ok != (turn.want != "") || strings.Contains(reply, turn.avoid) {
			t.Errorf("unexpected response to %q: %s", turn.message, reply)
		}
		for _, part := range strings.Fields(turn.want) {
			if !strings.Contains(reply, part) {
				t.Errorf("missing %q in %q", part, reply)
			}
		}
	}
}

func TestFamilyContextDoesNotConsumeUnrelatedQuestions(t *testing.T) {
	for _, turn := range []struct {
		message string
		history []string
	}{
		{"我家宝宝爱哭，能报兴趣班吗？", nil},
		{"爸爸也想问问退票要多少钱？", []string{"想拍亲子照"}},
		{"我先换个问题，原片怎么给？", []string{"孩子照片别发"}},
		{"请问有空吗？", []string{"我的单人照也不发了"}},
	} {
		if _, ok := familyAdvice(turn.message, turn.history); ok {
			t.Errorf("non-family request captured: %s", turn.message)
		}
	}
}

func TestNewbornLightingAndCompositeChange(t *testing.T) {
	var history []string
	for _, turn := range []struct{ message, want, avoid, policy string }{
		{"双胞胎满百天想留个纪念。姐姐对闪光灯反应特别大，可以不用闪灯吗？", "不用闪 窗边 自然光", "直闪 打闪", ""},
		{"两娃醒的时间对不上，能不能各拍各的，再合成一张躺一起的？我怕一看就是拼的。", "分开拍 机位 光线 合成 收费", "保证看不出 免费", "photo-composite"},
		{"算了，合成的就算了。光拍两只小手放一起行吧？别拍到医院的腕带，上面有名字。", "不合成 小手 特写 腕带 名字", "摘 取下 收费", ""},
	} {
		a := PhotoConsultation(turn.message, history)
		answer := strings.Join(a.Lines, "") + a.PolicyFallback + a.Question
		if a.Policy != turn.policy || includes(answer, strings.Fields(turn.avoid)...) {
			t.Errorf("unexpected advice for %s: %+v", turn.message, a)
		}
		for _, part := range strings.Fields(turn.want) {
			if !strings.Contains(answer, part) {
				t.Errorf("reply %q missing %q", answer, part)
			}
		}
		history = append(history, turn.message)
	}
}
