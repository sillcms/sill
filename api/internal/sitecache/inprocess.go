package sitecache

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"

	"github.com/gofiber/fiber/v3"
)

type frontDoorClientKeyContextKey struct{}

// NewInProcessAPITransport serves API requests through app's fasthttp server
// without a network listener. A front-door client key in the request context
// becomes the connection address; forwarded-IP headers do not cross this hop.
func NewInProcessAPITransport(app *fiber.App) http.RoundTripper {
	// Handler builds the route tree the server's request handler reads.
	_ = app.Handler()
	return &inProcessAPITransport{serveConn: app.Server().ServeConn}
}

type inProcessAPITransport struct {
	serveConn func(net.Conn) error
}

type remoteAddrConn struct {
	net.Conn
	remote net.Addr
}

func (c *remoteAddrConn) RemoteAddr() net.Addr { return c.remote }

func (t *inProcessAPITransport) RoundTrip(req *http.Request) (*http.Response, error) {
	client, upstream := net.Pipe()
	remote := &net.TCPAddr{}
	if key, _ := req.Context().Value(frontDoorClientKeyContextKey{}).(string); key != "" {
		// ClientKey is an IPv6 prefix for IPv6 visitors; its base address keys
		// back to the same /64 when the API applies ClientKey again.
		address, _, _ := strings.Cut(key, "/")
		if ip := net.ParseIP(address); ip != nil {
			remote.IP = ip
		}
	}
	go func() {
		// The request side observes a serve failure as a closed pipe; after a
		// successful round trip, closing that pipe makes ServeConn's error expected.
		_ = t.serveConn(&remoteAddrConn{Conn: upstream, remote: remote})
		_ = upstream.Close()
	}()

	type roundTripResult struct {
		resp *http.Response
		err  error
	}
	done := make(chan roundTripResult, 1)
	var closeBodyOnce sync.Once
	closeBody := func() {
		closeBodyOnce.Do(func() {
			if req.Body != nil {
				_ = req.Body.Close()
			}
		})
	}
	go func() {
		wireReq := req.Clone(req.Context())
		wireReq.Close = true
		wireReq.Header = req.Header.Clone()
		for _, name := range []string{"Forwarded", "X-Forwarded-For", "X-Real-Ip"} {
			wireReq.Header.Del(name)
		}
		if err := wireReq.Write(client); err != nil {
			done <- roundTripResult{err: err}
			return
		}
		closeBody()
		resp, err := http.ReadResponse(bufio.NewReader(client), wireReq)
		done <- roundTripResult{resp: resp, err: err}
	}()

	select {
	case result := <-done:
		closeBody()
		if result.err != nil {
			_ = client.Close()
			_ = upstream.Close()
			return nil, result.err
		}
		result.resp.Body = &inProcessResponseBody{ReadCloser: result.resp.Body, conn: client}
		return result.resp, nil
	case <-req.Context().Done():
		closeBody()
		_ = client.Close()
		_ = upstream.Close()
		return nil, req.Context().Err()
	}
}

type inProcessResponseBody struct {
	io.ReadCloser
	conn net.Conn
}

func (b *inProcessResponseBody) Close() error {
	err := b.ReadCloser.Close()
	closeErr := b.conn.Close()
	if err != nil {
		return err
	}
	return closeErr
}
