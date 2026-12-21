package api

import "testing"

func TestValidateAndMaskProxyURL(t *testing.T) {
	if u, err := validateProxyURL(""); err != nil || u != nil {
		t.Fatalf("empty proxy should disable cleanly: u=%v err=%v", u, err)
	}
	for _, good := range []string{
		"http://192.168.123.1:7890",
		"https://proxy.example.com:8443",
		"socks5://127.0.0.1:7891",
		"socks5h://user:secret@192.168.1.2:1080",
	} {
		if _, err := validateProxyURL(good); err != nil {
			t.Errorf("expected valid proxy %q, got err=%v", good, err)
		}
	}
	for _, bad := range []string{
		"ftp://127.0.0.1:21",
		"192.168.1.1:7890",
		"http://",
	} {
		if _, err := validateProxyURL(bad); err == nil {
			t.Errorf("expected invalid proxy %q to fail", bad)
		}
	}
	masked := maskProxyURL("socks5://alice:supersecret@192.168.1.2:1080")
	if masked != "socks5://alice:%2A%2A%2A@192.168.1.2:1080" && masked != "socks5://alice:***@192.168.1.2:1080" {
		t.Fatalf("unexpected masked proxy: %q", masked)
	}
}
