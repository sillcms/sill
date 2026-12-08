// Package openapi holds the OpenAPI 3.1 descriptions of the API. The web
// client types are generated from these files by scripts/gen-api-types.sh.
package openapi

import _ "embed"

// Admin describes the tokened API on LISTEN_ADDR: /api/v1/admin and the
// /api/v1/public build API.
//
//go:embed admin.json
var Admin []byte

// Public describes the anonymous content API under /api/public/v1.
//
//go:embed public.json
var Public []byte
