package main

import "testing"

func TestWeChatTestEndpointCannotUseOfficialAPI(t *testing.T) {
	t.Setenv("DESK_WECHAT_KF_TEST_BASE_URL", "https://qyapi.weixin.qq.com")
	t.Setenv("DESK_WECHAT_KF_SEND_ENABLED", "1")

	client, allowSend, simulated, err := wechatFromEnvironment()
	if client != nil || allowSend || simulated || err == nil {
		t.Fatalf("non-loopback mock endpoint must not enable WeChat: send=%v simulated=%v err=%v", allowSend, simulated, err)
	}
}

