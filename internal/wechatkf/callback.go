package wechatkf

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	maxCallbackBody = 64 << 10
	callbackAge     = 10 * time.Minute
	padBlockSize    = 32
)

var invalidCiphertext = errors.New("invalid wechat customer service callback ciphertext")

type CallbackEvent struct {
	OpenKFID  string
	Token     string
	CreatedAt time.Time
}

type callbackEnvelope struct {
	XMLName    xml.Name `xml:"xml"`
	ToUserName string   `xml:"ToUserName"`
	Encrypt    string   `xml:"Encrypt"`
}

type callbackMessage struct {
	XMLName    xml.Name `xml:"xml"`
	ToUserName string   `xml:"ToUserName"`
	CreateTime int64    `xml:"CreateTime"`
	MsgType    string   `xml:"MsgType"`
	Event      string   `xml:"Event"`
	Token      string   `xml:"Token"`
	OpenKFID   string   `xml:"OpenKfId"`
}

// Callback synchronously verifies a request and enqueues its authenticated
// notification. The callback must not wait for message sync or reply generation.
func (c *Client) Callback(enqueue func(context.Context, CallbackEvent) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		query := r.URL.Query()
		timestamp, nonce, signature := query.Get("timestamp"), query.Get("nonce"), query.Get("msg_signature")
		if !c.fresh(timestamp) || !opaque(nonce, 128) {
			http.Error(w, "invalid callback", http.StatusForbidden)
			return
		}
		var encrypted string
		switch r.Method {
		case http.MethodGet:
			encrypted = query.Get("echostr")
		case http.MethodPost:
			r.Body = http.MaxBytesReader(w, r.Body, maxCallbackBody)
			raw, err := io.ReadAll(r.Body)
			var envelope callbackEnvelope
			if err != nil || xml.Unmarshal(raw, &envelope) != nil ||
				(envelope.ToUserName != "" && envelope.ToUserName != c.corpID) {
				http.Error(w, "invalid callback", http.StatusBadRequest)
				return
			}
			encrypted = envelope.Encrypt
		default:
			w.Header().Set("Allow", "GET, POST")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if len(encrypted) == 0 || len(encrypted) > maxCallbackBody || !c.validSignature(timestamp, nonce, encrypted, signature) {
			http.Error(w, "invalid callback", http.StatusForbidden)
			return
		}
		plaintext, err := c.decrypt(encrypted)
		if err != nil {
			http.Error(w, "invalid callback", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodGet {
			_, _ = w.Write(plaintext)
			return
		}
		var message callbackMessage
		if xml.Unmarshal(plaintext, &message) != nil || message.ToUserName != c.corpID {
			http.Error(w, "invalid callback", http.StatusBadRequest)
			return
		}
		if message.MsgType == "event" && message.Event == "kf_msg_or_event" && c.Allows(message.OpenKFID) {
			if message.CreateTime <= 0 || message.CreateTime > c.now().Add(callbackAge).Unix() || !opaque(message.Token, 128) {
				http.Error(w, "invalid callback", http.StatusBadRequest)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			defer cancel()
			event := CallbackEvent{OpenKFID: message.OpenKFID, Token: message.Token, CreatedAt: time.Unix(message.CreateTime, 0).UTC()}
			if enqueue == nil || enqueue(ctx, event) != nil {
				http.Error(w, "callback temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
		}
		_, _ = io.WriteString(w, "success")
	}
}

func (c *Client) fresh(timestamp string) bool {
	seconds, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || seconds <= 0 {
		return false
	}
	now := c.now()
	return seconds >= now.Add(-callbackAge).Unix() && seconds <= now.Add(callbackAge).Unix()
}

// WeCom specifies SHA-1 over the concatenation of these sorted fields.
func (c *Client) validSignature(timestamp, nonce, encrypted, signature string) bool {
	given, err := hex.DecodeString(signature)
	if err != nil || len(given) != sha1.Size {
		return false
	}
	parts := []string{timestamp, nonce, encrypted, c.callbackToken}
	slices.Sort(parts)
	digest := sha1.Sum([]byte(strings.Join(parts, "")))
	return subtle.ConstantTimeCompare(given, digest[:]) == 1
}

func (c *Client) decrypt(encoded string) ([]byte, error) {
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(data) == 0 || len(data)%padBlockSize != 0 {
		return nil, invalidCiphertext
	}
	cipher.NewCBCDecrypter(c.block, c.iv).CryptBlocks(data, data)
	padding := int(data[len(data)-1])
	if padding < 1 || padding > padBlockSize || padding > len(data) {
		return nil, invalidCiphertext
	}
	for _, b := range data[len(data)-padding:] {
		if int(b) != padding {
			return nil, invalidCiphertext
		}
	}
	data = data[:len(data)-padding]
	const bodyOffset = aes.BlockSize + 4
	if len(data) < bodyOffset {
		return nil, invalidCiphertext
	}
	size := uint64(binary.BigEndian.Uint32(data[aes.BlockSize:bodyOffset]))
	if size > uint64(len(data)-bodyOffset) {
		return nil, invalidCiphertext
	}
	bodyEnd := bodyOffset + int(size)
	if subtle.ConstantTimeCompare(data[bodyEnd:], []byte(c.corpID)) != 1 {
		return nil, invalidCiphertext
	}
	return data[bodyOffset:bodyEnd], nil
}
