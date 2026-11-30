package eas

import "testing"

// The storage write must reject every heartbeat outside the Ping protocol
// clamp before the int64→int32 store conversion; legal bounds keep working.
func TestValidatePingHeartbeatBounds(t *testing.T) {
	for _, tc := range []struct {
		name      string
		heartbeat int64
		want      int32
		wantErr   bool
	}{
		{"zero", 0, 0, true},
		{"negative", -1, 0, true},
		{"overflow", int64(1) << 40, 0, true},
		{"min int64", -9223372036854775808, 0, true},
		{"one", 1, 1, false},
		{"max clamp", maxHeartbeatSeconds, maxHeartbeatSeconds, false},
		{"above clamp", maxHeartbeatSeconds + 1, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := validatePingHeartbeat(tc.heartbeat)
			if tc.wantErr && err == nil {
				t.Fatalf("heartbeat %d accepted", tc.heartbeat)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("heartbeat %d rejected: %v", tc.heartbeat, err)
			}
			if got != tc.want {
				t.Fatalf("heartbeat %d = %d want %d", tc.heartbeat, got, tc.want)
			}
		})
	}
}
