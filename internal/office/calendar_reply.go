package office

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"pet-grooming-agent/internal/reception"
)

const calendarExplicitDate = `([0-9]{4})(?:-|年)([0-9]{1,2})(?:-|月)([0-9]{1,2})[日号]?\s*` +
	`(早上|上午|中午|下午|傍晚|晚上)?\s*([0-9]{1,2})(?:[:：]([0-9]{2})|点(?:([0-9]{1,2})分|(半))?)`

var calendarOneSlot = regexp.MustCompile(`^(?:(?:你好|您好)[，,！!\s]*)?` +
	`(?:请问|想问|想约|想预约|可以约|可否约|能约|想改到|可以改到|我想约|我想预约)?\s*` +
	calendarExplicitDate + `\s*(?:有空吗|有档期吗|能约吗|能拍吗|方便吗|可以吗|行吗|可不可以|能不能|能安排吗|有没有档期|还能约吗)?[？?。！!\s]*$`)

var outsideCalendarTimeZone = regexp.MustCompile(`(?i)(?:[0-9]T[0-9]|[0-9][:：][0-9]{2}(?:[:：Z]|[+-][0-9]{2}:)|UTC|GMT|时区|当地时间|美东|美西)`)

// Only one absolute, specific request may use the calendar. Other time
// expressions, including ranges, alternatives and relative dates, need review.
func requestedCalendarStart(text string) (time.Time, bool) {
	match := calendarOneSlot.FindStringSubmatch(strings.TrimSpace(text))
	if len(match) == 0 {
		return time.Time{}, false
	}
	year, _ := strconv.Atoi(match[1])
	month, _ := strconv.Atoi(match[2])
	day, _ := strconv.Atoi(match[3])
	hour, _ := strconv.Atoi(match[5])
	minute, _ := strconv.Atoi(match[6] + match[7])
	if match[8] != "" {
		minute = 30
	}
	switch match[4] {
	case "中午", "下午", "傍晚", "晚上":
		if hour == 0 {
			return time.Time{}, false
		}
		if hour < 12 {
			hour += 12
		}
	case "早上", "上午":
		if hour >= 12 {
			return time.Time{}, false
		}
	default:
		if match[6] == "" && hour < 13 {
			return time.Time{}, false
		}
	}
	if year < 2000 || year > 2200 || month < 1 || month > 12 || day < 1 || hour > 23 || minute > 59 {
		return time.Time{}, false
	}
	start := time.Date(year, time.Month(month), day, hour, minute, 0, 0, calendarZone)
	return start, start.Day() == day
}

func addCalendarEvidence(ctx context.Context, tx pgx.Tx, lead Lead, latest string, basis *replyBasis) error {
	if lead.IsTest || basis.Route == "handoff" || !slices.Contains(basis.MissingFields, "availability") {
		return nil
	}
	if latest == "" {
		latest = lead.PreferredTime
	}
	if latest == "" {
		latest = lead.Scenario
	}
	start, ok := contextualCalendarStart(latest)
	if !ok {
		return nil
	}
	end := start.Add(time.Duration(lead.Duration) * time.Minute)
	manual, err := manualCalendarOverlap(ctx, tx, start, end)
	if err != nil {
		return err
	}
	var busy bool
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM office_leads WHERE id<>$1 AND NOT is_test
		AND appointment_status='scheduled' AND scheduled_at >= $2::timestamptz - interval '8 hours'
		AND scheduled_at < $3 AND scheduled_at + duration * interval '1 minute' > $2)`, lead.ID, start, end).Scan(&busy)
	if err != nil {
		return err
	}
	if manual || busy {
		basis.Reply += "\n" + start.Format("2006-01-02 15:04") + "（北京时间）与当前日程有冲突，可以再发一个备选时段吗？"
		basis.References = append(basis.References, replyReference{Kind: "calendar", Title: "工作台日程占用记录"})
	}
	return nil
}

func contextualCalendarStart(text string) (time.Time, bool) {
	start, ok := requestedCalendarStart(text)
	if ok || !reception.AsksForAppointment(text) || outsideCalendarTimeZone.MatchString(text) {
		return start, ok
	}
	requested := reception.AppointmentFrom(text)
	return requestedCalendarStart(requested.Window())
}
