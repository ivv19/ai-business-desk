package reception

import (
	"strings"
	"testing"
)

func TestProductConsultation(t *testing.T) {
	var history []string
	for _, tc := range []struct{ input, required, excluded string }{
		{"我在抖音卖手撕吐司的，想拍主图，咋才能隔着屏幕看出它很软、能拉丝？", "侧后方 纤维", "保证"},
		{"别摆一桌早餐哈，手机上就想让人看到里面那层层的纹路。手入镜没事，别露脸。", "纹路 手机 只拍手 脸留在画外", "早餐"},
		{"这组图除了挂小黄车，我还要拿去投千川，店里海报也想印，费用里都含了没？", "展示 投流 印刷 授权", "免费"},
		{"海报先算了，全套预算最多八百，含刚说的投流，能做几张？", "投流 八百 几张", "印刷 海报"},
		{"周四开播，周三中午之前得先给我两张。周二下午能拍吗？", "周三中午之前 两张", "周四"},
		{"那三点吧，吐司两点半才出炉，赶不上周三交图就先别给我订。", "周三中午之前 两张 不占位", "两点半"},
	} {
		p, ok := productAdvice(tc.input, history)
		line := strings.Join(p.Lines, "") + p.PolicyFallback + p.Question
		if !ok || includes(line, strings.Fields(tc.excluded)...) {
			t.Errorf("%s: %s", tc.input, line)
		}
		for _, term := range strings.Fields(tc.required) {
			if !strings.Contains(line, term) {
				t.Errorf("missing %s in %s", term, line)
			}
		}
		history = append(history, tc.input)
	}
	day, follow := history[4], history[5]
	if !AsksForAppointment(day) || !ContinuesAppointment(follow) || !StopsBooking(follow) ||
		AppointmentFrom(follow).WithPrevious(AppointmentFrom(day)).Window() != "周二下午三点" {
		t.Error("lost shooting window or booking restriction")
	}
}

func TestProductAdviceDoesNotInventTerms(t *testing.T) {
	if _, ok := productAdvice("要拍一张毕业照，想拉丝", nil); ok {
		t.Fatal("not product photography")
	}
	before := []string{"拍产品，周三中午之前得先给我两张。"}
	p, ok := productAdvice("改到周五交图", before)
	line := strings.Join(p.Lines, "")
	if !ok || !p.Delivery || !strings.Contains(line, "周五") || includes(line, "周三", "两张") {
		t.Error(line)
	}
}

func TestProductPhotoMaterialAndLicenceChanges(t *testing.T) {
	var history []string
	for _, tc := range []struct{ input, required, excluded string }{
		{"我们卖陶瓷杯的，釉面一拍就反光，杯身那行烫金小字全白了，咋整？", "釉面 反光 烫金", "自拍"},
		{"白底那张我拿去上架，另一张送给线下经销商当宣传页，这两种用法得分开算钱吗？", "上架 经销商 授权 收费", "一定 要加钱"},
		{"经销商那张先砍了，白底图只要一张，周末上架之前能拿到不？", "一张 白底 周末上架 样品", "经销商 档期 约哪天 保证"},
	} {
		p := PhotoConsultation(tc.input, history)
		line := strings.Join(p.Lines, "") + p.PolicyFallback + p.Question
		if includes(line, strings.Fields(tc.excluded)...) || AsksForAppointment(tc.input) {
			t.Error(tc.input, line)
		}
		for _, term := range strings.Fields(tc.required) {
			if !strings.Contains(line, term) {
				t.Errorf("missing %s in %s", term, line)
			}
		}
		if len(history) == 1 && p.Policy != "commercial-use" {
			t.Error("unverified rights", p)
		}
		if len(history) == 2 && (!p.Delivery || p.Policy != "" || p.Question == "") {
			t.Error("missing deadline or revoked use", p)
		}
		history = append(history, tc.input)
	}
	p := PhotoConsultation("我的杯子走的是手工路线，图片怎么才看得出釉色的质感", nil)
	if !strings.Contains(strings.Join(p.Lines, ""), "釉色") {
		t.Error(p)
	}
	if _, ok := productAdvice("给我拍张喝茶的照片，手上拿个陶瓷杯", nil); ok {
		t.Error("a portrait prop does not imply a product photo")
	}
}
