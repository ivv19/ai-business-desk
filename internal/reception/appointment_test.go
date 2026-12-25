package reception

import (
	"strings"
	"testing"
)

func TestAppointmentSeparatesShootFromDeliveryAndConsent(t *testing.T) {
	for _, tc := range []struct {
		text, window string
		asks, stop   bool
	}{
		{"周六下午能拍吗？周一早上要发，精修先给一张来得及不？", "周六下午", true, false},
		{"你说周一是我拍的时间？我周六拍，周一只要一张能发的。", "周六", true, false},
		{"周六拍周一发", "周六", true, false},
		{"活动跟拍多久出片？周一发朋友圈，要一张能安排吗？", "", false, false},
		{"能不能拍出电影感？", "", false, false},
		{"想和我妈补拍一组母女照。我想拍出来像我们俩平常相处的样子，能拍吗？", "", false, false},
		{"总共五百以内，不做相册，只要电子版。周三晚上九点前能先挑两张么？", "", false, false},
		{"还有，不是约周三，是那天要用。", "", false, false},
		{"不是约周三，是约周四下午。", "周四下午", true, false},
		{"母女照，周四能拍吗？", "周四", true, false},
		{"我想拍酷一点，能保证吗？", "", false, false},
		{"能改到一点吗？", "一点", true, false},
		{"周六下午一点有空吗？", "周六下午一点", true, false},
		{"先别给我排档期。照片不许发小红书。", "", false, true},
		{"别再查档期，我只问交片时间。", "", false, true},
		{"要是赶不上就先别定，我不想给你们当样片。", "", false, true},
		{"周六下午三点有档期吗？先别给我定。", "周六下午三点", true, true},
		{"只查档期，先不订", "", true, true},
		{"那先不预约了。", "", false, true},
		{"先别留位，等他好了再问", "", false, true},
		{"先别留位，等有空了再问", "", false, true},
		{"别给我留位置", "", false, true},
		{"周六还有位置吗？只查不订。", "周六", true, true},
		{"周六上午或者周日下午能预约吗？", "", true, false},
	} {
		t.Run(tc.text, func(t *testing.T) {
			got := AppointmentFrom(tc.text)
			if got.Window() != tc.window || AsksForAppointment(tc.text) != tc.asks || StopsBooking(tc.text) != tc.stop {
				t.Errorf("time=%+v, asks=%v, stop=%v", got, AsksForAppointment(tc.text), StopsBooking(tc.text))
			}
		})
	}
}

func TestAppointmentUsesTheShootDateAcrossConditionalDeadlines(t *testing.T) {
	first := "演出在周五晚上八点，周六下午才拍不赶趟。你周三下午有空吗，先问问。"
	next := "四点半可以，周五上午得给我一张发预告，做不到先别订。"
	request := AppointmentFrom(first)
	if !AsksForAppointment(first) || request.Window() != "周三下午" {
		t.Errorf("event or rejected time mistaken for shoot: %+v", request)
	}
	follow := AppointmentFrom(next)
	if !StopsBooking(next) || !ContinuesAppointment(next) || follow.WithPrevious(request).Window() != "周三下午四点半" {
		t.Errorf("follow-up=%+v, continues=%t, stop=%t", follow, ContinuesAppointment(next), StopsBooking(next))
	}
}

func TestOnlyInquiryCorrectionsBypassExistingBookingPolicy(t *testing.T) {
	before := AppointmentFrom("周六下午三点有档期吗？先别给我定。")
	correction := "等等，改成四点，三点是店里开会。不签授权也能发吧？"
	after := AppointmentFrom(correction).WithPrevious(before)
	if !ContinuesAppointment(correction) || !ChangesInquiryTime(correction) || after.Window() != "周六下午四点" {
		t.Fatalf("lost revised time: %+v", after)
	}
	for _, text := range []string{"原先约的周日，能改周六上午吗？", "我约在周二，能改成周三吗？", "订单改到下周六", "改期需要钱吗？"} {
		if !Reschedules(text) || ChangesInquiryTime(text) {
			t.Errorf("existing booking policy bypassed for %q", text)
		}
	}
	for _, text := range []string{"改成周一交片", "那周一下午四点交付行吗？"} {
		if Reschedules(text) || ChangesInquiryTime(text) || ContinuesAppointment(text) {
			t.Errorf("deadline read as a booking change for %q", text)
		}
	}
}

func TestPendingReplyAsksForOneMissingDetail(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"周六下午", "周六下午，你方便几点开始？"},
		{"晚上八点", "晚上八点，具体日期是哪天？"},
		{"周末", "周六还是周日更方便？"},
		{"下周末", "下周六还是周日更方便？"},
		{"周六下午三点", "周六下午三点，这段时间还没确定能不能约。"},
	} {
		got := AppointmentFrom(tc.input).PendingReply("这段时间还没确定能不能约。")
		if got != tc.want || strings.Count(got, "？") > 1 {
			t.Errorf("%s returned %q, want %q", tc.input, got, tc.want)
		}
	}
}
