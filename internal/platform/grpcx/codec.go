// Package grpcx provides internal gRPC transport, JSON codec, and Principal
// propagation helpers for both all-in-one (bufconn) and split (Unix socket /
// TCP with optional mTLS) service deployments.
package grpcx

import (
	"encoding/json"

	"google.golang.org/grpc/encoding"
)

// JSONCodecName is the registered gRPC content-subtype name for JSON messages.
const JSONCodecName = "json"

func init() {
	encoding.RegisterCodec(JSONCodec{})
}

// JSONCodec implements google.golang.org/grpc/encoding.Codec using
// encoding/json so Go structs can be exchanged over standard grpc.ServiceDesc
// without protoc-generated protobuf types.
type JSONCodec struct{}

// Marshal serializes v to JSON bytes.
func (JSONCodec) Marshal(v any) ([]byte, error) {
	return json.Marshal(v)
}

// Unmarshal deserializes JSON bytes into v.
func (JSONCodec) Unmarshal(data []byte, v any) error {
	return json.Unmarshal(data, v)
}

// Name returns the codec subtype name ("json").
func (JSONCodec) Name() string {
	return JSONCodecName
}
