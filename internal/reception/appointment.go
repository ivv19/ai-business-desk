package reception

import (
	"regexp"
	"strings"
)

const (
	datePattern   = `(?:(?:这|本|下)?(?:周|星期|礼拜)[一二三四五六日天末]|今天|明天|后天|(?:[0-9]{4}年)?[0-9]{1,2}月[0-9]{1,2}[日号]|[0-9]{4}-[0-9]{1,2}-[0-9]{1,2}|[0-9]{1,2}/[0-9]{1,2}|[0-9]{1,2}[日号])`
	periodPattern = `(?:凌晨|早上|上午|中午|下午|傍晚|晚上|白天)`
	clockPattern  = `(?:(?:[01]?[0-9]|2[0-3])[:：][0-5][0-9]|[0-9零一二两三四五六七八九十]{1,3}点(?:半|[0-9零一二三四五六七八九十]{1,3}分)?)`
)

var (
	appointmentDate   = regexp.MustCompile(datePattern)
	appointmentClock  = regexp.MustCompile(clockPattern)
	appointmentPeriod = regexp.MustCompile("^" + periodPattern)
	dayOfMonth        = regexp.MustCompile(`([0-9]{1,2})[日号]$`)
	appointmentTime   = regexp.MustCompile(`(?:` + periodPattern + `[ \t]*(?:` + clockPattern + `)?|` + clockPattern +
		`)(?:[ \t]*(?:到|至|[-—～~])[ \t]*(?:` + periodPattern + `[ \t]*)?` + clockPattern + `)?(?:以前|之前|以后|之后|左右|前|后)?`)
	appointmentChange   = regexp.MustCompile(`(?:改|换|挪)(?:成|到|为)?[ \t]*(?:` + datePattern + `|` + periodPattern + `|` + clockPattern + `)`)
	noBooking           = regexp.MustCompile(`(?:别|不要|不用|不想|不需要|不必|先不|暂不|暂时不|不)(?:再|着急|急着)?(?:给我|帮我|替我)?(?:排档|排期|安排档期|排时间|留档|留位(?:置)?|占位|占档|锁|下单|预[约订定]|约拍|约了|订|定(?:了|下|档|时间|位置|哈|$))`)
	noAvailabilityCheck = regexp.MustCompile(`(?:别|不要|不用|不想|不需要|不必|先不|暂不|暂时不)(?:再)?(?:给我|帮我|替我)?(?:查|看|问|提)(?:一下)?(?:档期|时间|预约)`)
	shootBeforeDeadline = regexp.MustCompile(`(拍摄|拍完|拍照|拍)[ \t]*(` + datePattern + `)`)
	oneOClock           = regexp.MustCompile(`(?:^|` + datePattern + `|` + periodPattern + `|约|到|那|改|成|是|为|就|从|在|换|挪|十)[ \t]*一点`)
	deliveryDate        = regexp.MustCompile(`(?:` + datePattern + `|` + periodPattern + `|` + clockPattern + `)(?:` + periodPattern + `)?(?:` + clockPattern + `)?(?:之?前|就|能|要|得|才|只要|先|能不能|想|需要|可以|必须)*(?:发|用|交|拿|收|出片|(?:给|挑|选).{0,3}张|选片|挑片|上线)`)
	questionForms       = strings.NewReplacer("能不能", "", "可不可以", "", "方不方便", "")
	appointmentTerms    = strings.NewReplacer("下午茶", "", "预约记录", "", "预约须知", "", "预约规则", "", "存档期限", "")
)

// Appointment keeps the pieces of a requested time separate so a date-only
// question can continue without asking for the date again. It is not a booking.
type Appointment struct {
	Date, Time string
	Multiple   bool
}

// StopsBooking is independent of availability. Someone can ask to check a
// time while declining to have it held.
func StopsBooking(text string) bool {
	for _, clause := range splitClauses(text) {
		if declinesBooking(strings.TrimSpace(clause)) {
			return true
		}
	}
	return false
}

func declinesBooking(clause string) bool {
	return noBooking.MatchString(clause) || noAvailabilityCheck.MatchString(clause) ||
		includes(clause, "只查不订", "只查不定", "只查档期", "先不约", "暂时不约")
}

func splitClauses(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool {
		return strings.ContainsRune("，,。；;？?！!\n", r)
	})
}

// Both the intent check and the time extractor must ignore deadlines and
// unrelated commitments. A date can belong to the shoot or to the first post.
func appointmentText(text string) string {
	text = appointmentTerms.Replace(text)
	text = shootBeforeDeadline.ReplaceAllString(text, "$1，$2")
	var result []string
	for _, clause := range splitClauses(text) {
		clause = strings.TrimSpace(clause)
		if includes(clause, "太阳", "阳光", "光线", "逆光", "束光", "晚霞", "色调") &&
			!includes(clause, "有档", "预约", "约在", "有空", "档期", "几点") && !appointmentDate.MatchString(clause) {
			continue
		}
		// “拍自然一点” is a style preference, not a request for 1 o'clock.
		if strings.Contains(clause, "一点") && !oneOClock.MatchString(clause) {
			clause = strings.ReplaceAll(clause, "一点", "")
		}
		if noAvailabilityCheck.MatchString(clause) ||
			includes(clause, "有空了再问", "有空再说", "有空再约", "等有空了", "等我有空") ||
			declinesBooking(clause) && !includes(clause, "有空", "有档", "查", "有没有档", "有位置", "有名额", "还有位") {
			continue
		}
		if includes(clause, "不是约", "不是预约", "不赶趟", "来不及", "赶不上") && !appointmentChange.MatchString(clause) {
			continue
		}
		if includes(clause, "开会", "上课", "上班", "演出在", "演出是", "是我拍的时间", "开播", "出炉", "出锅", "到货", "上架", "发售") &&
			!includes(clause, "能约", "约拍", "有档", "有空", "改到", "改成", "跟拍", "能拍", "拍摄", "拍照") {
			continue
		}
		if !includes(clause, "档期", "有空", "能约", "约拍", "预约", "能拍吗", "想拍", "要拍") &&
			(deliveryDate.MatchString(clause) || includes(clause, "交片", "交付", "出片", "拿到", "交照片", "精修", "能发的", "发朋友圈", "发小红书")) {
			continue
		}
		result = append(result, clause)
	}
	return strings.Join(result, "，")
}

func AppointmentFrom(text string) Appointment {
	return parseAppointment(appointmentText(text))
}

func parseAppointment(text string) Appointment {
	// In an explicit change request, times before the move describe the old
	// booking. A subsequent alternative is still part of the new request.
	if change := appointmentChange.FindStringIndex(text); change != nil {
		text = text[change[0]:]
	}
	var out Appointment
	for _, clause := range splitClauses(text) {
		if includes(questionForms.Replace(clause), "不行", "不方便", "不能", "不可以", "不想", "没空", "没时间", "不确定", "不一定", "以外",
			"原本约", "原先约", "之前约", "已经约") {
			continue
		}
		for _, date := range appointmentDate.FindAllString(clause, -1) {
			out.Multiple = out.Multiple || out.Date != "" && out.Date != date
			out.Date = date
		}
		clause = appointmentDate.ReplaceAllString(clause, " ")
		for _, period := range appointmentTime.FindAllString(clause, -1) {
			period = strings.TrimSpace(period)
			out.Multiple = out.Multiple || out.Time != "" && out.Time != period
			out.Time = period
		}
	}
	return out
}

func (a Appointment) Window() string {
	if a.Multiple {
		return ""
	}
	if a.Time != "" && strings.ContainsAny(a.Date, "-/") {
		return a.Date + " " + a.Time
	}
	return a.Date + a.Time
}

// FollowUp asks only for the part of the requested time still needed for a check.
func (a Appointment) FollowUp() string {
	switch {
	case a.Multiple:
		return "这几个时间，想先查哪一个？"
	case a.Date == "" && a.Time == "":
		return "你想约哪天、大概几点？"
	case a.Date == "":
		return "具体日期是哪天？"
	case strings.HasSuffix(a.Date, "周末"):
		week := strings.TrimSuffix(a.Date, "周末")
		return week + "周六还是周日更方便？"
	case !appointmentClock.MatchString(a.Time):
		return "你方便几点开始？"
	default:
		return ""
	}
}

func (a Appointment) PendingReply(next string) string {
	window, ask := a.Window(), a.FollowUp()
	if window == "" {
		return next + ask
	}
	if ask == "" {
		return window + "，" + next
	}
	if strings.HasSuffix(a.Date, "周末") {
		window = a.Time
	}
	if window != "" {
		ask = window + "，" + ask
	}
	if strings.Contains(next, "原预约") {
		return next + ask
	}
	return ask
}

func Reschedules(text string) bool {
	return isReschedule(appointmentText(text))
}

func isReschedule(text string) bool {
	return includes(text, "改期", "改约", "改到", "改时间", "改日期", "延期", "换时间", "换个时间", "挪到") || appointmentChange.MatchString(text)
}

// ChangesInquiryTime applies only before a booking exists. Callers must
// also check the recorded appointment status before omitting change policies.
func ChangesInquiryTime(text string) bool {
	return appointmentChange.MatchString(appointmentText(text)) &&
		!includes(text, "原先约", "原本约", "之前约", "已约", "已经约", "约了", "约在", "约好", "预约的", "预约过", "订单", "已订", "订了", "订好", "已定", "定了", "定好", "误订", "改期", "改约", "定金", "订金")
}

func AsksForAppointment(text string) bool {
	text = appointmentText(text)
	if isReschedule(text) || includes(text, "档期", "有档没", "有档吗", "有空", "能约拍", "想约拍", "约吗", "预约", "有时间吗",
		"有名额", "还有位置", "还有位", "有位置吗", "可以约", "能排吗", "还能排", "可约", "有没有空", "有空档", "只查不订") {
		return true
	}
	// A concise time answer may be a reply to the preceding question. Extra
	// wording has to express availability, so a delivery deadline stays distinct.
	request := parseAppointment(text)
	if (request.Window() != "" || request.Multiple) && includes(text, "能拍吗", "能不能拍", "能安排", "想约", "是约", "想拍", "要拍", "拍摄", "拍照") {
		return true
	}
	rest := strings.TrimSpace(appointmentTime.ReplaceAllString(appointmentDate.ReplaceAllString(text, ""), ""))
	rest = strings.Trim(rest, " ，,。；;？！?!")
	switch rest {
	case "", "都可以", "可以", "都行", "有时间", "方便", "能拍", "可以拍", "拍", "我拍":
		return request.Window() != ""
	default:
		return includes(text, "都可以", "都方便", "都行") && (request.Multiple || request.Window() != "")
	}
}

func ContinuesAppointment(text string) bool {
	text = appointmentText(text)
	if !appointmentClock.MatchString(text) {
		return false
	}
	// A short time answer can complete the previous date, even when followed
	// by separate delivery conditions. Only inherit from an actual slot inquiry.
	if first, _, _ := strings.Cut(text, "，"); appointmentTime.MatchString(first) {
		switch strings.TrimSpace(appointmentTime.ReplaceAllString(first, "")) {
		case "", "可以", "行", "可以吗", "都行", "没问题", "方便", "就行", "那", "那吧", "吧", "就吧", "那就吧":
			return true
		}
	}
	return appointmentChange.MatchString(text) || includes(text, "日期还是", "时间还是", "同一天", "同天", "同一天下") ||
		strings.HasPrefix(strings.TrimSpace(text), "那") && includes(text, "呢", "可以吗", "行吗")
}

func (a Appointment) WithPrevious(previous Appointment) Appointment {
	if a.Multiple || previous.Multiple || a.Time == "" || previous.Date == "" {
		return a
	}
	day := dayOfMonth.FindStringSubmatch(a.Date)
	previousDay := dayOfMonth.FindStringSubmatch(previous.Date)
	sameDate := a.Date == "" || a.Date == previous.Date || a.Date == dayOfMonth.FindString(a.Date) &&
		len(day) > 0 && len(previousDay) > 0 && day[1] == previousDay[1]
	if sameDate {
		a.Date = previous.Date
		if !appointmentPeriod.MatchString(a.Time) && !strings.ContainsAny(a.Time, ":：") {
			a.Time = appointmentPeriod.FindString(previous.Time) + a.Time
		}
	}
	return a
}

func includes(text string, terms ...string) bool {
	for _, term := range terms {
		if strings.Contains(text, term) {
			return true
		}
	}
	return false
}
