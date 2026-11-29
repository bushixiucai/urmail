package mailauth

import "testing"

func TestValidateLoopbackMilterAddr(t *testing.T) {
	valid := []string{"127.0.0.1:11339", "127.8.8.8:12345", "[::1]:11339"}
	for _, a := range valid {
		if err := ValidateLoopbackMilterAddr(a); err != nil {
			t.Fatalf("expected valid %q, got %v", a, err)
		}
	}
	invalid := []string{"0.0.0.0:11339", "10.0.0.5:11339", "example.com:11339", ":11339", "127.0.0.1:0", "127.0.0.1:65536", "127.0.0.1:abc", "11339", "127.0.0.1", "::1:11339", "localhost:11339", "localhost6:11339"}
	for _, a := range invalid {
		if err := ValidateLoopbackMilterAddr(a); err == nil {
			t.Fatalf("expected invalid %q to be rejected", a)
		}
	}
}
