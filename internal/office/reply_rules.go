package office

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"pet-grooming-agent/internal/knowledge"
	"pet-grooming-agent/internal/reception"
)

type replyReference struct {
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	Filename string `json:"filename,omitempty"`
	Sheet    string `json:"sheet,omitempty"`
	Line     int    `json:"line,omitempty"`
	Page     int    `json:"page,omitempty"`
	Version  int    `json:"version,omitempty"`
	FactID   string `json:"fact_id,omitempty"`
	RecordID string `json:"record_id,omitempty"`
}

type replyBasis struct {
	generalCreative   bool
	Reply             string           `json:"reply"`
	Route             string           `json:"route"`
	MissingFields     []string         `json:"missing_fields"`
	References        []replyReference `json:"references"`
	AppointmentStatus string           `json:"appointment_status"`
}

type replyBuilder struct {
	basis replyBasis
	lines []string
}

func (b *replyBuilder) require(field, route, sentence string) {
	b.lines = append(b.lines, sentence)
	if !slices.Contains(b.basis.MissingFields, field) {
		b.basis.MissingFields = append(b.basis.MissingFields, field)
	}
	order := map[string]int{"ready": 0, "confirm_slot": 1, "need_info": 2, "handoff": 3}
	if order[route] > order[b.basis.Route] {
		b.basis.Route = route
	}
}

func (b *replyBuilder) pending(field string) {
	if !slices.Contains(b.basis.MissingFields, field) {
		b.basis.MissingFields = append(b.basis.MissingFields, field)
	}
	if b.basis.Route == "ready" {
		b.basis.Route = "confirm_slot"
	}
}

func (b *replyBuilder) cite(fact knowledge.Fact) {
	reference := replyReference{
		Kind: fact.Kind, Title: fact.Title, Filename: fact.Filename, Version: fact.Version, FactID: fact.ID,
		Page: fact.Page,
	}
	if reference.Page == 0 {
		reference.Sheet, reference.Line = fact.Sheet, fact.Line
	}
	b.basis.References = append(b.basis.References, reference)
}

func includesAny(text string, terms ...string) bool {
	for _, term := range terms {
		if strings.Contains(text, term) {
			return true
		}
	}
	return false
}

// Only complete acknowledgements can be set aside. A question mark or any
// unrecognized words keep the message eligible for follow-up.
func isAcknowledgement(text string) bool {
	if strings.ContainsAny(text, "？?") {
		return false
	}
	phrases := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("，,。.!！、", r)
	})
	for _, phrase := range phrases {
		switch phrase {
		case "收到", "收到了", "好的", "好嘞", "谢谢", "谢谢你", "多谢", "明白了", "了解了", "知道了", "辛苦了",
			"谢啦", "谢了", "谢谢啦", "收到啦", "好的谢谢", "收到谢谢", "ok", "okay", "thanks":
		default:
			return false
		}
	}
	return len(phrases) > 0
}

func replyCanUseRulesOnly(text string) bool {
	route, _ := directConversationReply(text)
	if route != "" || isAcknowledgement(text) || reception.RequiresHuman(text) || reception.StopsContact(text) {
		return true
	}
	switch strings.TrimRight(strings.TrimSpace(text), "？?。.!！") {
	case "你好", "您好", "在吗", "多少钱", "怎么收费", "请问怎么收费", "有档期吗", "周末有空吗",
		"原片怎么给", "原片怎么发", "原片怎么交付", "原片给吗", "会给原片吗", "底片怎么给", "请问原片怎么给":
		return true
	default:
		return false
	}
}

func makeReply(lead Lead, facts []knowledge.Fact, latestCustomerReply string) replyBasis {
	return conversationReply(lead, facts, latestCustomerReply, nil, false)
}

func conversationReply(lead Lead, facts []knowledge.Fact, latestCustomerReply string, history []string, rawFilesHint bool) replyBasis {
	b := replyBuilder{basis: replyBasis{
		Route: "ready", MissingFields: []string{}, References: []replyReference{},
		AppointmentStatus: lead.AppointmentStatus,
	}}
	preferredTime := strings.TrimSpace(lead.PreferredTime)
	inquiry := strings.ToLower(strings.TrimSpace(lead.Scenario + "\n" + lead.Goal))
	if latestCustomerReply != "" {
		inquiry = strings.ToLower(strings.TrimSpace(latestCustomerReply))
		preferredTime = ""
	}
	if reception.StopsContact(inquiry) {
		b.basis.Route = "no_reply"
		return b.basis
	}
	if reception.RequiresHuman(inquiry) {
		b.basis.Route = "handoff"
		b.basis.Reply = "我先请负责人核实这件事。"
		if includesAny(inquiry, "退款", "退钱", "退定金", "退订金", "退押金") {
			b.basis.Reply = "这笔款项我先请负责人核实。"
		}
		return b.basis
	}
	if preferredTime == "" && isAcknowledgement(inquiry) {
		b.basis.Route = "no_reply"
		return b.basis
	}
	if route, text := directConversationReply(inquiry); route != "" {
		b.basis.Route, b.basis.Reply = route, text
		if lead.Status == "handoff" || lead.Status == "closed" {
			b.basis.Route = "handoff"
		}
		return b.basis
	}
	if latestCustomerReply != "" && len(history) == 0 {
		history = []string{lead.Scenario}
	}
	previous := ""
	if len(history) > 0 {
		previous = history[len(history)-1]
	}
	continuesAppointment := latestCustomerReply != "" && reception.ContinuesAppointment(inquiry) &&
		(reception.AsksForAppointment(previous) || reception.ContinuesAppointment(previous))
	askedSlot := preferredTime != "" || continuesAppointment || reception.AsksForAppointment(inquiry)
	photo := reception.PhotoConsultation(inquiry, history)
	b.basis.generalCreative = photo.General && len(photo.Lines) == 1 && photo.Policy == ""
	if len(photo.Lines) > 0 {
		b.lines = append(b.lines, strings.Join(photo.Lines, ""))
	}
	if photo.Delivery {
		b.pending("delivery")
	}
	if photo.Budget || photo.CheckPackage {
		b.pending("package_applicability")
	}
	if photo.Policy != "" {
		if len(matchingFacts(facts, "policy", photo.Policy, "")) > 0 {
			b.addPolicy(photo.Policy, "这项约定有不同版本，需要先核对。", facts)
		} else {
			b.lines = append(b.lines, photo.PolicyFallback)
			b.pending(photo.Policy)
		}
	}
	var policyKeys []string
	if preferredTime == "" {
		policyKeys = reception.PolicyKeys(inquiry, facts)
		if photo.Policy == "" || !slices.Contains(policyKeys, photo.Policy) {
			b.addFAQ(policyKeys, facts)
		}
		if len(policyKeys) > 0 && (!askedSlot || b.basis.Route == "handoff") {
			return b.finish(lead)
		}
	}
	changeRequested := reception.Reschedules(inquiry) && !(lead.AppointmentStatus == "none" && reception.ChangesInquiryTime(inquiry))
	knownNeed := len(b.lines) > 0
	if len(policyKeys) == 0 && reception.AsksPrice(inquiry) && !photo.Budget && photo.Policy == "" || hasNamedPackage(inquiry, facts) {
		timeContext := preferredTime
		if timeContext == "" {
			timeContext = inquiry
		}
		weekend := includesAny(timeContext, "周末", "周六", "周日", "星期六", "星期日", "星期天", "礼拜六", "礼拜日", "礼拜天")
		b.addPackages(inquiry, facts, weekend)
		knownNeed = true
	}
	if !slices.Contains(policyKeys, "raw-photos") && (reception.AsksAboutRawFiles(inquiry) ||
		rawFilesHint && len(matchingFacts(facts, "policy", "raw-photos", "")) == 1) {
		b.addPolicy("raw-photos", "原片交付规则待本人核实。", facts)
		knownNeed = true
	}
	if changeRequested && !slices.Contains(policyKeys, "reschedule") {
		b.addPolicy("reschedule", "改期规则我先请负责人核对。", facts)
		knownNeed = true
	}
	if reception.AsksDeliveryTime(inquiry) && !photo.Delivery {
		b.require("delivery", "handoff", "成片什么时候能拿到，我先请负责人核对这次的交付时间。")
		knownNeed = true
	}
	if askedSlot && photo.Delivery && includesAny(inquiry, "你说", "不是约") && lead.AppointmentStatus == "none" {
		askedSlot = false
	}
	if askedSlot || lead.AppointmentStatus != "none" && !knownNeed {
		if preferredTime == "" && askedSlot {
			preferredTime = inquiry
		}
		requested := reception.AppointmentFrom(preferredTime)
		if continuesAppointment {
			requested = requested.WithPrevious(reception.AppointmentFrom(previous))
		}
		b.addAppointment(lead, requested, latestCustomerReply != "" && askedSlot)
		knownNeed = true
	}
	if !askedSlot && photo.Question != "" && (b.basis.Route == "ready" || b.basis.Route == "confirm_slot") {
		b.lines = append(b.lines, photo.Question)
	}
	if !knownNeed {
		b.require("service", "need_info", "您想先了解哪项服务？")
	}
	return b.finish(lead)
}

func (b *replyBuilder) finish(lead Lead) replyBasis {
	if lead.Status == "handoff" || lead.Status == "closed" {
		b.basis.Route = "handoff"
	}
	b.basis.Reply = strings.Join(b.lines, "\n")
	return b.basis
}

func hasNamedPackage(inquiry string, facts []knowledge.Fact) bool {
	for _, fact := range facts {
		if fact.Kind == "package" && reception.MentionsPackage(inquiry, fact.Title) {
			return true
		}
	}
	return false
}

func priceText(minor int64) string {
	result := strconv.FormatInt(minor/100, 10)
	if remainder := minor % 100; remainder != 0 {
		result = fmt.Sprintf("%s.%02d", result, remainder)
	}
	return result + " 元"
}

func (b *replyBuilder) addPackages(inquiry string, facts []knowledge.Fact, weekend bool) {
	choices := make([]knowledge.Fact, 0)
	for _, fact := range facts {
		if fact.Kind == "package" && reception.MentionsPackage(inquiry, fact.Title) {
			choices = append(choices, fact)
		}
	}
	if len(choices) == 0 {
		b.require("package", "need_info", "您想核对哪项服务或套餐的价格？")
		return
	}
	seen := make(map[string]bool)
	needsPackageConfirmation := false
	weekdayOnWeekend := false
	for _, choice := range choices {
		if seen[choice.Key] || seen[choice.Title] {
			continue
		}
		seen[choice.Key], seen[choice.Title] = true, true
		matches := matchingFacts(facts, "package", choice.Key, choice.Title)
		if len(matches) > 1 || choice.Applicability == "" || reception.RestrictedRequest(choice.Title+" "+choice.Applicability) {
			b.require(choice.Key, "handoff", "这个套餐的价格和适用范围，我先请负责人核对。")
			for _, fact := range matches {
				b.cite(fact)
			}
			continue
		}
		if weekend && includesAny(choice.Applicability, "工作日下午", "仅工作日", "限工作日") {
			b.lines = append(b.lines, fmt.Sprintf("%s工作日参考价是 %s（%s）。", choice.Title, priceText(choice.PriceMinor), choice.Applicability))
			weekdayOnWeekend = true
		} else {
			b.lines = append(b.lines, fmt.Sprintf("%s参考价是 %s（%s）。", choice.Title, priceText(choice.PriceMinor), choice.Applicability))
		}
		needsPackageConfirmation = true
		b.cite(choice)
	}
	if needsPackageConfirmation {
		message := "我再帮您确认这次是否适用和实际报价。"
		if weekdayOnWeekend {
			message = "周末能不能用这个套餐、具体多少钱，我再帮您确认。"
		}
		b.require("package_applicability", "confirm_slot", message)
	}
}

func (b *replyBuilder) addPolicy(key, missing string, facts []knowledge.Fact) {
	matches := matchingFacts(facts, "policy", key, "")
	switch len(matches) {
	case 1:
		fact := matches[0]
		if reception.RestrictedRequest(fact.Title + " " + fact.Text) {
			b.require(key, "handoff", "这项资料需要经营者核对后回复。")
			b.cite(fact)
			return
		}
		b.lines = append(b.lines, fact.Title+"："+fact.Text)
		b.cite(fact)
	default:
		b.require(key, "handoff", missing)
		for _, fact := range matches {
			b.cite(fact)
		}
	}
}

func matchingFacts(facts []knowledge.Fact, kind, key, title string) []knowledge.Fact {
	result := []knowledge.Fact{}
	// Retain one representative per distinct value. Duplicate exports of the
	// same approved rule do not create a false conflict.
	seen := make(map[struct {
		title, body, applicability string
		price                      int64
	}]bool)
	for _, fact := range facts {
		if fact.Kind != kind || (fact.Key != key && (title == "" || fact.Title != title)) {
			continue
		}
		value := struct {
			title, body, applicability string
			price                      int64
		}{fact.Title, fact.Text, fact.Applicability, fact.PriceMinor}
		if !seen[value] {
			seen[value] = true
			result = append(result, fact)
		}
	}
	return result
}

func (b *replyBuilder) addAppointment(lead Lead, requested reception.Appointment, awaitNewSlot bool) {
	if lead.AppointmentStatus == "scheduled" && lead.Status == "scheduled" && lead.ScheduledAt != nil {
		zone := time.FixedZone("UTC+08:00", 8*3600)
		b.lines = append(b.lines, "按当前预约记录，已确认至 "+lead.ScheduledAt.In(zone).Format("2006-01-02 15:04")+"（北京时间）。")
		b.basis.References = append(b.basis.References, replyReference{Kind: "appointment", Title: "工作台预约记录", RecordID: lead.ID})
		if awaitNewSlot {
			b.require("availability", "confirm_slot", requested.PendingReply("这个新时段还没确认，原预约不变。"))
		}
		return
	}
	if lead.AppointmentStatus == "completed" || lead.AppointmentStatus == "cancelled" {
		word := "已完成"
		if lead.AppointmentStatus == "cancelled" {
			word = "已取消"
		}
		b.lines = append(b.lines, "当前预约记录为"+word+"。")
		b.basis.References = append(b.basis.References, replyReference{Kind: "appointment", Title: "工作台预约记录", RecordID: lead.ID})
	}
	if lead.AppointmentStatus != "completed" {
		message := "档期还没定。"
		if requested.Window() != "" {
			message = "这段时间还没确定能不能约。"
		}
		b.require("availability", "confirm_slot", requested.PendingReply(message))
	}
}

func sameReplyBasis(a, b replyBasis) bool {
	return a.Reply == b.Reply && a.Route == b.Route && a.AppointmentStatus == b.AppointmentStatus &&
		slices.Equal(a.MissingFields, b.MissingFields) && slices.Equal(a.References, b.References)
}
