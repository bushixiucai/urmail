package main

import "testing"

func TestLocalLoopbackBaseURL(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "loopback v4", in: "127.0.0.1:8080", want: "http://127.0.0.1:8080"},
		{name: "port only", in: ":9090", want: "http://127.0.0.1:9090"},
		{name: "wildcard v4", in: "0.0.0.0:9090", want: "http://127.0.0.1:9090"},
		{name: "wildcard v6", in: "[::]:9090", want: "http://127.0.0.1:9090"},
		{name: "loopback v6", in: "[::1]:9090", want: "http://[::1]:9090"},
		{name: "empty", in: "", want: "http://127.0.0.1:8080"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := localLoopbackBaseURL(tc.in); got != tc.want {
				t.Fatalf("localLoopbackBaseURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
