// Package wechatkf implements the official enterprise WeChat Customer Service transport.
package wechatkf

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	officialBase = "https://qyapi.weixin.qq.com"
	timeout      = 8 * time.Second
	maxReplyBody = 2 << 20
)

var platformID = regexp.MustCompile("^[a-zA-Z0-9_-]+$")

type Config struct {
	CorpID, Secret, Token, EncodingAESKey string
	OpenKFIDs                             []string
	// APIBaseURL is empty for production. Only a loopback test origin can replace the official origin.
	APIBaseURL string
}

type Client struct {
	corpID, secret, callbackToken string
	block                         cipher.Block
	iv                            []byte
	accounts                      map[string]bool
	base                          string
	http                          *http.Client
	now                           func() time.Time

	mu        sync.Mutex
	token     string
	expiresAt time.Time
}

func New(cfg Config) (*Client, error) {
	if !validID(cfg.CorpID, 128) || !opaque(cfg.Secret, 256) || !opaque(cfg.Token, 256) {
		return nil, errors.New("wechat customer service requires a corporation ID, an application secret and a callback token")
	}
	key, err := base64.RawStdEncoding.DecodeString(cfg.EncodingAESKey)
	if err != nil || len(cfg.EncodingAESKey) != 43 || len(key) != 32 {
		return nil, errors.New("invalid wechat customer service callback AES key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, errors.New("invalid wechat customer service callback AES key")
	}
	accounts := make(map[string]bool, len(cfg.OpenKFIDs))
	for _, account := range cfg.OpenKFIDs {
		if !validID(account, 128) {
			return nil, errors.New("invalid wechat customer service account ID")
		}
		accounts[account] = true
	}
	if len(accounts) == 0 {
		return nil, errors.New("at least one wechat customer service account must be allowed")
	}

	base, err := apiOrigin(cfg.APIBaseURL)
	if err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &Client{
		corpID: cfg.CorpID, secret: cfg.Secret, callbackToken: cfg.Token,
		block: block, iv: key[:aes.BlockSize], accounts: accounts, base: base,
		http: &http.Client{
			Timeout: timeout, Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		now: time.Now,
	}, nil
}

func apiOrigin(raw string) (string, error) {
	if raw == "" || raw == officialBase {
		return officialBase, nil
	}
	u, err := url.Parse(raw)
	if err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil && u.RawQuery == "" &&
		!u.ForceQuery && u.Fragment == "" && (u.Path == "" || u.Path == "/") {
		if addr := net.ParseIP(u.Hostname()); addr != nil && addr.IsLoopback() {
			return strings.TrimSuffix(u.String(), "/"), nil
		}
	}
	return "", errors.New("wechat customer service test API must use a numeric loopback origin")
}

func validID(value string, max int) bool {
	return len(value) <= max && platformID.MatchString(value)
}

func opaque(value string, max int) bool {
	return len(value) > 0 && len(value) <= max && utf8.ValidString(value) &&
		strings.IndexFunc(value, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) < 0
}

func (c *Client) Allows(openKFID string) bool {
	return c != nil && c.accounts[openKFID]
}

type protocolError struct {
	kind string
	code int
}

func (e *protocolError) Error() string {
	if e.code != 0 {
		return fmt.Sprintf("wechat customer service %s (code %d)", e.kind, e.code)
	}
	return "wechat customer service " + e.kind
}

func APIErrorCode(err error) int {
	var e *protocolError
	if errors.As(err, &e) {
		return e.code
	}
	return 0
}

// SendFailure returns preflight when no send was made, rejected when the
// provider refused it, and uncertain when the platform may have accepted it.
func SendFailure(err error) (kind string, code int) {
	if err == nil {
		return "", 0
	}
	var e *protocolError
	if errors.As(err, &e) {
		return e.kind, e.code
	}
	return "uncertain", 0
}

func (c *Client) exchange(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && c.expiresAt.After(c.now()) {
		return c.token, nil
	}
	var result struct {
		AccessToken string `json:"access_token"`
		Expires     int    `json:"expires_in"`
	}
	query := url.Values{"corpid": {c.corpID}, "corpsecret": {c.secret}}
	if err := c.request(ctx, http.MethodGet, "/cgi-bin/gettoken", query, nil, &result); err != nil {
		return "", err
	}
	if !opaque(result.AccessToken, 2048) || result.Expires < 1 || result.Expires > 86400 {
		return "", &protocolError{kind: "invalid token response"}
	}
	ttl := time.Duration(result.Expires) * time.Second
	c.token, c.expiresAt = result.AccessToken, c.now().Add(ttl-min(ttl/4, 60*time.Second))
	return c.token, nil
}

func (c *Client) invalidate(token string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token == token {
		c.expiresAt = time.Time{}
	}
}

func invalidAccessToken(err error) bool {
	code := APIErrorCode(err)
	return code == 40014 || code == 42001
}

// request never propagates underlying HTTP errors or error text, since the
// protocol carries credentials in query parameters and provider text is untrusted.
func (c *Client) request(ctx context.Context, method, path string, query url.Values, payload, dest any) error {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return &protocolError{kind: "invalid request"}
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path+"?"+query.Encode(), body)
	if err != nil {
		return &protocolError{kind: "invalid request"}
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return &protocolError{kind: "transport error"}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return &protocolError{kind: "unexpected HTTP status"}
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxReplyBody+1))
	if err != nil || len(raw) > maxReplyBody {
		return &protocolError{kind: "invalid response size"}
	}
	var status struct {
		Code *int `json:"errcode"`
	}
	if json.Unmarshal(raw, &status) != nil || status.Code == nil {
		return &protocolError{kind: "invalid response"}
	}
	if *status.Code != 0 {
		return &protocolError{kind: "API error", code: *status.Code}
	}
	if json.Unmarshal(raw, dest) != nil {
		return &protocolError{kind: "invalid response"}
	}
	return nil
}

func (c *Client) readOperation(ctx context.Context, path string, input, output any) error {
	token, err := c.exchange(ctx)
	if err != nil {
		return err
	}
	err = c.request(ctx, http.MethodPost, path, url.Values{"access_token": {token}}, input, output)
	if invalidAccessToken(err) {
		c.invalidate(token)
		token, err = c.exchange(ctx)
		if err == nil {
			err = c.request(ctx, http.MethodPost, path, url.Values{"access_token": {token}}, input, output)
		}
	}
	return err
}
