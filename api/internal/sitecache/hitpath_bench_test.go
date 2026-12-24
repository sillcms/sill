package sitecache

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"
)

func BenchmarkFrontDoorPageHit(b *testing.B) {
	var renders atomic.Int64
	server := httptest.NewServer(htmlOrigin(&renders, "entry:one"))
	b.Cleanup(server.Close)
	app, err := NewApp(Config{Origin: server.URL, Cache: NewMemoryStore(1 << 20), Timeout: time.Second, Hits: NewHitCounter(nil)})
	if err != nil {
		b.Fatal(err)
	}
	handler := app.Handler()
	ctx := &fasthttp.RequestCtx{}
	ctx.Request.Header.SetMethod(http.MethodGet)
	ctx.Request.SetRequestURI("/hello/")
	handler(ctx)
	if ctx.Response.StatusCode() != fiber.StatusOK {
		b.Fatalf("warm-up status = %d", ctx.Response.StatusCode())
	}
	for b.Loop() {
		ctx.Response.Reset()
		handler(ctx)
	}
	if renders.Load() != 1 {
		b.Fatalf("renders = %d, want every iteration to be a cache hit", renders.Load())
	}
}
