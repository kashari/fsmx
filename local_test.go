package main

import "testing"

func TestLocal(t *testing.T) {
	for h, want := range map[string]bool{
		"127.0.0.1:7878": true, "localhost:7878": true, "[::1]:7878": true,
		"192.168.1.20:7878": true, "192.168.0.1": true, "[::ffff:192.168.1.2]:1": true,
		"0.0.0.0:7878": false, "10.0.0.5:7878": false, "192.169.0.1:7878": false,
		"evil.example:7878": false, ":7878": false,
	} {
		if local(h) != want {
			t.Errorf("local(%q) = %v, want %v", h, !want, want)
		}
	}
}
