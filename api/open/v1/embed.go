// Package openapiv1 embeds the OpenAPI 3.1 specification for /api/open/v1.
package openapiv1

import _ "embed"

// OpenAPISpec contains the raw YAML bytes of api/open/v1/openapi.yaml.
//
//go:embed openapi.yaml
var OpenAPISpec []byte
