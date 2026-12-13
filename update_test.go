package main

import "testing"

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		tag, ver string
		want     bool
	}{
		{"v0.2.2", "0.2.1", true},
		{"v0.10.0", "0.9.9", true},
		{"v1.0.0", "0.99.99", true},
		{"v0.2.1", "0.2.1", false},
		{"v0.2.0", "0.2.1", false},
		{"v99.0.0", "0.0.0-abc1234", true},
		{"garbage", "0.2.1", false},
	} {
		if got := newer(c.tag, c.ver); got != c.want {
			t.Errorf("newer(%q, %q) = %v, want %v", c.tag, c.ver, got, c.want)
		}
	}
}
