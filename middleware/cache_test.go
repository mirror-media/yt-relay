package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/mirror-media/yt-relay/cache"
	"github.com/mirror-media/yt-relay/config"
)

type fakeCache struct {
	cache.Rediser
	result *redis.StringCmd
	keys   []string
}

func (f *fakeCache) Get(_ context.Context, key string) *redis.StringCmd {
	f.keys = append(f.keys, key)
	return f.result
}

func TestCache(t *testing.T) {
	const (
		path       = "/youtube/v3/search"
		uri        = path + "?q=music&pageToken=next"
		cachedBody = `{"error":"quota exceeded"}`
		freshBody  = `{"items":[]}`
	)
	cached, err := json.Marshal(cache.HTTP{
		StatusCode: http.StatusTooManyRequests,
		Response:   []byte(cachedBody),
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		name             string
		disabledAPIs     map[string]bool
		wantKey          string
		result           *redis.StringCmd
		wantStatus       int
		wantBody         string
		wantHandlerCalls int
	}{
		{
			name:         "explicitly enabled path serves cached status and JSON",
			disabledAPIs: map[string]bool{path: false},
			wantKey:      "test:cache:" + uri,
			result:       redis.NewStringResult(string(cached), nil),
			wantStatus:   http.StatusTooManyRequests, wantBody: cachedBody, wantHandlerCalls: 0,
		},
		{
			name:         "disabled path bypasses cache even with a query string",
			disabledAPIs: map[string]bool{path: true},
			result:       redis.NewStringResult(string(cached), nil),
			wantStatus:   http.StatusOK, wantBody: freshBody, wantHandlerCalls: 1,
		},
		{
			name:       "cache miss",
			wantKey:    "test:cache:" + uri,
			result:     redis.NewStringResult("", redis.Nil),
			wantStatus: http.StatusOK, wantBody: freshBody, wantHandlerCalls: 1,
		},
		{
			name:       "read error",
			wantKey:    "test:cache:" + uri,
			result:     redis.NewStringResult("", errors.New("cache unavailable")),
			wantStatus: http.StatusOK, wantBody: freshBody, wantHandlerCalls: 1,
		},
		{
			name:       "malformed cache entry",
			wantKey:    "test:cache:" + uri,
			result:     redis.NewStringResult("not JSON", nil),
			wantStatus: http.StatusOK, wantBody: freshBody, wantHandlerCalls: 1,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			provider := &fakeCache{result: tt.result}
			conf := config.Cache{DisabledAPIs: tt.disabledAPIs}
			handlerCalls := 0
			router := gin.New()
			router.GET(path, Cache("test", conf, provider), func(c *gin.Context) {
				handlerCalls++
				c.Data(http.StatusOK, "application/json", []byte(freshBody))
			})

			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, uri, nil))

			if tt.wantKey == "" {
				if len(provider.keys) != 0 {
					t.Errorf("unexpected cache reads: %q", provider.keys)
				}
			} else if len(provider.keys) != 1 || provider.keys[0] != tt.wantKey {
				t.Errorf("cache reads = %q, want one read of %q", provider.keys, tt.wantKey)
			}
			if handlerCalls != tt.wantHandlerCalls {
				t.Errorf("handler calls = %d, want %d", handlerCalls, tt.wantHandlerCalls)
			}
			if w.Code != tt.wantStatus || w.Body.String() != tt.wantBody {
				t.Errorf("response = %d %s, want %d %s", w.Code, w.Body, tt.wantStatus, tt.wantBody)
			}
		})
	}
}

func TestCacheRejectsEmptyNamespace(t *testing.T) {
	provider := &fakeCache{result: redis.NewStringResult("", redis.Nil)}
	router := gin.New()
	router.GET("/search", Cache("", config.Cache{}, provider), func(c *gin.Context) {
		t.Error("unexpected downstream handler call")
	})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/search", nil))

	if len(provider.keys) != 0 {
		t.Errorf("unexpected cache reads: %q", provider.keys)
	}
	if w.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want %d", w.Code, http.StatusInternalServerError)
	}
}
