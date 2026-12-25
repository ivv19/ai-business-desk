// Package graphicimage creates decorative backgrounds for the graphic workbench.
package graphicimage

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	arkHost       = "ark.cn-beijing.volces.com"
	seedreamModel = "doubao-seedream-5-5-261028"
	imagePath     = "/images/generations"
	width         = 900
	height        = 1200
	maxPNGBytes   = 8 << 20
)

var (
	ErrInvalidInput  = errors.New("invalid graphic background selection")
	ErrInvalidOutput = errors.New("image provider returned an invalid background")
	ErrUnavailable   = errors.New("image provider unavailable")
	ErrTimedOut      = errors.New("image provider timed out")
)

var palettes = map[string]string{
	"full":     "浅暖米白为底，少量浅棕",
	"margin":   "温和米白为底，细微浅金色变化",
	"detail":   "温和灰绿为底，少量浅灰",
	"sequence": "温和灰米色为底，少量暖棕",
	"compare":  "极浅灰蓝为底，少量雾蓝",
	"guide":    "极浅灰绿为底，少量暖灰",
}

var styles = map[string]string{
	"paper": "轻微的细颗粒哑光纸纹，纹理均匀，边缘留白",
	"light": "柔和低对比度的抽象自然光和微弱阴影，过渡平滑",
	"solid": "平整干净的低对比度轻微渐变，接近纯色纸面",
}

// Client calls Seedream with a private operator key. It accepts only layout and
// style selections so it never receives the user's photos, copy, or brief.
type Client struct {
	endpoint string
	apiKey   string
	http     *http.Client
}

// New returns nil without error when image generation was left unconfigured.
// A loopback override allows the same application to run against a local test server.
func New(apiKey, baseURL string) (*Client, error) {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return nil, nil
	}
	if len(apiKey) > 4096 || strings.ContainsAny(apiKey, " \t\r\n\x00") {
		return nil, errors.New("configure a valid Ark API key")
	}
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		baseURL = "https://" + arkHost + "/api/v3"
	}
	endpoint, err := url.Parse(baseURL)
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Opaque != "" ||
		endpoint.ForceQuery || endpoint.RawQuery != "" || endpoint.Fragment != "" || endpoint.RawPath != "" {
		return nil, errors.New("configure an Ark URL without credentials, query, or fragment")
	}
	host := endpoint.Hostname()
	path := strings.TrimRight(endpoint.Path, "/")
	loopback := strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
	official := endpoint.Scheme == "https" && strings.EqualFold(host, arkHost) &&
		(endpoint.Port() == "" || endpoint.Port() == "443")
	if !official && !(endpoint.Scheme == "http" && loopback) {
		return nil, errors.New("Ark provider URL must use the official HTTPS API or loopback HTTP")
	}
	if official {
		if path != "" && path != "/api/v3" && path != "/api/v3"+imagePath {
			return nil, errors.New("configure the official Ark image endpoint")
		}
		path = "/api/v3" + imagePath
	} else if !strings.HasSuffix(path, imagePath) {
		path += imagePath
	}
	endpoint.Path = path
	return &Client{
		endpoint: endpoint.String(), apiKey: apiKey,
		http: &http.Client{
			Timeout: 35 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

// Generate returns one validated 900 × 1200 PNG for use behind the original photo.
func (c *Client) Generate(ctx context.Context, template, style string) ([]byte, error) {
	if c == nil {
		return nil, ErrUnavailable
	}
	palette, effect := palettes[template], styles[style]
	if palette == "" || effect == "" {
		return nil, ErrInvalidInput
	}
	prompt := "为竖版图文生成一张可叠放深色文字和实拍照片的平面辅助底图。" +
		"调色：" + palette + "。效果：" + effect + "。" +
		"整张只有安静的底色和极轻的装饰氛围，保持可读性。不要画主体、商品、人物或真实场景，不要生成文字、数字、商标、相框或占位图。"
	settings := struct {
		Model          string `json:"model"`
		Prompt         string `json:"prompt"`
		Size           string `json:"size"`
		OutputFormat   string `json:"output_format"`
		Background     string `json:"background"`
		ResponseFormat string `json:"response_format"`
		Watermark      bool   `json:"watermark"`
	}{
		Model: seedreamModel, Prompt: prompt, Size: "900x1200", OutputFormat: "png",
		Background: "opaque", ResponseFormat: "b64_json", Watermark: true,
	}
	body, err := json.Marshal(settings)
	if err != nil {
		return nil, ErrInvalidInput
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, ErrUnavailable
	}
	// A generation may be billable after it has reached the provider. Prevent
	// the transport from repeating the request with a fresh body.
	req.GetBody = nil
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, providerFailure(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w (HTTP %d)", ErrUnavailable, resp.StatusCode)
	}
	return decodeBackground(resp.Body)
}

func decodeBackground(body io.Reader) ([]byte, error) {
	limit := int64(base64.StdEncoding.EncodedLen(maxPNGBytes) + (64 << 10))
	raw, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, providerFailure(err)
	}
	var result struct {
		Data []struct {
			Base64 string          `json:"b64_json"`
			Error  json.RawMessage `json:"error"`
		} `json:"data"`
		Error json.RawMessage `json:"error"`
	}
	if int64(len(raw)) > limit || json.Unmarshal(raw, &result) != nil || hasError(result.Error) || len(result.Data) != 1 {
		return nil, ErrInvalidOutput
	}
	item := result.Data[0]
	if hasError(item.Error) || item.Base64 == "" || len(item.Base64) > base64.StdEncoding.EncodedLen(maxPNGBytes) {
		return nil, ErrInvalidOutput
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(item.Base64)
	if err != nil || len(decoded) > maxPNGBytes {
		return nil, ErrInvalidOutput
	}
	config, err := png.DecodeConfig(bytes.NewReader(decoded))
	if err != nil || config.Width != width || config.Height != height {
		return nil, ErrInvalidOutput
	}
	reader := bytes.NewReader(decoded)
	image, err := png.Decode(reader)
	if err != nil || reader.Len() != 0 {
		return nil, ErrInvalidOutput
	}
	if opacity, ok := image.(interface{ Opaque() bool }); !ok || !opacity.Opaque() {
		return nil, ErrInvalidOutput
	}
	return decoded, nil
}

func hasError(message json.RawMessage) bool {
	return len(message) > 0 && !bytes.Equal(bytes.TrimSpace(message), []byte("null"))
}

func providerFailure(err error) error {
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr) && netErr.Timeout() {
		return ErrTimedOut
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	return ErrUnavailable
}
