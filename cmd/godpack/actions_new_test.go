package main

import (
	"strings"
	"testing"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

func TestParseNewSessionRequestJSON(t *testing.T) {
	req, err := parseNewSessionRequest(
		`{"name":"proj","path":"/tmp/proj","backend":"ds","harness":"generic","create_topic":false}`,
	)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if req.Name != "proj" || req.Path != "/tmp/proj" || req.Backend != "ds" ||
		req.Harness != "generic" || req.CreateTopic == nil || *req.CreateTopic {
		t.Fatalf("unexpected request: %+v", req)
	}
	if !req.fromWeb {
		t.Fatal("JSON request must be marked fromWeb")
	}
}

func TestParseNewSessionRequestSugar(t *testing.T) {
	req, err := parseNewSessionRequest("oc:proj")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if req.Name != "proj" || req.Harness != "opencode" || req.Docker || req.fromWeb {
		t.Fatalf("unexpected sugar request: %+v", req)
	}

	req, err = parseNewSessionRequest("docker:proj")
	if err != nil {
		t.Fatalf("parse docker: %v", err)
	}
	if !req.Docker || req.Name != "proj" {
		t.Fatalf("unexpected docker request: %+v", req)
	}
}

func TestParseNewSessionRequestInvalidJSON(t *testing.T) {
	if _, err := parseNewSessionRequest("{bad json"); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestActionNewFromRequestValidation(t *testing.T) {
	cfg := &tconfig.Config{
		DefaultBackend: "ds",
		Backends:       map[string]map[string]string{"ds": {}},
		Sessions: map[string]*tconfig.SessionInfo{
			"exists": {Path: "/tmp/exists"},
		},
	}
	ctx := &ActionContext{Config: cfg}

	cases := []struct {
		name string
		req  newSessionRequest
		want string
	}{
		{
			name: "empty name",
			req:  newSessionRequest{fromWeb: true},
			want: "Имя",
		},
		{
			name: "unknown harness",
			req:  newSessionRequest{Name: "p", Harness: "nope", fromWeb: true},
			want: "harness",
		},
		{
			name: "duplicate",
			req:  newSessionRequest{Name: "exists", fromWeb: true},
			want: "уже существует",
		},
		{
			name: "unknown backend",
			req:  newSessionRequest{Name: "p", Backend: "nope", fromWeb: true},
			want: "backend",
		},
		{
			name: "generic without topic",
			req: newSessionRequest{
				Name: "p", Harness: "generic", CreateTopic: boolPtr(false), fromWeb: true,
			},
			want: "топик",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := actionNewFromRequest(ctx, tc.req)
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.want)
			}
		})
	}
}
