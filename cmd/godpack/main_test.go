package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSessionName tests the sessionName function
func TestSessionName(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"simple name", "myproject", "claude-myproject"},
		{"with dash", "my-project", "claude-my-project"},
		{"with slash", "money/shop", "claude-money/shop"},
		{"empty", "", "claude-"},
		{"with spaces", "my project", "claude-my project"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := sessionName(tt.input)
			if result != tt.expected {
				t.Errorf("sessionName(%q) = %q, want %q", tt.input, result, tt.expected)
			}
		})
	}
}

// TestGetSessionByTopic tests the getSessionByTopic function
func TestGetSessionByTopic(t *testing.T) {
	config := &Config{
		Sessions: map[string]*SessionInfo{
			"project1":   {TopicID: 100, Path: "/home/user/project1"},
			"project2":   {TopicID: 200, Path: "/home/user/project2"},
			"money/shop": {TopicID: 300, Path: "/home/user/money/shop"},
		},
	}

	tests := []struct {
		name     string
		topicID  int64
		expected string
	}{
		{"existing topic", 100, "project1"},
		{"another existing", 200, "project2"},
		{"nested path", 300, "money/shop"},
		{"non-existent", 999, ""},
		{"zero", 0, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := getSessionByTopic(config, tt.topicID)
			if result != tt.expected {
				t.Errorf("getSessionByTopic(config, %d) = %q, want %q", tt.topicID, result, tt.expected)
			}
		})
	}
}

// TestGetSessionByTopicNilSessions tests with nil sessions map
func TestGetSessionByTopicNilSessions(t *testing.T) {
	config := &Config{
		Sessions: nil,
	}
	result := getSessionByTopic(config, 100)
	if result != "" {
		t.Errorf("getSessionByTopic with nil sessions = %q, want empty string", result)
	}
}

// TestParseCallbackData tests parsing of callback_data (3-part legacy and 4-part format)
func TestParseCallbackData(t *testing.T) {
	tests := []struct {
		name            string
		data            string
		wantSession     string
		wantQuestionIdx int
		wantTotal       int
		wantOptionIdx   int
		wantOk          bool
	}{
		{"4 parts - first question", "mysession:0:3:1", "mysession", 0, 3, 1, true},
		{"4 parts - last question", "proj:2:3:0", "proj", 2, 3, 0, true},
		{"4 parts - single question", "s:0:1:0", "s", 0, 1, 0, true},
		{"3 parts - legacy", "session:1:2", "session", 1, 0, 2, true},
		{"3 parts - first question", "a:0:0", "a", 0, 0, 0, true},
		{"invalid - 2 parts", "x:1", "", 0, 0, 0, false},
		{"5 parts - multiselect", "a:1:2:3:1", "a", 1, 2, 3, true},
		{"5 parts - multiselect flag 0", "session:0:4:1:0", "session", 0, 4, 1, true},
		{"invalid - empty", "", "", 0, 0, 0, false},
		{"invalid - one part", "only", "", 0, 0, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotSession, gotQ, gotTotal, gotOpt, gotOk := parseCallbackData(tt.data)
			if gotOk != tt.wantOk || gotSession != tt.wantSession || gotQ != tt.wantQuestionIdx || gotTotal != tt.wantTotal || gotOpt != tt.wantOptionIdx {
				t.Errorf("parseCallbackData(%q) = (%q, %d, %d, %d, %v), want (%q, %d, %d, %d, %v)",
					tt.data, gotSession, gotQ, gotTotal, gotOpt, gotOk,
					tt.wantSession, tt.wantQuestionIdx, tt.wantTotal, tt.wantOptionIdx, tt.wantOk)
			}
		})
	}
}

// TestConfigSaveLoad tests saving and loading config
func TestConfigSaveLoad(t *testing.T) {
	// Create temp directory for test
	tmpDir := isolateHome(t) // Р3.2: HOME+TGTMUX_HOME на tmp

	// Test config
	config := &Config{
		BotToken: "test-token-123",
		ChatID:   12345,
		GroupID:  -67890,
		Sessions: map[string]*SessionInfo{
			"project1":   {TopicID: 100, Path: "/home/user/project1"},
			"money/shop": {TopicID: 200, Path: "/home/user/money/shop"},
		},
		Away: true,
	}

	// Save config
	if err := saveConfig(config); err != nil {
		t.Fatalf("saveConfig failed: %v", err)
	}

	// Verify file exists
	configPath := filepath.Join(tmpDir, ".godpack.json")
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		t.Fatal("Config file was not created")
	}

	// Load config
	loaded, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig failed: %v", err)
	}

	// Verify loaded config matches
	if loaded.BotToken != config.BotToken {
		t.Errorf("BotToken = %q, want %q", loaded.BotToken, config.BotToken)
	}
	if loaded.ChatID != config.ChatID {
		t.Errorf("ChatID = %d, want %d", loaded.ChatID, config.ChatID)
	}
	if loaded.GroupID != config.GroupID {
		t.Errorf("GroupID = %d, want %d", loaded.GroupID, config.GroupID)
	}
	if loaded.Away != config.Away {
		t.Errorf("Away = %v, want %v", loaded.Away, config.Away)
	}
	if len(loaded.Sessions) != len(config.Sessions) {
		t.Errorf("Sessions length = %d, want %d", len(loaded.Sessions), len(config.Sessions))
	}
	for name, info := range config.Sessions {
		loadedInfo := loaded.Sessions[name]
		if loadedInfo == nil || loadedInfo.TopicID != info.TopicID {
			t.Errorf("Sessions[%q].TopicID mismatch", name)
		}
	}
}

// TestConfigLoadNonExistent tests loading non-existent config
func TestConfigLoadNonExistent(t *testing.T) {
	isolateHome(t) // Р3.2: HOME+TGTMUX_HOME на tmp (пустой — файла нет)

	_, err := loadConfig()
	if err == nil {
		t.Error("loadConfig should fail for non-existent file")
	}
}

// TestConfigSessionsInitialized tests that Sessions map is initialized on load
func TestConfigSessionsInitialized(t *testing.T) {
	tmpDir := isolateHome(t) // Р3.2: HOME+TGTMUX_HOME на tmp

	// Write config without sessions field
	configPath := filepath.Join(tmpDir, ".godpack.json")
	data := []byte(`{"bot_token": "test", "chat_id": 123}`)
	if err := os.WriteFile(configPath, data, 0600); err != nil {
		t.Fatalf("Failed to write test config: %v", err)
	}

	loaded, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig failed: %v", err)
	}

	if loaded.Sessions == nil {
		t.Error("Sessions should be initialized to non-nil map")
	}
}

// TestGetLastAssistantMessage tests parsing transcript files
func TestGetLastAssistantMessage(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "tgtmux-test-*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	tests := []struct {
		name     string
		content  string
		expected string
	}{
		{
			name: "single assistant message",
			content: `{"type":"user","message":{"content":[{"type":"text","text":"hello"}]}}
{"type":"assistant","message":{"content":[{"type":"text","text":"Hello! How can I help?"}]}}`,
			expected: "Hello! How can I help?",
		},
		{
			name: "multiple assistant messages returns last",
			content: `{"type":"assistant","message":{"content":[{"type":"text","text":"First response"}]}}
{"type":"user","message":{"content":[{"type":"text","text":"more"}]}}
{"type":"assistant","message":{"content":[{"type":"text","text":"Second response"}]}}`,
			expected: "Second response",
		},
		{
			name:     "no assistant messages",
			content:  `{"type":"user","message":{"content":[{"type":"text","text":"hello"}]}}`,
			expected: "",
		},
		{
			name:     "empty file",
			content:  "",
			expected: "",
		},
		{
			name:     "invalid json",
			content:  "not json at all",
			expected: "",
		},
		{
			name:     "mixed content types",
			content:  `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"bash"},{"type":"text","text":"Done!"}]}}`,
			expected: "Done!",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Write test file
			filePath := filepath.Join(tmpDir, tt.name+".jsonl")
			if err := os.WriteFile(filePath, []byte(tt.content), 0644); err != nil {
				t.Fatalf("Failed to write test file: %v", err)
			}

			result := getLastAssistantMessage(filePath, true)
			if result != tt.expected {
				t.Errorf("getLastAssistantMessage() = %q, want %q", result, tt.expected)
			}
		})
	}
}

// TestGetLastAssistantMessageNonExistent tests with non-existent file
func TestGetLastAssistantMessageNonExistent(t *testing.T) {
	result := getLastAssistantMessage("/nonexistent/path/file.jsonl", true)
	if result != "" {
		t.Errorf("getLastAssistantMessage for non-existent file = %q, want empty", result)
	}
}

// TestConfigJSON tests JSON marshaling/unmarshaling
func TestConfigJSON(t *testing.T) {
	config := &Config{
		BotToken: "token123",
		ChatID:   12345,
		GroupID:  -67890,
		Sessions: map[string]*SessionInfo{
			"test": {TopicID: 100, Path: "/home/user/test"},
		},
		Away: true,
	}

	data, err := json.Marshal(config)
	if err != nil {
		t.Fatalf("Marshal failed: %v", err)
	}

	var loaded Config
	if err := json.Unmarshal(data, &loaded); err != nil {
		t.Fatalf("Unmarshal failed: %v", err)
	}

	if loaded.BotToken != config.BotToken {
		t.Errorf("BotToken mismatch")
	}
}

// TestHookDataJSON tests HookData JSON parsing
func TestHookDataJSON(t *testing.T) {
	jsonStr := `{"cwd":"/Users/test/project","transcript_path":"/tmp/transcript.jsonl","session_id":"abc123"}`

	var hookData HookData
	if err := json.Unmarshal([]byte(jsonStr), &hookData); err != nil {
		t.Fatalf("Unmarshal failed: %v", err)
	}

	if hookData.Cwd != "/Users/test/project" {
		t.Errorf("Cwd = %q, want %q", hookData.Cwd, "/Users/test/project")
	}
	if hookData.TranscriptPath != "/tmp/transcript.jsonl" {
		t.Errorf("TranscriptPath = %q, want %q", hookData.TranscriptPath, "/tmp/transcript.jsonl")
	}
	if hookData.SessionID != "abc123" {
		t.Errorf("SessionID = %q, want %q", hookData.SessionID, "abc123")
	}
}

// TestMessageTruncation tests that long messages are truncated
func TestMessageTruncation(t *testing.T) {
	// The sendMessage function truncates at 4000 chars
	// We test the truncation logic directly
	const maxLen = 4000

	tests := []struct {
		name       string
		inputLen   int
		shouldTrim bool
	}{
		{"short message", 100, false},
		{"exactly max", maxLen, false},
		{"over max", maxLen + 100, true},
		{"way over max", 10000, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create message of specified length
			text := make([]byte, tt.inputLen)
			for i := range text {
				text[i] = 'a'
			}
			msg := string(text)

			// Apply same truncation logic as sendMessage
			if len(msg) > maxLen {
				msg = msg[:maxLen] + "\n... (truncated)"
			}

			if tt.shouldTrim {
				if len(msg) <= tt.inputLen {
					// Should have been truncated
					if len(msg) != maxLen+len("\n... (truncated)") {
						t.Errorf("truncated length = %d, want %d", len(msg), maxLen+len("\n... (truncated)"))
					}
				}
			} else {
				if len(msg) != tt.inputLen {
					t.Errorf("message was unexpectedly modified")
				}
			}
		})
	}
}

// TestListTmuxSessionsParsing tests the session list parsing logic
func TestListTmuxSessionsParsing(t *testing.T) {
	// Test the parsing logic that filters claude- prefixed sessions
	testData := []struct {
		sessionName string
		shouldMatch bool
	}{
		{"claude-myproject", true},
		{"claude-money/shop", true},
		{"other-session", false},
		{"claude-", true},
		{"notclaude-test", false},
	}

	for _, tt := range testData {
		t.Run(tt.sessionName, func(t *testing.T) {
			hasPrefix := len(tt.sessionName) >= 7 && tt.sessionName[:7] == "claude-"
			if hasPrefix != tt.shouldMatch {
				t.Errorf("prefix check for %q = %v, want %v", tt.sessionName, hasPrefix, tt.shouldMatch)
			}
		})
	}
}

// TestConfigFilePermissions tests that config is saved with correct permissions
func TestConfigFilePermissions(t *testing.T) {
	tmpDir := isolateHome(t) // Р3.2: HOME+TGTMUX_HOME на tmp

	config := &Config{
		BotToken: "secret-token",
		ChatID:   12345,
		Sessions: make(map[string]*SessionInfo),
	}

	if err := saveConfig(config); err != nil {
		t.Fatalf("saveConfig failed: %v", err)
	}

	configPath := filepath.Join(tmpDir, ".godpack.json")
	info, err := os.Stat(configPath)
	if err != nil {
		t.Fatalf("Failed to stat config file: %v", err)
	}

	// Check permissions are 0600 (owner read/write only)
	perm := info.Mode().Perm()
	if perm != 0600 {
		t.Errorf("Config file permissions = %o, want 0600", perm)
	}
}

// TestEmptySessionsMap tests behavior with empty sessions
func TestEmptySessionsMap(t *testing.T) {
	config := &Config{
		Sessions: make(map[string]*SessionInfo),
	}

	result := getSessionByTopic(config, 100)
	if result != "" {
		t.Errorf("getSessionByTopic with empty sessions = %q, want empty", result)
	}
}

// Helper function
func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(substr) == 0 ||
		(len(s) > 0 && len(substr) > 0 && findSubstring(s, substr)))
}

func findSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// TestValidateProjectPath tests the validateProjectPath function
func TestValidateProjectPath(t *testing.T) {
	home, _ := os.UserHomeDir()
	baseDir := filepath.Join(home, "projects")

	tests := []struct {
		name        string
		baseDir     string
		userPath    string
		wantErr     bool
		errContains string
		checkPath   func(t *testing.T, got string)
	}{
		// Valid relative paths
		{
			name:     "simple relative path",
			baseDir:  baseDir,
			userPath: "myproject",
			wantErr:  false,
			checkPath: func(t *testing.T, got string) {
				if !filepath.HasPrefix(got, baseDir) {
					t.Errorf("path %q not under baseDir %q", got, baseDir)
				}
			},
		},
		{
			name:     "relative path with subdirs",
			baseDir:  baseDir,
			userPath: "projects/myproject",
			wantErr:  false,
			checkPath: func(t *testing.T, got string) {
				// Should sanitize to just "myproject"
				if filepath.Base(got) != "myproject" {
					t.Errorf("path basename = %q, want 'myproject'", filepath.Base(got))
				}
			},
		},
		{
			name:     "relative path with trailing slash",
			baseDir:  baseDir,
			userPath: "myproject/",
			wantErr:  false,
		},

		// Path traversal attacks - should fail
		{
			name:        "path traversal with ..",
			baseDir:     baseDir,
			userPath:    "../../../etc",
			wantErr:     true,
			errContains: "escape",
		},
		{
			name:        "path traversal mixed",
			baseDir:     baseDir,
			userPath:    "myproject/../../etc",
			wantErr:     true,
			errContains: "escape",
		},
		{
			name:        "dotdot only",
			baseDir:     baseDir,
			userPath:    "..",
			wantErr:     true,
			errContains: "invalid",
		},
		{
			name:        "dot only",
			baseDir:     baseDir,
			userPath:    ".",
			wantErr:     true,
			errContains: "invalid",
		},
		{
			name:        "empty string",
			baseDir:     baseDir,
			userPath:    "",
			wantErr:     true,
			errContains: "invalid",
		},

		// Absolute paths - allowed without ..
		{
			name:     "valid absolute path",
			baseDir:  baseDir,
			userPath: "/usr/local/project",
			wantErr:  false,
			checkPath: func(t *testing.T, got string) {
				if got != "/usr/local/project" {
					t.Errorf("path = %q, want '/usr/local/project'", got)
				}
			},
		},
		{
			name:        "absolute path with ..",
			baseDir:     baseDir,
			userPath:    "/usr/../etc",
			wantErr:     true,
			errContains: "..",
		},

		// Home-relative paths
		{
			name:     "valid home relative path",
			baseDir:  baseDir,
			userPath: "~/myproject",
			wantErr:  false,
			checkPath: func(t *testing.T, got string) {
				if !filepath.HasPrefix(got, home) {
					t.Errorf("path %q not under home %q", got, home)
				}
			},
		},
		{
			name:     "home tilde only",
			baseDir:  baseDir,
			userPath: "~",
			wantErr:  false,
			checkPath: func(t *testing.T, got string) {
				if got != home {
					t.Errorf("path = %q, want home %q", got, home)
				}
			},
		},
		{
			name:        "home relative with ..",
			baseDir:     baseDir,
			userPath:    "~/../etc",
			wantErr:     true,
			errContains: "escape",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := validateProjectPath(tt.baseDir, tt.userPath)

			if tt.wantErr {
				if err == nil {
					t.Errorf("validateProjectPath() expected error, got nil")
					return
				}
				if tt.errContains != "" && !strings.Contains(err.Error(), tt.errContains) {
					t.Errorf("error = %q, want error containing %q", err, tt.errContains)
				}
				return
			}

			if err != nil {
				t.Errorf("validateProjectPath() unexpected error: %v", err)
				return
			}

			if tt.checkPath != nil {
				tt.checkPath(t, got)
			}
		})
	}
}

// TestResolveBackendEnv tests the backend resolution rules
func TestResolveBackendEnv(t *testing.T) {
	glmEnv := map[string]string{
		"ANTHROPIC_BASE_URL":             "https://api.z.ai/api/anthropic",
		"ANTHROPIC_DEFAULT_SONNET_MODEL": "glm-5.1",
	}
	lmEnv := map[string]string{
		"ANTHROPIC_BASE_URL":   "http://localhost:1234",
		"ANTHROPIC_AUTH_TOKEN": "lmstudio",
	}

	tests := []struct {
		name      string
		cfg       *Config
		shortName string
		wantNil   bool
		wantToken string // expected ANTHROPIC_AUTH_TOKEN; "" means absent
		wantURL   string // expected ANTHROPIC_BASE_URL
	}{
		{
			name:      "nil config",
			cfg:       nil,
			shortName: "foo",
			wantNil:   true,
		},
		{
			name:      "no backends configured",
			cfg:       &Config{Sessions: map[string]*SessionInfo{"foo": {Backend: "glm"}}},
			shortName: "foo",
			wantNil:   true,
		},
		{
			name: "session tag wins over default",
			cfg: &Config{
				DefaultBackend: "glm",
				Backends:       map[string]map[string]string{"glm": glmEnv, "lmstudio": lmEnv},
				Sessions:       map[string]*SessionInfo{"foo": {Backend: "lmstudio"}},
			},
			shortName: "foo",
			wantToken: "lmstudio",
			wantURL:   "http://localhost:1234",
		},
		{
			name: "fallback to default_backend",
			cfg: &Config{
				DefaultBackend: "glm",
				Backends:       map[string]map[string]string{"glm": glmEnv},
				Sessions:       map[string]*SessionInfo{"foo": {}},
			},
			shortName: "foo",
			wantURL:   "https://api.z.ai/api/anthropic",
			wantToken: "", // glm env intentionally has no ANTHROPIC_AUTH_TOKEN (optional)
		},
		{
			name:      "no default, no tag → nil",
			cfg:       &Config{Backends: map[string]map[string]string{"glm": glmEnv}},
			shortName: "foo",
			wantNil:   true,
		},
		{
			name: "session tag points to missing backend → nil",
			cfg: &Config{
				Backends: map[string]map[string]string{"glm": glmEnv},
				Sessions: map[string]*SessionInfo{"foo": {Backend: "typo"}},
			},
			shortName: "foo",
			wantNil:   true,
		},
		{
			name: "default_backend points to missing backend → nil",
			cfg: &Config{
				DefaultBackend: "typo",
				Backends:       map[string]map[string]string{"glm": glmEnv},
			},
			shortName: "foo",
			wantNil:   true,
		},
		{
			name: "unknown session → default_backend",
			cfg: &Config{
				DefaultBackend: "glm",
				Backends:       map[string]map[string]string{"glm": glmEnv},
				Sessions:       map[string]*SessionInfo{"other": {Backend: "lmstudio"}},
			},
			shortName: "foo",
			wantURL:   "https://api.z.ai/api/anthropic",
		},
		{
			name: "session lookup with nil info is safe",
			cfg: &Config{
				DefaultBackend: "glm",
				Backends:       map[string]map[string]string{"glm": glmEnv},
				Sessions:       map[string]*SessionInfo{"foo": nil},
			},
			shortName: "foo",
			wantURL:   "https://api.z.ai/api/anthropic",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resolveBackendEnv(tt.cfg, tt.shortName)
			if tt.wantNil {
				if got != nil {
					t.Errorf("resolveBackendEnv() = %v, want nil", got)
				}
				return
			}
			if got == nil {
				t.Fatalf("resolveBackendEnv() = nil, want non-nil")
			}
			if tt.wantURL != "" && got["ANTHROPIC_BASE_URL"] != tt.wantURL {
				t.Errorf("ANTHROPIC_BASE_URL = %q, want %q", got["ANTHROPIC_BASE_URL"], tt.wantURL)
			}
			if token, ok := got["ANTHROPIC_AUTH_TOKEN"]; ok {
				if tt.wantToken == "" {
					t.Errorf("ANTHROPIC_AUTH_TOKEN present (%q), want absent", token)
				} else if token != tt.wantToken {
					t.Errorf("ANTHROPIC_AUTH_TOKEN = %q, want %q", token, tt.wantToken)
				}
			} else if tt.wantToken != "" {
				t.Errorf("ANTHROPIC_AUTH_TOKEN absent, want %q", tt.wantToken)
			}
		})
	}
}

// TestResolveBackendEnvForCwd tests cwd-based backend resolution used by runClaudeRaw
// to bypass the tmux tty. Pure in-memory; no saveConfig, no HOME.
func TestResolveBackendEnvForCwd(t *testing.T) {
	// gpuEnv carries a model name with underscores — the exact case.
	// The value MUST survive resolution byte-for-byte (no shell/tty in the path).
	gpuEnv := map[string]string{
		"ANTHROPIC_BASE_URL": "http://localhost:8000",
		"ANTHROPIC_MODEL":    "gemma-4-26B-A4B-it-UD-Q4_K_M",
	}
	glmEnv := map[string]string{
		"ANTHROPIC_BASE_URL":             "https://api.z.ai/api/anthropic",
		"ANTHROPIC_DEFAULT_SONNET_MODEL": "glm-5.1",
	}

	tests := []struct {
		name    string
		cfg     *Config
		cwd     string
		wantNil bool
		wantEnv map[string]string // expected resolved env map
	}{
		{
			name:    "nil config",
			cfg:     nil,
			cwd:     "/work/foo",
			wantNil: true,
		},
		{
			name: "session matched by Path resolves its backend",
			cfg: &Config{
				Backends: map[string]map[string]string{"gpu": gpuEnv},
				Sessions: map[string]*SessionInfo{"foo": {Path: "/work/foo", Backend: "gpu"}},
			},
			cwd:     "/work/foo",
			wantEnv: gpuEnv,
		},
		{
			name: "underscores preserved byte-for-byte",
			cfg: &Config{
				Backends: map[string]map[string]string{"gpu": gpuEnv},
				Sessions: map[string]*SessionInfo{"foo": {Path: "/work/foo", Backend: "gpu"}},
			},
			cwd:     "/work/foo",
			wantEnv: gpuEnv,
		},
		{
			name: "cwd mismatch falls back to default_backend",
			cfg: &Config{
				DefaultBackend: "glm",
				Backends:       map[string]map[string]string{"glm": glmEnv, "gpu": gpuEnv},
				Sessions:       map[string]*SessionInfo{"foo": {Path: "/work/foo", Backend: "gpu"}},
			},
			cwd:     "/somewhere/else",
			wantEnv: glmEnv,
		},
		{
			name: "matched session with empty Backend falls back to default_backend",
			cfg: &Config{
				DefaultBackend: "glm",
				Backends:       map[string]map[string]string{"glm": glmEnv},
				Sessions:       map[string]*SessionInfo{"foo": {Path: "/work/foo"}},
			},
			cwd:     "/work/foo",
			wantEnv: glmEnv,
		},
		{
			name: "no default, no matching backend → nil",
			cfg: &Config{
				Backends: map[string]map[string]string{"gpu": gpuEnv},
				Sessions: map[string]*SessionInfo{"foo": {Path: "/work/foo", Backend: "gpu"}},
			},
			cwd:     "/other",
			wantNil: true,
		},
		{
			name: "session tag points to missing backend → nil",
			cfg: &Config{
				Backends: map[string]map[string]string{"gpu": gpuEnv},
				Sessions: map[string]*SessionInfo{"foo": {Path: "/work/foo", Backend: "typo"}},
			},
			cwd:     "/work/foo",
			wantNil: true,
		},
		{
			name: "empty cwd does not falsely match an empty Path",
			cfg: &Config{
				DefaultBackend: "glm",
				Backends:       map[string]map[string]string{"glm": glmEnv},
				Sessions:       map[string]*SessionInfo{"foo": {Path: "", Backend: "glm"}},
			},
			cwd:     "",
			wantEnv: glmEnv, // default_backend still applies
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resolveBackendEnvForCwd(tt.cfg, tt.cwd)
			if tt.wantNil {
				if got != nil {
					t.Errorf("resolveBackendEnvForCwd() = %v, want nil", got)
				}
				return
			}
			if got == nil {
				t.Fatalf("resolveBackendEnvForCwd() = nil, want non-nil")
			}
			if len(got) != len(tt.wantEnv) {
				t.Errorf("resolved env size = %d, want %d (%v)", len(got), len(tt.wantEnv), got)
			}
			for k, want := range tt.wantEnv {
				if got[k] != want {
					t.Errorf("env[%q] = %q, want %q", k, got[k], want)
				}
			}
		})
	}
}

// TestDescribeBackend tests the human-readable backend description
func TestDescribeBackend(t *testing.T) {
	glmEnv := map[string]string{
		"ANTHROPIC_BASE_URL":             "https://api.z.ai/api/anthropic",
		"ANTHROPIC_DEFAULT_SONNET_MODEL": "glm-5.1",
	}

	tests := []struct {
		name     string
		cfg      *Config
		short    string
		contains string
	}{
		{"nil cfg", nil, "foo", "(no config)"},
		{"no backend", &Config{}, "foo", "(none"},
		{"default backend", &Config{DefaultBackend: "glm", Backends: map[string]map[string]string{"glm": glmEnv}}, "foo", "glm"},
		{"missing backend", &Config{DefaultBackend: "typo", Backends: map[string]map[string]string{"glm": glmEnv}}, "foo", "MISSING"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := describeBackend(tt.cfg, tt.short)
			if !strings.Contains(got, tt.contains) {
				t.Errorf("describeBackend() = %q, want substring %q", got, tt.contains)
			}
		})
	}
}
