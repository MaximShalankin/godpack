package main

import "testing"

func TestParsePinsArgs(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		wantPin     string
		wantBody    string
		wantVersion int
		wantErr     bool
	}{
		{"pin first, json after (задокументированный порядок)",
			[]string{"out.notify.text", "--json", `{"text":"x"}`}, "out.notify.text", `{"text":"x"}`, 0, false},
		{"flags before pin",
			[]string{"--json", `{"a":1}`, "out.notify.text"}, "out.notify.text", `{"a":1}`, 0, false},
		{"json= form and --v=",
			[]string{"p", "--json={\"a\":1}", "--v=2"}, "p", `{"a":1}`, 2, false},
		{"default body",
			[]string{"p"}, "p", "{}", 0, false},
		{"unknown flag",
			[]string{"p", "--bogus"}, "", "", 0, true},
		{"no pin",
			[]string{"--json", "{}"}, "", "{}", 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pin, body, v, err := parsePinsArgs(tc.args)
			if tc.wantErr {
				if err == nil {
					t.Fatal("want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("err: %v", err)
			}
			if pin != tc.wantPin || body != tc.wantBody || v != tc.wantVersion {
				t.Fatalf("got (%q,%q,%d), want (%q,%q,%d)", pin, body, v, tc.wantPin, tc.wantBody, tc.wantVersion)
			}
		})
	}
}
