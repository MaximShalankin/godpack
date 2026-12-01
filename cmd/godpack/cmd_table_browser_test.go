package main

import "testing"

// openBrowser: шов вызывается с URL; nil-шов не паникует (E8).
func TestOpenBrowserSeam(t *testing.T) {
	old := browserOpener
	defer func() { browserOpener = old }()

	var got string
	browserOpener = func(url string) { got = url }
	openBrowser("http://127.0.0.1:8787/?token=x")
	if got != "http://127.0.0.1:8787/?token=x" {
		t.Fatalf("opener got %q", got)
	}

	browserOpener = nil
	openBrowser("http://127.0.0.1:8787/") // не должно паниковать
}
