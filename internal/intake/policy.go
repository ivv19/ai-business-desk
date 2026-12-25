package intake

import "strings"

const PolicyVersion = "intake-rules-v1"

// Input only carries facts needed for a recommendation. Free text is tested for
// presence and cannot cause a business action.
type Input struct {
	Status            string `json:"status,omitempty"`
	AppointmentStatus string `json:"appointment_status,omitempty"`
	PilotStatus       string `json:"pilot_status,omitempty"`
	Scenario          string `json:"scenario,omitempty"`
	Goal              string `json:"goal,omitempty"`
}

type Decision struct {
	PolicyVersion string   `json:"policy_version"`
	Route         string   `json:"route"`
	MissingFields []string `json:"missing_fields"`
	Message       string   `json:"message"`
}

func Suggest(input Input) Decision {
	const review = "请人工核对需求和服务范围，再决定下一步。"
	decision := func(route, message string, missing ...string) Decision {
		return Decision{
			PolicyVersion: PolicyVersion,
			Route:         route,
			MissingFields: append([]string{}, missing...),
			Message:       message,
		}
	}

	switch input.Status {
	case "", "new", "needs_info":
		if strings.TrimSpace(input.Scenario) == "" {
			return decision("ask_scene", "先问一个业务场景：客户通常从哪里来问，最容易漏在哪一步？", "scenario")
		}
		if strings.TrimSpace(input.Goal) == "" {
			return decision("ask_goal", "可先问：你最希望改善哪一步？", "goal")
		}
		return decision("review", review)
	case "qualified", "cancelled":
		return decision("confirm_slot", "先确认双方时段，再由接待人登记预约。")
	case "handoff":
		return decision("await_human", "等待人工接手。接待人补充判断后可恢复。")
	case "scheduled":
		// A stored conflict may indicate corrupted state. Avoid delivery advice
		// until an operator has checked it.
		if input.AppointmentStatus != "" && input.AppointmentStatus != "scheduled" {
			return decision("review", review)
		}
		return decision("deliver", "按约实际交付后，再回填交付记录。")
	case "completed":
		switch input.PilotStatus {
		case "", "none", "declined":
			return decision("offer_pilot", "诊断已交付。对方仍有意愿并明确同意时，可另行邀请试用。")
		case "invited":
			return decision("follow_pilot", "试用已邀请。等待对方明确答复，并由接待人记录。")
		case "accepted":
			return decision("follow_pilot", "对方已接受。核对是否已独立处理第一条真实咨询。")
		case "activated":
			return decision("follow_pilot", "试用已启用。可核对首条咨询与后续经营结果。")
		default:
			return decision("review", review)
		}
	case "closed":
		return decision("closed", "当前线索已结束。")
	default:
		return decision("review", review)
	}
}
