package hooks

// types.go — контракт входных данных хуков Claude Code (stdin JSON) и
// транскрипта. Вынесено из main.go/hooks.go (волна hooks);
// JSON-контракт неизменен. В main — type-алиасы (hooks_shim.go).

// HookOption / HookQuestion / HookToolInput — поля HookData (Р2.3:
// именованы для передачи в хелперы parse/validate/act; JSON-контракт тот же).
type HookOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

type HookQuestion struct {
	Question    string       `json:"question"`
	Header      string       `json:"header"`
	MultiSelect bool         `json:"multiSelect"`
	Options     []HookOption `json:"options"`
}

type HookToolInput struct {
	// Raw input data for general tools (Bash, Read, etc.)
	Raw map[string]interface{} `json:"input"`
	// Questions for AskUserQuestion
	Questions []HookQuestion `json:"questions"`
}

// HookData represents data received from Claude hook
type HookData struct {
	Cwd            string        `json:"cwd"`
	TranscriptPath string        `json:"transcript_path"`
	SessionID      string        `json:"session_id"`
	HookEventName  string        `json:"hook_event_name"`
	ToolName       string        `json:"tool_name"`
	Prompt         string        `json:"prompt"`       // For UserPromptSubmit hook
	Notification   string        `json:"notification"` // For Notification hook
	ToolInput      HookToolInput `json:"tool_input"`
}

// TranscriptEntry represents a single line in the transcript JSONL file
type TranscriptEntry struct {
	Type    string             `json:"type"`
	Message *TranscriptMessage `json:"message,omitempty"`
}

// TranscriptMessage represents the message content in a transcript entry
type TranscriptMessage struct {
	Content []ContentBlock `json:"content"`
}

// ContentBlock represents a block of content (text, tool_use, tool_result, etc.)
type ContentBlock struct {
	Type    string `json:"type"`
	Text    string `json:"text,omitempty"`
	Content string `json:"content,omitempty"` // For tool_result
}
