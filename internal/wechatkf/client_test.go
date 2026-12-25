package wechatkf

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func sampleConfig(base string) Config {
	return Config{
		CorpID: "wwDemoCorp", Secret: "test-secret", Token: "test-callback-token",
		EncodingAESKey: base64.RawStdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32)),
		OpenKFIDs:      []string{"wkAllowed"},
		APIBaseURL:     base,
	}
}

func encryptFixture(t *testing.T, cfg Config, receiver, plaintext string) string {
	t.Helper()
	key, err := base64.RawStdEncoding.DecodeString(cfg.EncodingAESKey)
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	packet := bytes.Repeat([]byte{17}, 16)
	packet = binary.BigEndian.AppendUint32(packet, uint32(len(plaintext)))
	packet = append(packet, plaintext...)
	packet = append(packet, receiver...)
	padding := 32 - len(packet)%32
	packet = append(packet, bytes.Repeat([]byte{byte(padding)}, padding)...)
	cipher.NewCBCEncrypter(block, key[:aes.BlockSize]).CryptBlocks(packet, packet)
	return base64.StdEncoding.EncodeToString(packet)
}

func callbackQuery(cfg Config, now time.Time, ciphertext string) url.Values {
	query := url.Values{"timestamp": {strconv.FormatInt(now.Unix(), 10)}, "nonce": {"test-nonce"}}
	pieces := []string{cfg.Token, query.Get("timestamp"), query.Get("nonce"), ciphertext}
	slices.Sort(pieces)
	signature := sha1.Sum([]byte(strings.Join(pieces, "")))
	query.Set("msg_signature", hex.EncodeToString(signature[:]))
	return query
}

func TestEncryptedCallbackChallengeAndNotification(t *testing.T) {
	now := time.Unix(1785504000, 0).UTC()
	cfg := sampleConfig("")
	client, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	client.now = func() time.Time { return now }
	var queued []CallbackEvent
	failWrite := false
	h := client.Callback(func(_ context.Context, ev CallbackEvent) error {
		if failWrite {
			return errors.New("private storage URL")
		}
		queued = append(queued, ev)
		return nil
	})
	challenge := encryptFixture(t, cfg, cfg.CorpID, "challenge-hello")
	query := callbackQuery(cfg, now, challenge)
	query.Set("echostr", challenge)
	rr := httptest.NewRecorder()
	h(rr, httptest.NewRequest("GET", "/callback?"+query.Encode(), nil))
	if rr.Code != http.StatusOK || rr.Body.String() != "challenge-hello" {
		t.Fatalf("challenge response %d %q", rr.Code, rr.Body)
	}

	post := func(receiver, account string, at time.Time, mutate func(url.Values)) *httptest.ResponseRecorder {
		payload := fmt.Sprintf("<xml><ToUserName>%s</ToUserName><CreateTime>%d</CreateTime><MsgType>event</MsgType><Event>kf_msg_or_event</Event><Token>test-sync-token</Token><OpenKfId>%s</OpenKfId></xml>", cfg.CorpID, now.Unix(), account)
		ciphertext := encryptFixture(t, cfg, receiver, payload)
		params := callbackQuery(cfg, at, ciphertext)
		if mutate != nil {
			mutate(params)
		}
		record := httptest.NewRecorder()
		body := "<xml><ToUserName>" + cfg.CorpID + "</ToUserName><Encrypt>" + ciphertext + "</Encrypt></xml>"
		h(record, httptest.NewRequest("POST", "/callback?"+params.Encode(), strings.NewReader(body)))
		return record
	}
	if r := post(cfg.CorpID, "wkAllowed", now, nil); r.Code != http.StatusOK || r.Body.String() != "success" {
		t.Fatalf("notification response %d %q", r.Code, r.Body)
	}
	if len(queued) != 1 || queued[0] != (CallbackEvent{OpenKFID: "wkAllowed", Token: "test-sync-token", CreatedAt: now}) {
		t.Fatalf("unexpected notification %+v", queued)
	}
	if r := post(cfg.CorpID, "wkOther", now, nil); r.Code != http.StatusOK || len(queued) != 1 {
		t.Fatalf("unallowed account was not safely ignored: %d %+v", r.Code, queued)
	}
	if r := post("wwWrongReceiver", "wkAllowed", now, nil); r.Code != http.StatusForbidden {
		t.Fatalf("wrong receiver authenticated: %d", r.Code)
	}
	if r := post(cfg.CorpID, "wkAllowed", now, func(q url.Values) { q.Set("nonce", "tampered") }); r.Code != http.StatusForbidden {
		t.Fatalf("tampered callback authenticated: %d", r.Code)
	}
	if r := post(cfg.CorpID, "wkAllowed", now.Add(-11*time.Minute), nil); r.Code != http.StatusForbidden {
		t.Fatalf("stale callback authenticated: %d", r.Code)
	}
	failWrite = true
	if r := post(cfg.CorpID, "wkAllowed", now, nil); r.Code != http.StatusServiceUnavailable || strings.Contains(r.Body.String(), "private") {
		t.Fatalf("queue failure not correctly acknowledged: %d %q", r.Code, r.Body)
	}
}

func TestTransportSyncStateAndConservativeSendFailures(t *testing.T) {
	var tokens, sends atomic.Int32
	var sendMode atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			if r.Method != "GET" || r.URL.Query().Get("corpid") != "wwDemoCorp" || r.URL.Query().Get("corpsecret") != "test-secret" {
				t.Errorf("incorrect token exchange request")
			}
			tokens.Add(1)
			fmt.Fprint(w, "{\"errcode\":0,\"access_token\":\"fixture-token\",\"expires_in\":7200}")
		case "/cgi-bin/kf/sync_msg":
			var input map[string]any
			if r.Method != "POST" || r.URL.Query().Get("access_token") != "fixture-token" ||
				json.NewDecoder(r.Body).Decode(&input) != nil || input["open_kfid"] != "wkAllowed" || input["token"] != "test-sync-token" || input["cursor"] != "cursor-in" {
				t.Errorf("incorrect sync request")
			}
			fmt.Fprint(w, "{"+
				"\"errcode\":0,\"next_cursor\":\"cursor-out\",\"has_more\":1,\"msg_list\":["+
				"{\"msgid\":\"from_msgid_3\",\"open_kfid\":\"wkAllowed\",\"external_userid\":\"wmExample\",\"origin\":3,\"send_time\":1615478585,\"msgtype\":\"text\",\"text\":{\"content\":\"你好\"}},"+
				"{\"msgid\":\"from_msgid_5\",\"open_kfid\":\"wkAllowed\",\"external_userid\":\"wmExample\",\"origin\":5,\"send_time\":1615478586,\"msgtype\":\"text\",\"text\":{\"content\":\"收到\"}},"+
				"{\"msgid\":\"event-1\",\"origin\":4,\"send_time\":1615478587,\"msgtype\":\"event\",\"event\":{\"event_type\":\"msg_send_fail\",\"open_kfid\":\"wkAllowed\",\"external_userid\":\"wmExample\",\"fail_msgid\":\"reply-r1\",\"fail_type\":4}},"+
				"{\"msgid\":\"event-2\",\"origin\":4,\"send_time\":1615478588,\"msgtype\":\"event\",\"event\":{\"event_type\":\"session_status_change\",\"open_kfid\":\"wkAllowed\",\"external_userid\":\"wmExample\",\"change_type\":1}},"+
				"{\"msgid\":\"outside\",\"open_kfid\":\"wkOther\",\"external_userid\":\"wmExample\",\"origin\":3,\"send_time\":1615478585,\"msgtype\":\"text\",\"text\":{\"content\":\"外部账号\"}}]}")
		case "/cgi-bin/kf/service_state/get":
			var address sessionAddress
			if json.NewDecoder(r.Body).Decode(&address) != nil || address.OpenKFID != "wkAllowed" || address.ExternalUserID != "wmExample" {
				t.Errorf("incorrect state request")
			}
			fmt.Fprint(w, "{\"errcode\":0,\"service_state\":1}")
		case "/cgi-bin/kf/send_msg":
			sends.Add(1)
			var input struct {
				Account string   `json:"open_kfid"`
				User    string   `json:"touser"`
				ID      string   `json:"msgid"`
				Kind    string   `json:"msgtype"`
				Text    wireText `json:"text"`
			}
			if json.NewDecoder(r.Body).Decode(&input) != nil || input.Account != "wkAllowed" || input.User != "wmExample" ||
				input.ID != "reply-r1" || input.Kind != "text" || input.Text.Content != "你好" {
				t.Errorf("incorrect send request")
			}
			switch sendMode.Load() {
			case 1:
				fmt.Fprint(w, "{\"errcode\":95002,\"errmsg\":\"echo of fixture-token should not escape\"}")
			case 2:
				fmt.Fprint(w, "{\"errcode\":95033,\"errmsg\":\"duplicate\"}")
			case 3:
				w.WriteHeader(http.StatusBadGateway)
			case 4:
				http.Redirect(w, r, "/forbidden-follow", http.StatusTemporaryRedirect)
			default:
				fmt.Fprint(w, "{\"errcode\":0,\"msgid\":\"reply-r1\"}")
			}
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	c, err := New(sampleConfig(server.URL))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	page, err := c.Sync(ctx, "wkAllowed", "test-sync-token", "cursor-in")
	if err != nil || !page.HasMore || page.NextCursor != "cursor-out" || len(page.Messages) != 4 {
		t.Fatalf("sync page %+v, err=%v", page, err)
	}
	got := page.Messages
	if got[0].Text != "你好" || got[0].Origin != OriginCustomer || got[1].Origin != OriginServicer ||
		got[2].ExternalUserID != "wmExample" || got[2].FailedMsgID != "reply-r1" || got[2].FailureType != 4 ||
		got[3].Event != "session_status_change" || got[3].ChangeType != 1 {
		t.Fatalf("wrong message normalization %+v", got)
	}
	if state, err := c.ServiceState(ctx, "wkAllowed", "wmExample"); err != nil || state != 1 {
		t.Fatalf("service state=%d err=%v", state, err)
	}
	if id, err := c.Send(ctx, "wkAllowed", "wmExample", "reply-r1", "你好"); err != nil || id != "reply-r1" {
		t.Fatalf("send receipt=%s err=%v", id, err)
	}
	for _, scenario := range []struct {
		mode int32
		kind string
		code int
	}{{1, "rejected", 95002}, {2, "uncertain", 95033}, {3, "uncertain", 0}, {4, "uncertain", 0}} {
		sendMode.Store(scenario.mode)
		_, err := c.Send(ctx, "wkAllowed", "wmExample", "reply-r1", "你好")
		kind, code := SendFailure(err)
		if kind != scenario.kind || code != scenario.code || strings.Contains(err.Error(), "fixture-token") {
			t.Fatalf("scenario %+v: kind=%s code=%d %v", scenario, kind, code, err)
		}
	}
	if _, err := c.Send(ctx, "wkOther", "wmExample", "reply-r1", "你好"); err == nil {
		t.Fatal("sent on an unallowed account")
	}
	if _, err := c.Send(ctx, "wkAllowed", "wmExample", "too long/symbols", "你好"); err == nil {
		t.Fatal("used an invalid message id")
	}
	if tokens.Load() != 1 || sends.Load() != 5 {
		t.Fatalf("unexpected token exchanges or replay: tokens=%d sends=%d", tokens.Load(), sends.Load())
	}
}

func TestRejectUntrustedAPIBase(t *testing.T) {
	for _, base := range []string{"https://example.com", "http://qyapi.weixin.qq.com", "http://127.0.0.1@example.com", "http://127.0.0.1/path", "http://localhost:8888"} {
		if _, err := New(sampleConfig(base)); err == nil {
			t.Errorf("accepted untrusted API origin %q", base)
		}
	}
}
