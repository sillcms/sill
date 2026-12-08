// Package openapi holds the OpenAPI 3.1 descriptions of the API. The web
// client types are generated from these files by scripts/gen-api-types.sh.
package openapi

import _ "embed"

// Admin describes the tokened admin API on LISTEN_ADDR.
//
//go:embed admin.json
var Admin []byte

// Public describes the anonymous content API under /api/public/v1.
//
//go:embed public.json
var Public []byte
