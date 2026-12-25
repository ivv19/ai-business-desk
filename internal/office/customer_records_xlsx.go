package office

import (
	"bytes"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/xuri/excelize/v2"
)

const customerSheetName = "客户档案"

var customerExportColumns = []struct {
	name  string
	width float64
}{
	{"客户称呼或联系方式", 27},
	{"来源", 17},
	{"跟进进度", 16},
	{"优先级", 13},
	{"会话情况", 20},
	{"优先处理原因", 23},
	{"客户情况", 46},
	{"客户目标", 38},
	{"负责人", 16},
	{"预约状态", 14},
	{"预约时间（北京时间）", 24},
	{"最近更新（北京时间）", 24},
	{"测试记录", 13},
	{"档案编号", 37},
	{"预约意向", 16},
	{"预约意向依据", 36},
	{"客户偏好", 28},
	{"偏好依据", 36},
	{"沟通偏好", 18},
	{"沟通偏好依据", 36},
	{"交付后再约意向", 21},
	{"再约意向依据", 36},
}

var customerExportSource = map[string]string{
	"unknown": "未知", "web": "服务页咨询", "website": "服务页咨询", "douyin": "抖音", "xiaohongshu": "小红书",
	"wechat": "微信", "wechat_video": "微信视频号", "qq": "QQ", "referral": "转介绍", "ai": "AI 引荐", "other": "其他",
	"search": "自然搜索", "manual": "手工录入", "invite": "团队邀请", "content": "运营内容",
}

var customerExportStatus = map[string]string{
	"new": "待处理", "needs_info": "待补充", "qualified": "有效咨询", "handoff": "待人工",
	"scheduled": "已预约", "cancelled": "已取消", "completed": "已交付", "closed": "已结束",
}

var customerExportInbox = map[string]string{
	"new_message": "待回复", "pending_review": "草稿待确认", "approved_unsent": "待发送", "handoff": "需要人工接管",
	"operator_sent": "已由人工回复", "agent_sent": "助手已回复", "wechat_accepted": "平台已接收",
	"wechat_failed": "发送失败", "wechat_uncertain": "发送结果待核实", "wechat_cancelled": "发送已取消",
	"acknowledged": "可暂不回复", "do_not_contact": "停止联系", "closed": "已结束",
}

var customerExportPriority = map[string]string{"urgent": "紧急", "high": "优先", "normal": "普通"}

var customerExportPriorityReason = map[string]string{
	"customer_dispute": "客户明确提到退款或投诉", "handoff": "需要人工接管", "send_failed": "消息发送失败",
	"send_uncertain": "发送结果待核实", "send_cancelled": "消息发送已取消", "approved_unsent": "回复已确认待发送",
}

var customerExportAppointment = map[string]string{"none": "未预约", "scheduled": "已预约", "cancelled": "已取消", "completed": "已完成"}

var customerExportIntent = map[string]string{
	"": "暂无依据", customerIntentUnknown: "暂无依据", customerIntentRequested: "明确想约",
	customerIntentUndecided: "还在考虑", customerIntentDeclined: "明确暂不约",
}

func customerExportRebookingLabel(intent string) string {
	if intent == customerIntentRequested {
		return "明确想复约"
	}
	return customerExportLabel(customerExportIntent, intent)
}

func customerEvidenceText(e *customerEvidence) string {
	if e == nil {
		return ""
	}
	return e.Text
}

func customerExportLabel(labels map[string]string, value string) string {
	if label, ok := labels[value]; ok {
		return label
	}
	return value
}

func customerExportDate(t *time.Time, style int) excelize.Cell {
	if t == nil || t.IsZero() {
		return excelize.Cell{}
	}
	local := t.In(followupLocation)
	date := time.Date(local.Year(), local.Month(), local.Day(), local.Hour(), local.Minute(), local.Second(), 0, time.UTC)
	return excelize.Cell{StyleID: style, Value: date}
}

func customerWorkbook(records func(func(customerRecord) error) error) (*excelize.File, error) {
	book := excelize.NewFile()
	if err := fillCustomerWorkbook(book, records); err != nil {
		book.Close()
		return nil, err
	}
	return book, nil
}

func fillCustomerWorkbook(book *excelize.File, records func(func(customerRecord) error) error) error {
	if err := book.SetSheetName("Sheet1", customerSheetName); err != nil {
		return err
	}
	headerStyle, err := book.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Family: "Microsoft YaHei", Bold: true, Size: 11, Color: "FFFFFF"},
		Fill:      excelize.Fill{Type: "pattern", Color: []string{"203651"}, Pattern: 1},
		Alignment: &excelize.Alignment{Vertical: "center"},
	})
	if err != nil {
		return err
	}
	textStyle, err := book.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Family: "Microsoft YaHei", Size: 10, Color: "21334A"},
		Alignment: &excelize.Alignment{Vertical: "center", WrapText: true},
	})
	if err != nil {
		return err
	}
	dateFormat := "yyyy-mm-dd hh:mm"
	dateStyle, err := book.NewStyle(&excelize.Style{
		Font:         &excelize.Font{Family: "Microsoft YaHei", Size: 10, Color: "21334A"},
		Alignment:    &excelize.Alignment{Vertical: "center"},
		CustomNumFmt: &dateFormat,
	})
	if err != nil {
		return err
	}
	stream, err := book.NewStreamWriter(customerSheetName)
	if err != nil {
		return err
	}
	if err := stream.SetPanes(&excelize.Panes{Freeze: true, XSplit: 1, YSplit: 1, TopLeftCell: "B2", ActivePane: "bottomRight"}); err != nil {
		return err
	}
	header := make([]any, len(customerExportColumns))
	for i, column := range customerExportColumns {
		header[i] = excelize.Cell{StyleID: headerStyle, Value: column.name}
		if err := stream.SetColWidth(i+1, i+1, column.width); err != nil {
			return err
		}
	}
	if err := stream.SetRow("A1", header, excelize.RowOpts{Height: 28}); err != nil {
		return err
	}
	row := 1
	if err := records(func(r customerRecord) error {
		row++
		if row > 1_048_576 {
			return badInput("记录超过 Excel 单页上限，请按跟进进度或渠道筛选后再导出。")
		}
		test := "否"
		if r.IsTest {
			test = "是"
		}
		texts := []string{r.Contact, customerExportLabel(customerExportSource, r.Source), customerExportLabel(customerExportStatus, r.Status),
			customerExportLabel(customerExportPriority, r.Priority), customerExportLabel(customerExportInbox, r.InboxReason),
			customerExportLabel(customerExportPriorityReason, r.PriorityReason), r.Scenario, r.Goal, r.Owner,
			customerExportLabel(customerExportAppointment, r.AppointmentStatus)}
		cells := make([]any, 0, len(customerExportColumns))
		for _, value := range texts {
			cells = append(cells, excelize.Cell{StyleID: textStyle, Value: value})
		}
		cells = append(cells, customerExportDate(r.ScheduledAt, dateStyle), customerExportDate(&r.UpdatedAt, dateStyle),
			excelize.Cell{StyleID: textStyle, Value: test}, excelize.Cell{StyleID: textStyle, Value: r.ID})
		preferenceEvidence := make([]string, 0, len(r.PreferenceEvidence))
		for _, evidence := range r.PreferenceEvidence {
			preferenceEvidence = append(preferenceEvidence, evidence.Text)
		}
		for _, value := range []string{
			customerExportLabel(customerExportIntent, r.BookingIntent), customerEvidenceText(r.BookingIntentEvidence),
			strings.Join(r.Preferences, "、"), strings.Join(preferenceEvidence, "\n"),
			r.CommunicationPreference, customerEvidenceText(r.CommunicationPreferenceEvidence),
			customerExportRebookingLabel(r.RebookingIntent), customerEvidenceText(r.RebookingIntentEvidence),
		} {
			cells = append(cells, excelize.Cell{StyleID: textStyle, Value: value})
		}
		return stream.SetRow("A"+strconv.Itoa(row), cells)
	}); err != nil {
		return err
	}
	if row > 1 {
		end, err := excelize.CoordinatesToCellName(len(customerExportColumns), row)
		if err != nil {
			return err
		}
		if err := stream.AddTable(&excelize.Table{Range: "A1:" + end, Name: "CustomerRecords", StyleName: "TableStyleMedium2"}); err != nil {
			return err
		}
	}
	return stream.Flush()
}

func (a *App) exportCustomers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tx, err := a.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		respondError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	f, err := customerFiltersForRequest(ctx, tx, r.URL.Query())
	if err != nil {
		respondError(w, err)
		return
	}
	book, err := customerWorkbook(func(appendRecord func(customerRecord) error) error {
		return collectCustomerRecords(ctx, tx, f, appendRecord)
	})
	if err != nil {
		respondError(w, err)
		return
	}
	defer book.Close()
	if err := tx.Commit(ctx); err != nil {
		respondError(w, err)
		return
	}
	var file bytes.Buffer
	if err := book.Write(&file); err != nil {
		respondError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	name := "客户档案-" + time.Now().In(followupLocation).Format("2006-01-02") + ".xlsx"
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.Itoa(file.Len()))
	_, _ = file.WriteTo(w)
}
