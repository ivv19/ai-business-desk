package main

import (
	"errors"
	"net/url"
	"os"
	"strings"
	"unicode"

	"pet-grooming-agent/internal/wechatkf"
)

func wechatFromEnvironment() (client *wechatkf.Client, allowSend, simulated bool, err error) {
	ids := strings.TrimSpace(os.Getenv("DESK_WECHAT_KF_OPEN_IDS"))
	config := wechatkf.Config{
		CorpID:         strings.TrimSpace(os.Getenv("DESK_WECHAT_KF_CORP_ID")),
		Secret:         strings.TrimSpace(os.Getenv("DESK_WECHAT_KF_SECRET")),
		Token:          strings.TrimSpace(os.Getenv("DESK_WECHAT_KF_CALLBACK_TOKEN")),
		EncodingAESKey: strings.TrimSpace(os.Getenv("DESK_WECHAT_KF_ENCODING_AES_KEY")),
		APIBaseURL:     strings.TrimSpace(os.Getenv("DESK_WECHAT_KF_TEST_BASE_URL")),
	}
	send := strings.TrimSpace(os.Getenv("DESK_WECHAT_KF_SEND_ENABLED"))
	if config.CorpID == "" && config.Secret == "" && config.Token == "" && config.EncodingAESKey == "" &&
		config.APIBaseURL == "" && ids == "" && send == "" {
		return nil, false, false, nil
	}
	switch strings.ToLower(send) {
	case "1", "true":
		allowSend = true
	case "", "0", "false":
	default:
		return nil, false, false, errors.New("DESK_WECHAT_KF_SEND_ENABLED must be 0 or 1")
	}
	config.OpenKFIDs = strings.FieldsFunc(ids, func(r rune) bool {
		return r == ',' || r == ';' || unicode.IsSpace(r)
	})
	simulated = config.APIBaseURL != ""
	if simulated {
		testURL, parseErr := url.Parse(config.APIBaseURL)
		if parseErr != nil || testURL.Scheme != "http" || testURL.Hostname() != "127.0.0.1" && testURL.Hostname() != "::1" {
			return nil, false, false, errors.New("DESK_WECHAT_KF_TEST_BASE_URL must use an HTTP loopback address")
		}
	}
	client, err = wechatkf.New(config)
	return client, allowSend, simulated, err
}
