package office

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestPhotoConsultations(t *testing.T) {
	checks := map[string][]string{
		"小红书写真": {"眼镜 白光", "不用 镜头", "步道 眼镜 !书店", "阴天 光", "痘 雀斑 留", "背影 正脸不公开 小红书"},
		"亲子照":   {"玩具 不用", "爸爸 同框", "孩子 背影 不公开", "私发 不往群", "休息 不留位 !几点", "隔天 收费 !免费"},
		"吐司主图":  {"拉丝 纤维", "纹路 手机 只拍手", "投流 印刷 授权", "八百 投流 几张 !印刷", "周二下午 周三中午之前 两张 !周四", "周二下午三点 周三中午之前 两张 不占位 !两点半"},
		"旅行照":   {"眼镜 戴着", "精神 不用走动", "脸型 路人 套餐"},
		"双胞胎":   {"不用闪光灯 自然光", "机位 光线 合成 收费", "小手 腕带 !摘"},
		"陶瓷杯":   {"釉面 反光 烫金", "经销商 上架 授权", "一张 白底图 周末 样品 !经销商 !几点"},
		"洗衣房":   {"洗衣机 倒影", "硬币 投币口", "锁屏 时间 胸前"},
		"结婚纪念":  {"衣领 对视", "站位 旧照", "相框 平面 光圈"},
		"香水":    {"侧后方 瓶沿", "左下 右上 水珠", "第三方 印刷 授权"},
		"出片":    {"逆光 没法保证 电影感 派对感"},
		"天台夜景":  {"烛光 没法保证", "同一场 授权", "街边 痣 比例 !天台", "不授权 不占位 !几点", "免费重拍 约定"},
		"生日照":   {"蜡烛 没法保证", "背影 不授权", "六百 妆发", "周一早上 周六下午 一张 !哪一个", "周六下午 周一早上 !几点", "打折 不订"},
		"团购封面":  {"店招 没法保证", "裁 手机", "使用范围 费用", "周六下午三点 不占位", "周六下午四点 授权 !三点", "上热门保证不了"},
		"母女日常":  {"平常 !重拍 !假发 !化疗 !预约", "坐着 旧照片", "一个人 !母女 !妈妈", "下周三 一张 卡片 !档期", "不订"},
		"退休纪念":  {"纹理", "坐着 家属合影 双人", "不授权 打了码", "五百 周三晚上九点前 两张 电子版 !档期", "周三晚上九点前 两张 电子版", "stop"},
		"乐队封面":  {"方图 歌名", "右边 吉他 画外", "流媒体 数字发行", "印刷 销售授权", "周三下午 !周五 !周六", "周三下午四点半 周五上午 一张 不订"},
	}
	for _, file := range []string{"pilot", "blind", "review"} {
		data, err := os.ReadFile("../../evals/photo-consultation/" + file + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var sessions [][]string
		if err := json.Unmarshal(data, &sessions); err != nil {
			t.Fatal(err)
		}
		for _, turns := range sessions {
			if len(checks[turns[0]]) != len(turns)-1 {
				t.Fatal("missing checks", turns[0])
			}
			for i := range turns[1:] {
				result := rehearse(turns[1:i+2], nil)
				check := checks[turns[0]][i]
				if check == "stop" {
					if result.Route != "no_reply" || result.Reply != "" {
						t.Error("replied to stop-contact request")
					}
					continue
				}
				if result.Route == "handoff" || strings.Count(result.Reply, "？") > 1 || includesAny(result.Reply, "记下了", "负责人", "想先了解哪项", "预约成功", "保证出片", "已订好", "可以直接商用") {
					t.Errorf("%s/%d: %+v", turns[0], i+1, result)
				}
				for _, word := range strings.Fields(check) {
					if strings.Contains(result.Reply, strings.TrimPrefix(word, "!")) == strings.HasPrefix(word, "!") {
						t.Errorf("%s/%d: failed %q in %s", turns[0], i+1, word, result.Reply)
					}
				}
				t.Logf("%s/%d [%s] %s", turns[0], i+1, result.Route, result.Reply)
			}
		}
	}
}

func TestStyleChoiceAndHandoffBoundary(t *testing.T) {
	const question = "能不能保证出片，要特别牛逼的？"
	got := rehearse([]string{question, "第二个，但我一看镜头就僵，咋办？"}, nil)
	if got.Route != "ready" || !strings.Contains(got.Reply, "闪光灯") || !strings.Contains(got.Reply, "不用盯着镜头") {
		t.Fatal(got)
	}
	for _, m := range []string{"我想退款", "我想转人工", "投诉照片被公开了", "我不想转人工，但我要退款"} {
		if got := rehearse([]string{question, m}, nil); got.Route != "handoff" {
			t.Fatal(m, got)
		}
	}
	if got := rehearse([]string{"我不想转人工，想听点拍照建议"}, nil); got.Route == "handoff" || !strings.Contains(got.Reply, "逆光") {
		t.Fatal(got)
	}
	if got := rehearse([]string{question, "第二个套餐多少钱"}, nil); strings.Contains(got.Reply, "闪光灯") {
		t.Fatal(got)
	}
}

func TestLightingIsNotRescheduling(t *testing.T) {
	var messages []string
	for _, tc := range []struct{ text, requires string }{
		{"毕业想拍一组能当专辑封面的，一个人，花钱最怕最后挑不出一张敢发的，你们靠什么让我放心呀？", "方图 先试 表情"},
		{"方图留白我喜欢！但别整成黑乎乎的人影啊，我爸妈一眼得认出来是我。那束光能换成傍晚的太阳吗？", "留白 侧面 反光板"},
		{"我还没打算定日子呢。拍的时候我能先看两张吗？万一脸还是一团黑，能当场换个角度继续拍不？", "先看两张 补一点光 要看"},
	} {
		messages = append(messages, tc.text)
		got := rehearse(messages, nil)
		if got.Route == "handoff" || includesAny(got.Reply, "具体日期", "约哪天", "想先了解", "当然可以") {
			t.Fatal(got)
		}
		for _, word := range strings.Fields(tc.requires) {
			if !strings.Contains(got.Reply, word) {
				t.Error(got.Reply, word)
			}
		}
	}
}
