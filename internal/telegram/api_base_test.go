package telegram

import "testing"

func TestAPIBaseDefault(t *testing.T) {
	t.Setenv("TGTMUX_TELEGRAM_API_BASE", "")
	if got := APIBase(); got != "https://api.telegram.org" {
		t.Fatalf("APIBase() = %q, want https://api.telegram.org", got)
	}
}

func TestAPIBaseOverride(t *testing.T) {
	t.Setenv("TGTMUX_TELEGRAM_API_BASE", "http://127.0.0.1:9099/")
	if got := APIBase(); got != "http://127.0.0.1:9099" {
		t.Fatalf("APIBase() = %q, want http://127.0.0.1:9099", got)
	}
	if got := apiMethodURL("0:test", "getMe"); got != "http://127.0.0.1:9099/bot0:test/getMe" {
		t.Fatalf("apiMethodURL() = %q", got)
	}
}
