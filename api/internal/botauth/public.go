package botauth

import (
	"net/http"
	"time"
)

// PublicHTTPClient returns a client that refuses to dial non-public addresses
// and does not follow redirects, for requests to URLs an operator typed in.
func PublicHTTPClient(timeout time.Duration) *http.Client {
	return publicDirectoryClient(timeout)
}
