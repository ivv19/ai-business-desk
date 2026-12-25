package graphicdraft

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBackgroundUnavailableKeepsDraftRoutesIndependent(t *testing.T) {
	mux := http.NewServeMux()
	(&Service{}).RegisterBackgrounds(mux, func(next http.HandlerFunc) http.HandlerFunc { return next }, nil)
	capability := httptest.NewRecorder()
	mux.ServeHTTP(capability, httptest.NewRequest(http.MethodGet, backgroundsPath+"/capability", nil))
	if capability.Code != http.StatusOK || strings.TrimSpace(capability.Body.String()) != `{"available":false}` {
		t.Fatalf("unexpected capability response: %d %s", capability.Code, capability.Body)
	}
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, newBackgroundRequest())
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured generation returned %d", response.Code)
	}
}

func TestConcurrentBackgroundRequestDoesNotCallProviderTwice(t *testing.T) {
	entered, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	recorder := httptest.NewRecorder()
	generate := (&Service{}).generateBackground(testBackgroundGenerator(func(_ context.Context, _, _ string) ([]byte, error) {
		close(entered)
		<-release
		return []byte("not a PNG"), nil
	}))
	go func() {
		defer close(finished)
		generate(recorder, newBackgroundRequest())
	}()
	defer close(release)
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("generation did not enter the provider")
	}
	conflict := httptest.NewRecorder()
	generate(conflict, newBackgroundRequest())
	if conflict.Code != http.StatusConflict {
		t.Fatalf("overlapping generation returned %d", conflict.Code)
	}
	select {
	case release <- struct{}{}:
	case <-time.After(time.Second):
		t.Fatal("provider did not unblock")
	}
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("generation did not complete")
	}
	if recorder.Code != http.StatusBadGateway {
		t.Fatalf("malformed output returned %d", recorder.Code)
	}
}

func newBackgroundRequest() *http.Request {
	return httptest.NewRequest(http.MethodPost, backgroundsPath, strings.NewReader(`{"template":"margin","style":"paper"}`))
}
