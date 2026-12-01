package main

import (
	"testing"

	"github.com/MaximShalankin/godpack/internal/eventlog"
	"github.com/MaximShalankin/godpack/internal/proxy"
)

func TestAppendGatewayFallbackEvent(t *testing.T) {
	isolateHome(t)

	appendGatewayFallbackEvent(proxy.FallbackEvent{
		Requested: "k3", Fallback: "glm-5.1", Count: 2,
	})
	appendGatewayFallbackEvent(proxy.FallbackEvent{
		Requested: "k3", Fallback: "deepseek-flash", Failed: true, Count: 1,
	})

	l, err := eventlog.Default()
	if err != nil {
		t.Fatal(err)
	}
	res, err := l.ReadTail(gatewayEventSession, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 2 {
		t.Fatalf("events=%d, want 2: %+v", len(res.Events), res.Events)
	}
	ok := res.Events[0]
	if ok.Type != eventlog.TypeSystem || ok.Source != eventlog.SourceSystem {
		t.Fatalf("event type/source = %q/%q", ok.Type, ok.Source)
	}
	if ok.Text != "gateway fallback: k3 → glm-5.1 (×2)" {
		t.Fatalf("text = %q", ok.Text)
	}
	if ok.Meta["outcome"] != "success" || ok.Meta["gateway"] != "litellm" {
		t.Fatalf("meta = %+v", ok.Meta)
	}
	bad := res.Events[1]
	if bad.Text != "gateway fallback failed: k3 → deepseek-flash" {
		t.Fatalf("failed text = %q", bad.Text)
	}
	if bad.Meta["outcome"] != "failed" {
		t.Fatalf("failed meta = %+v", bad.Meta)
	}
}
