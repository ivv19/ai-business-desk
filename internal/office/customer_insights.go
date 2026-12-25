package office

import (
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	customerIntentUnknown   = "unknown"
	customerIntentRequested = "requested"
	customerIntentUndecided = "undecided"
	customerIntentDeclined  = "declined"
)

type customerEvidence struct {
	Text       string     `json:"text"`
	Source     string     `json:"source"`
	EventID    int64      `json:"event_id,omitempty"`
	OccurredAt *time.Time `json:"occurred_at,omitempty"`
}

type customerInsights struct {
	BookingIntent                   string             `json:"booking_intent"`
	BookingIntentEvidence           *customerEvidence  `json:"booking_intent_evidence"`
	Preferences                     []string           `json:"preferences"`
	PreferenceEvidence              []customerEvidence `json:"preference_evidence"`
	CommunicationPreference         string             `json:"communication_preference"`
	CommunicationPreferenceEvidence *customerEvidence  `json:"communication_preference_evidence"`
	RebookingIntent                 string             `json:"rebooking_intent"`
	RebookingIntentEvidence         *customerEvidence  `json:"rebooking_intent_evidence"`
}

var (
	customerBookingTopic  = regexp.MustCompile(`预约|约拍|约一下|约个|约同款|约一场|约时间|订位|订房|订桌|订档期|留档期|留个档期`)
	customerBookYes       = regexp.MustCompile(`(?:想|希望|打算|准备|决定|确定|要|先|直接|帮我|给我)(?:现在|先)?(?:预约|约拍|约个|约一|约一下|约同款|约时间|约你|订位|订桌|订房|订档期|留档期|留个档期|约(?:$|这|本|下|周|星期|礼拜|今|明|后|[0-9]))|(?:可以|能|怎么|如何|方便)(?:帮我)?(?:预约|约个|约拍|订位|订房|订桌)`)
	customerBookNo        = regexp.MustCompile(`(?:不想|不打算|不准备|不考虑|不[用要再]|暂时不|先不|不会|决定不)(?:再|继续|安排|给我)?(?:预约|约拍|约|订|下单)|取消(?:这次|本次|这个|我的|已确认的)?(?:预约|约拍|预订|订位|订房|安排)|不用给我(?:预约|约拍|订)`)
	customerBookMaybe     = regexp.MustCompile(`(?:预约|约拍|预订|订位|订房).{0,6}(?:还没决定|没有决定|还在考虑|不确定|再考虑|再想想|先了解|还没想好)|(?:还没决定|目前不确定|还不确定|暂时不确定|先考虑|还在考虑|再考虑一下|还没想好).{0,5}(?:约|订|档期)`)
	customerRebookTopic   = regexp.MustCompile(`(?:再|还想|以后|下次|下一次|改天|过段时间|下回).{0,6}(?:预约|约|预订|订位|订房|想拍|拍一套|拍一组)|(?:复约|再次预约|重新预约)`)
	customerRebookYes     = regexp.MustCompile(`(?:想|希望|准备|打算|要|决定).{0,3}(?:再|重新)(?:预约|约|订)|(?:下次|下一次|下回|以后|改天|过段时间).{0,6}(?:还想约|想约|再约|约你|约拍|再预约|想再拍)|(?:帮我|给我|想|希望)(?:复约|重新预约|再次预约)`)
	customerRebookNo      = regexp.MustCompile(`(?:不想|不打算|不准备|不考虑|不会|不[用要]|先不)(?:再|重新)(?:预约|约|订)|(?:以后|下次|下一次|下回).{0,3}(?:不想|不打算|不考虑|不会|不再|不)(?:再)?(?:预约|约|订)`)
	customerStopText      = regexp.MustCompile(`(?:请勿|不要|别|不用|停止)(?:再|继续)?(?:联系(?:我)?|跟我联系|给我发(?:消息|信息)?|跟我发(?:消息|信息)?|发消息给我)(?:了|啦)?$|(?:我不想|不希望)(?:再|继续)?收到.{0,5}(?:消息|跟进|联系)`)
	customerPastText      = regexp.MustCompile(`^(?:我)?(?:以前|此前|先前|原先|原本|当时|曾经|之前|过去|上次|起初|原来)(?:是|也|都|其实|已经|一直|本来|就是|有|曾|我)?(?:想|不想|不打算|准备|打算|希望|喜欢|偏好|决定|约|订|说|问|要|定|计划)`)
	customerDoubtText     = regexp.MustCompile(`(?:说过|说的是|你说|你们说|听说|朋友说|同事说|客户说|转述|引用|能否解释|不是不想|也不是不|不是说|不代表|不一定|如果想|假如|假设|要是想|是否要|是不是要)`)
	customerUnclearChoice = regexp.MustCompile(`要不要|不确定|还没想好|还没决定|还在考虑|先考虑|再考虑|再想想|不一定|是否要|是不是要|看情况`)
	customerPreference    = regexp.MustCompile(`(?:更喜欢|更偏好|更倾向|比较喜欢|希望风格|喜欢|偏好|倾向于|不喜欢|不接受|希望不要|想要).{1,32}`)
	customerTextPref      = regexp.MustCompile(`(?:请|只|想|可以|希望|愿意|偏好|习惯|最好|优先|尽量|麻烦|方便|用).{0,8}(?:文字沟通|文字联系|发文字|打字|文字消息|发消息|留言)|(?:文字沟通|文字联系|打字|发文字)(?:就好|就行|即可|更方便|为主)`)
	customerChatPref      = regexp.MustCompile(`(?:请|只|想|希望|倾向|习惯|最好|优先|尽量|麻烦|方便|用).{0,7}(?:微信|小红书|抖音|站内|邮件|短信)(?:发消息|联系我|联系|沟通|回复|私信|聊)|(?:微信|小红书|抖音|站内|邮件|短信)(?:联系|沟通|私信|回复|聊)(?:就好|就行|即可|为主|更方便)`)
	customerVoicePref     = regexp.MustCompile(`(?:请|只|想|希望|偏好|习惯|最好|优先|尽量|麻烦|方便|用).{0,7}(?:打电话|电话联系|电话沟通|语音沟通|发语音)|(?:电话联系|电话沟通|语音沟通)(?:就好|就行|即可|更方便|为主)`)
	customerNoCalls       = regexp.MustCompile(`(?:别|不要|不用|不方便|不希望|不想|不喜欢|无法|没法)(?:给我|给我打|接听|接|打|用)?(?:电话|语音)`)
	customerNoText        = regexp.MustCompile(`(?:别|不要|不用|不方便|不希望|不想|不喜欢)(?:用|发|打)?(?:文字沟通|文字联系|文字消息|打字|发文字)`)
	customerPrivateData   = regexp.MustCompile(`(?:\+?86[ -]?)?1[3-9][0-9]{9}|[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	customerClauseBreaks  = strings.NewReplacer("但是", "，", "不过", "，", "但现在", "，现在", "后来决定", "，后来决定")
)

func customerIntentOK(value string) bool {
	return value == "" || value == customerIntentUnknown || value == customerIntentRequested ||
		value == customerIntentUndecided || value == customerIntentDeclined
}

func customerClauses(text string) []string {
	text = customerClauseBreaks.Replace(text)
	return strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune("，,。；;\r\n！!？?", r) })
}

func currentCustomerClause(clause string) bool {
	return !customerPastText.MatchString(clause) && !customerDoubtText.MatchString(clause)
}

func customerBookingSignal(text string, rebooking bool) (string, string) {
	clauses := customerClauses(text)
	for i := len(clauses) - 1; i >= 0; i-- {
		clause := strings.TrimSpace(clauses[i])
		if !customerPastText.MatchString(clause) && customerUnclearChoice.MatchString(clause) {
			if rebooking && customerRebookTopic.MatchString(clause) {
				return customerIntentUnknown, clause
			}
			if !rebooking && customerBookingTopic.MatchString(clause) && !customerRebookTopic.MatchString(clause) {
				return customerIntentUndecided, clause
			}
		}
		if !currentCustomerClause(clause) {
			continue
		}
		if rebooking {
			switch {
			case customerRebookNo.MatchString(clause):
				return customerIntentDeclined, clause
			case customerRebookYes.MatchString(clause) && !customerBookMaybe.MatchString(clause):
				return customerIntentRequested, clause
			}
			continue
		}
		if customerRebookTopic.MatchString(clause) {
			continue
		}
		switch {
		case customerBookNo.MatchString(clause) && !includesAny(clause, "怎么取消", "如何取消", "如需取消", "如果取消", "可以取消吗", "能取消吗", "规则", "规定", "能不能取消", "能取消", "可以取消"):
			return customerIntentDeclined, clause
		case customerBookMaybe.MatchString(clause):
			return customerIntentUndecided, clause
		case customerBookYes.MatchString(clause) && !includesAny(clause, "不想", "不考虑", "不打算", "不需要", "不准备", "不用", "不要", "先不", "暂时不", "没想", "还没", "是否"):
			return customerIntentRequested, clause
		}
	}
	return customerIntentUnknown, ""
}

func customerPreferenceSignals(text string) []string {
	var result []string
	for _, raw := range customerClauses(text) {
		clause := strings.TrimSpace(raw)
		if !currentCustomerClause(clause) || customerBookingTopic.MatchString(clause) || customerRebookTopic.MatchString(clause) || customerStopText.MatchString(clause) ||
			detectCustomerCommunication(clause) != "" || includesAny(clause, "不确定", "还没", "没有偏好", "无所谓", "随便", "都可以") {
			continue
		}
		if match := customerPreference.FindString(clause); match != "" && !slices.Contains(result, match) {
			result = append(result, match)
		}
	}
	return result
}

func detectCustomerCommunication(clause string) string {
	if customerNoCalls.MatchString(clause) {
		return "不便电话或语音"
	}
	if customerNoText.MatchString(clause) {
		return "不便文字沟通"
	}
	if customerChatPref.MatchString(clause) {
		for _, channel := range []string{"微信", "小红书", "抖音", "站内", "邮件", "短信"} {
			if strings.Contains(clause, channel) {
				return channel + "沟通"
			}
		}
	}
	if customerTextPref.MatchString(clause) {
		return "文字沟通"
	}
	if customerVoicePref.MatchString(clause) {
		if strings.Contains(clause, "语音") {
			return "语音沟通"
		}
		return "电话沟通"
	}
	return ""
}

func evidenceExcerpt(e customerEvidence, text string) customerEvidence {
	text = customerPrivateData.ReplaceAllString(strings.TrimSpace(text), "[已省略]")
	if runes := []rune(text); len(runes) > 100 {
		text = string(runes[:100]) + "…"
	}
	e.Text = text
	return e
}

func inferCustomerInsights(scenario string, createdAt time.Time, deliveredAt *time.Time, messages []customerEvidence, stop *customerEvidence) customerInsights {
	insights := customerInsights{
		BookingIntent: customerIntentUnknown, RebookingIntent: customerIntentUnknown,
		Preferences: []string{}, PreferenceEvidence: []customerEvidence{},
	}
	if scenario != "" {
		messages = append(messages, customerEvidence{Text: scenario, Source: "inquiry", OccurredAt: &createdAt})
	}
	if stop == nil {
	searchStop:
		for _, message := range messages {
			for _, raw := range customerClauses(message.Text) {
				clause := strings.TrimSpace(raw)
				if currentCustomerClause(clause) && customerStopText.MatchString(clause) {
					found := evidenceExcerpt(message, clause)
					stop = &found
					break searchStop
				}
			}
		}
	}
	if stop != nil {
		found := evidenceExcerpt(*stop, stop.Text)
		insights.BookingIntent, insights.BookingIntentEvidence = customerIntentDeclined, &found
		insights.CommunicationPreference, insights.CommunicationPreferenceEvidence = "停止联系", &found
	}
	rebookingResolved := stop != nil
	for _, message := range messages {
		if insights.BookingIntent == customerIntentUnknown {
			if intent, phrase := customerBookingSignal(message.Text, false); intent != customerIntentUnknown {
				evidence := evidenceExcerpt(message, phrase)
				insights.BookingIntent, insights.BookingIntentEvidence = intent, &evidence
			}
		}
		if !rebookingResolved && deliveredAt != nil && message.Source == "customer_message" &&
			message.OccurredAt != nil && !message.OccurredAt.Before(*deliveredAt) {
			intent, phrase := customerBookingSignal(message.Text, true)
			if phrase != "" {
				rebookingResolved = true
				if intent != customerIntentUnknown {
					evidence := evidenceExcerpt(message, phrase)
					insights.RebookingIntent, insights.RebookingIntentEvidence = intent, &evidence
				}
			}
		}
		if len(insights.Preferences) == 0 {
			for _, preference := range customerPreferenceSignals(message.Text) {
				evidence := evidenceExcerpt(message, preference)
				insights.Preferences = append(insights.Preferences, evidence.Text)
				insights.PreferenceEvidence = append(insights.PreferenceEvidence, evidence)
			}
		}
		if insights.CommunicationPreference == "" {
			clauses := customerClauses(message.Text)
			for i := len(clauses) - 1; i >= 0; i-- {
				clause := strings.TrimSpace(clauses[i])
				if !currentCustomerClause(clause) {
					continue
				}
				if preference := detectCustomerCommunication(clause); preference != "" {
					evidence := evidenceExcerpt(message, clause)
					insights.CommunicationPreference, insights.CommunicationPreferenceEvidence = preference, &evidence
					break
				}
			}
		}
	}
	return insights
}
