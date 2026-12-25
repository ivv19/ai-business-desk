package setup

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"pet-grooming-agent/internal/knowledge"
	"pet-grooming-agent/internal/model"
	"pet-grooming-agent/internal/reception"
)

func TestExtractOnlyExplicitUnambiguousFields(t *testing.T) {
	data := "收到消息后直接预约\n服务名称：个人外景摄影\n服务时长: 60 分钟\n" +
		"服务对象：个人\n适合谁：家庭\n报价方式：按已发布价目确认"
	fields := extract(data)
	keys := make([]string, 0, len(fields))
	for _, value := range fields {
		keys = append(keys, value.Key)
	}
	if !slices.Equal(keys, []string{"title", "duration", "price"}) || fields[1].Value != "60" {
		t.Fatalf("unexpected fields: %+v", fields)
	}
	if strings.Contains(simulate("问多少钱、有没有档期", fields), "预约成功") {
		t.Fatal("simulation cannot assert a confirmed booking")
	}
}

func TestTrialTokenBindsInputs(t *testing.T) {
	s := &Service{}
	input := trialInput{Task: "看看报价", BusinessNotes: "报价方式：面议"}
	token := s.sign(input)
	input.BusinessNotes = "报价方式：900 元"
	if token == s.sign(input) {
		t.Fatal("editing a preview must invalidate its confirmation")
	}
	input.BusinessNotes = "报价方式：面议"
	input.Task = "改约"
	if token == s.sign(input) {
		t.Fatal("editing the task must invalidate its confirmation")
	}
}

func TestSetupTrialOnlyAsksForMissingTime(t *testing.T) {
	result := simulate("周六下午能约拍吗？", nil)
	if !strings.Contains(result, "周六下午") || !strings.Contains(result, "方便几点") || strings.Contains(result, "预约成功") {
		t.Fatalf("unexpected scenario advice: %s", result)
	}
}

func TestSetupPhotoTrialUsesPublishedTermsOnly(t *testing.T) {
	const inquiry = "我拍生日照会僵，能保证出片吗？"
	reply := simulate(inquiry, nil)
	want := strings.Join(reception.PhotoConsultation(inquiry, nil).Lines, "")
	if !strings.Contains(reply, "蜡烛") || !strings.HasPrefix(reply, want) || strings.Contains(reply, "保证出片") || strings.Contains(reply, "负责人") {
		t.Fatalf("expected a specific suggestion: %q", reply)
	}
	question := "拍完都不满意可以免费重拍吗？"
	policy := knowledge.Fact{Title: "重拍条件", Kind: "policy", Key: "reshoot", Text: "仅设备故障导致照片遗失时安排补拍。"}
	if got := simulateWithAnalysis(question, nil, nil, []knowledge.Fact{policy}); got != policy.Text {
		t.Fatalf("published terms not used: %q", got)
	}
	if got := simulate("不想拍写真了，别再给我发消息了。", nil); !strings.Contains(got, "停止联系") {
		t.Fatalf("ignored a request to stop: %q", got)
	}
}

func TestSetupTrialSkipsModelForSensitiveRequests(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("sensitive setup question reached model provider")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	client, err := model.New(model.Config{BaseURL: server.URL + "/v1", Model: "synthetic"})
	if err != nil {
		t.Fatal(err)
	}
	service := Service{trialModel: client}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/owner/setup/trial", strings.NewReader(
		`{"task":"预约后收到短信索要验证码，这是真的吗？","business_notes":"服务名称：个人摄影","use_model":true}`,
	))
	service.trial(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"model_status":"rule_only"`) {
		t.Fatalf("expected local-only human handoff: %d %s", response.Code, response.Body)
	}
}
