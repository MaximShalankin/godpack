// analyze.go — разбор Claude-транскрипта в «волны контекста»
// : одна волна = один API-вызов (assistant-запись с usage),
// её контекст = накопленные к этому моменту сообщения + system/tools из
// api-request-shape. Точная сумма волны берётся из usage, а разбивка по
// слоям — оценка по объёму, отмасштабированная к этой сумме.
package waves

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Layer — слой контекста (порядок в layerDefs = порядок сверху вниз в
// сетке и в таблице).
type Layer struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Color string `json:"color"`
}

var layerDefs = []Layer{
	{ID: "harness", Title: "Harness", Color: "#9aa3ad"},
	{ID: "injected", Title: "Injected", Color: "#b48bd6"},
	{ID: "user", Title: "User", Color: "#f2b84b"},
	{ID: "assistant", Title: "Assistant", Color: "#4f8fd8"},
	{ID: "reasoning", Title: "Reasoning", Color: "#8e7cc3"},
	{ID: "calls", Title: "Calls", Color: "#c98a4b"},
	{ID: "local", Title: "Local", Color: "#6fbf8f"},
	{ID: "shell", Title: "Shell", Color: "#7fb3c8"},
	{ID: "tool", Title: "Other tool", Color: "#8fb3a8"},
	{ID: "unknown", Title: "Unknown", Color: "#cfd3d8"},
}

var layerOrder = func() map[string]int {
	m := make(map[string]int, len(layerDefs))
	for i, d := range layerDefs {
		m[d.ID] = i
	}
	return m
}()

// Layers возвращает определения слоёв для API/UI.
func Layers() []Layer {
	out := make([]Layer, len(layerDefs))
	copy(out, layerDefs)
	return out
}

// Item — один элемент контекста (строка таблицы).
type Item struct {
	Layer   string `json:"layer"`
	Source  string `json:"source,omitempty"`
	Op      string `json:"op,omitempty"`
	Preview string `json:"preview,omitempty"`
	Tokens  int64  `json:"tokens,omitempty"`
	Line    int    `json:"line,omitempty"`
	// Est — сырая оценка объёма (не отдаётся в JSON); Tokens считается
	// масштабированием под точную сумму волны.
	Est float64 `json:"-"`
}

// Wave — сводка одного API-вызова.
type Wave struct {
	Index  int              `json:"i"`
	TS     time.Time        `json:"ts,omitempty"`
	Total  int64            `json:"total"`
	Layers map[string]int64 `json:"layers"`
	Items  int              `json:"items"`
	// Cut — сколько элементов накоплено до этого вызова (для деталей).
	Cut int `json:"-"`
	// Shape — индекс снимка system/tools, действовавшего в этой волне
	// (после ToolSearch набор инструментов может меняться).
	Shape int `json:"-"`
}

type shapeSnap struct {
	Items []Item
	Raw   float64
}

// Analysis — результат разбора одного транскрипта.
type Analysis struct {
	Path        string
	File        string
	SID         string
	Model       string
	Items       []Item // всё, что накопилось в контексте
	Waves       []Wave
	Notes       []string
	TotalTokens int64 // сумма total по волнам («logged tokens»)
	LineCount   int

	shapes    []shapeSnap
	shapeIdx  int
	running   map[string]float64
	toolNames map[string]string
	seenUsage map[string]bool
	seenBlock map[string]bool
}

// --- сырые структуры транскрипта -------------------------------------

type rawLine struct {
	Type        string          `json:"type"`
	Timestamp   string          `json:"timestamp"`
	IsSidechain bool            `json:"isSidechain"`
	SessionID   string          `json:"sessionId"`
	Message     *rawMessage     `json:"message"`
	Attachment  json.RawMessage `json:"attachment"`
	Shape       json.RawMessage `json:"shape"`
}

type rawMessage struct {
	ID      string          `json:"id"`
	Model   string          `json:"model"`
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
	Usage   *rawUsage       `json:"usage"`
}

type rawUsage struct {
	InputTokens              int64 `json:"input_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
}

func (u *rawUsage) totalIn() int64 {
	if u == nil {
		return 0
	}
	return u.InputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
}

type shapeDoc struct {
	System []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"system"`
	Tools []struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		InputSchema json.RawMessage `json:"input_schema"`
	} `json:"tools"`
}

// --- оценка токенов ----------------------------------------------------

// estimateText — эвристика объёма: латиница/код ~3.6 байта на токен,
// кириллица/эмодзи ~2.2 символа на токен. Точную сумму даёт usage;
// коэффициент пересчёта применяется на уровне волны.
func estimateText(s string) float64 {
	if s == "" {
		return 0
	}
	ascii, non := 0, 0
	for _, r := range s {
		if r < 128 {
			ascii++
		} else {
			non++
		}
	}
	return float64(ascii)/3.6 + float64(non)/2.2
}

const (
	imageTokens    = 1600.0
	documentTokens = 2000.0
)

func estimateRaw(raw json.RawMessage) float64 {
	if len(raw) == 0 {
		return 0
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return estimateText(s)
	}
	return estimateText(string(raw))
}

// estimateContent — content tool_result: строка или массив блоков.
func estimateContent(raw json.RawMessage) (string, float64) {
	if len(raw) == 0 {
		return "", 0
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, estimateText(s)
	}
	var blocks []block
	if json.Unmarshal(raw, &blocks) != nil {
		return string(raw), estimateRaw(raw)
	}
	var text strings.Builder
	total := 0.0
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if text.Len() > 0 {
				text.WriteString("\n")
			}
			text.WriteString(b.Text)
			total += estimateText(b.Text)
		case "image":
			if text.Len() == 0 {
				text.WriteString("[image]")
			}
			total += imageTokens
		case "document":
			if text.Len() == 0 {
				text.WriteString("[document]")
			}
			total += documentTokens
		default:
			total += estimateRaw(raw)
		}
	}
	return text.String(), total
}

func preview(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return ""
	}
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func looksInjected(s string) bool {
	return strings.Contains(s, "<system-reminder>") ||
		strings.Contains(s, "<task-notification>") ||
		strings.HasPrefix(strings.TrimSpace(s), "[SYSTEM NOTIFICATION")
}

// toolLayer — слой результата инструмента.
func toolLayer(name string) string {
	switch name {
	case "Read", "Glob", "Grep", "LS", "Edit", "MultiEdit", "Write",
		"NotebookRead", "NotebookEdit":
		return "local"
	case "Bash", "BashOutput", "KillShell", "KillBash":
		return "shell"
	case "":
		return "unknown"
	default:
		return "tool"
	}
}

// toolInputPreview — человеческое превью входа инструмента.
func toolInputPreview(input json.RawMessage) string {
	if len(input) == 0 {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(input, &m) == nil {
		for _, k := range []string{"command", "file_path", "path", "pattern",
			"url", "query", "prompt", "description", "task", "name"} {
			if v, ok := m[k].(string); ok && v != "" {
				return preview(v, 180)
			}
		}
	}
	return preview(string(input), 180)
}

// --- разбор ------------------------------------------------------------

// AnalyzeTranscript читает транскрипт и строит волны.
func AnalyzeTranscript(path string) (*Analysis, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	a := &Analysis{
		Path:      path,
		File:      filepath.Base(path),
		running:   map[string]float64{},
		toolNames: map[string]string{},
		seenUsage: map[string]bool{},
		shapeIdx:  -1,
	}
	br := bufio.NewReaderSize(f, 1<<20)
	lineNo := 0
	var skipped int
	for {
		raw, rerr := br.ReadString('\n')
		if len(raw) > 0 {
			lineNo++
			a.LineCount = lineNo
			a.consumeLine(strings.TrimRight(raw, "\r\n"), lineNo)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			skipped++
			break
		}
	}
	if skipped > 0 {
		a.Notes = append(a.Notes, fmt.Sprintf("чтение прервано на строке %d", lineNo))
	}
	if len(a.shapes) == 0 {
		a.Notes = append(a.Notes, "system prompt/инструменты не найдены в транскрипте (старый формат) — слой Harness не показан")
	}
	a.Notes = append(a.Notes,
		"суммы волн — точные (usage API); разбивка по слоям — оценка по объёму, отмасштабированная к сумме")
	if a.Model == "" {
		a.Model = "—"
	}
	return a, nil
}

func (a *Analysis) consumeLine(line string, lineNo int) {
	if line == "" {
		return
	}
	var l rawLine
	if json.Unmarshal([]byte(line), &l) != nil {
		return
	}
	if l.SessionID != "" && a.SID == "" {
		a.SID = l.SessionID
	}
	ts := parseTime(l.Timestamp)
	if l.IsSidechain {
		return
	}
	switch l.Type {
	case "api-request-shape":
		a.setShape(l.Shape, lineNo)
	case "api-request":
		// Метаданные запроса (params) в контекст не входят.
	case "attachment":
		if it, ok := attachmentItem(l.Attachment, lineNo); ok {
			a.addItem(it)
		}
	case "user":
		a.addUser(l.Message, lineNo)
	case "assistant":
		a.addAssistant(l.Message, lineNo, ts)
	}
}

func (a *Analysis) setShape(raw json.RawMessage, lineNo int) {
	if len(raw) == 0 {
		return
	}
	var doc shapeDoc
	if json.Unmarshal(raw, &doc) != nil {
		return
	}
	var items []Item
	total := 0.0
	for i, s := range doc.System {
		if s.Text == "" {
			continue
		}
		est := estimateText(s.Text)
		items = append(items, Item{
			Layer: "harness", Source: "system",
			Op:      fmt.Sprintf("system prompt #%d", i+1),
			Preview: preview(s.Text, 180), Est: est, Line: lineNo,
		})
		total += est
	}
	for _, t := range doc.Tools {
		est := estimateText(t.Name + "\n" + t.Description + "\n" + string(t.InputSchema))
		items = append(items, Item{
			Layer: "harness", Source: "tools", Op: t.Name,
			Preview: preview(firstNonEmpty(t.Description, t.Name), 180),
			Est:     est, Line: lineNo,
		})
		total += est
	}
	if len(items) == 0 {
		return
	}
	a.shapes = append(a.shapes, shapeSnap{Items: items, Raw: total})
	a.shapeIdx = len(a.shapes) - 1
}

func (a *Analysis) currentShape() *shapeSnap {
	if a.shapeIdx < 0 || a.shapeIdx >= len(a.shapes) {
		return nil
	}
	return &a.shapes[a.shapeIdx]
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func (a *Analysis) addItem(it Item) {
	if it.Layer == "" {
		it.Layer = "unknown"
	}
	a.Items = append(a.Items, it)
	a.running[it.Layer] += it.Est
}

func (a *Analysis) addUser(msg *rawMessage, lineNo int) {
	if msg == nil {
		return
	}
	var s string
	if json.Unmarshal(msg.Content, &s) == nil {
		layer := "user"
		if looksInjected(s) {
			layer = "injected"
		}
		a.addItem(Item{
			Layer: layer, Source: "user", Op: "message",
			Preview: preview(s, 180), Est: estimateText(s), Line: lineNo,
		})
		return
	}
	var blocks []block
	if json.Unmarshal(msg.Content, &blocks) != nil {
		return
	}
	for _, b := range blocks {
		switch b.Type {
		case "text":
			layer := "user"
			if looksInjected(b.Text) {
				layer = "injected"
			}
			a.addItem(Item{
				Layer: layer, Source: "user", Op: "message",
				Preview: preview(b.Text, 180), Est: estimateText(b.Text), Line: lineNo,
			})
		case "tool_result":
			name := a.toolNames[b.ToolUseID]
			text, est := estimateContent(b.Content)
			a.addItem(Item{
				Layer: toolLayer(name), Source: "tool_result", Op: name,
				Preview: preview(text, 180), Est: est, Line: lineNo,
			})
		case "image":
			a.addItem(Item{
				Layer: "user", Source: "attachment", Op: "image",
				Preview: "[image]", Est: imageTokens, Line: lineNo,
			})
		}
	}
}

func (a *Analysis) addAssistant(msg *rawMessage, lineNo int, ts time.Time) {
	if msg == nil {
		return
	}
	// Волна — первый уникальный message.id с непустым input-usage.
	if msg.ID != "" && msg.Model != "<synthetic>" && !a.seenUsage[msg.ID] &&
		msg.Usage.totalIn() > 0 {
		a.seenUsage[msg.ID] = true
		a.emitWave(ts, msg.Usage.totalIn(), len(a.Items))
	}
	if msg.Model != "" && msg.Model != "<synthetic>" {
		a.Model = msg.Model
	}
	var blocks []block
	if json.Unmarshal(msg.Content, &blocks) != nil {
		return
	}
	for _, b := range blocks {
		switch b.Type {
		case "thinking":
			a.addItem(Item{
				Layer: "reasoning", Source: "thinking", Op: "thinking",
				Preview: preview(b.Thinking, 180), Est: estimateText(b.Thinking), Line: lineNo,
			})
		case "text":
			if b.Text == "" {
				continue
			}
			a.addItem(Item{
				Layer: "assistant", Source: "assistant", Op: "text",
				Preview: preview(b.Text, 180), Est: estimateText(b.Text), Line: lineNo,
			})
		case "tool_use":
			if b.ID != "" {
				a.toolNames[b.ID] = b.Name
			}
			a.addItem(Item{
				Layer: "calls", Source: "tool_use", Op: b.Name,
				Preview: toolInputPreview(b.Input),
				Est:     estimateRaw(b.Input), Line: lineNo,
			})
		}
	}
}

func (a *Analysis) emitWave(ts time.Time, total int64, cut int) {
	raw := make(map[string]float64, len(a.running)+1)
	for k, v := range a.running {
		raw[k] = v
	}
	snap := a.currentShape()
	shapeItems := 0
	if snap != nil {
		if snap.Raw > 0 {
			raw["harness"] += snap.Raw
		}
		shapeItems = len(snap.Items)
	}
	layers := distribute(raw, total)
	a.Waves = append(a.Waves, Wave{
		Index: len(a.Waves), TS: ts, Total: total, Layers: layers,
		Items: cut + shapeItems, Cut: cut, Shape: a.shapeIdx,
	})
	a.TotalTokens += total
}

// distribute — раскладывает total по слоям пропорционально оценкам.
func distribute(raw map[string]float64, total int64) map[string]int64 {
	out := map[string]int64{}
	if total <= 0 {
		return out
	}
	sum := 0.0
	for _, v := range raw {
		if v > 0 {
			sum += v
		}
	}
	if sum <= 0 {
		out["unknown"] = total
		return out
	}
	var assigned int64
	maxID, maxVal := "", int64(0)
	for _, def := range layerDefs {
		v := raw[def.ID]
		if v <= 0 {
			continue
		}
		t := int64(v * float64(total) / sum) // floor: assigned <= total
		if t <= 0 {
			continue
		}
		out[def.ID] = t
		assigned += t
		if t > maxVal {
			maxVal, maxID = t, def.ID
		}
	}
	if assigned != total {
		if maxID == "" {
			maxID = "unknown"
		}
		out[maxID] += total - assigned
	}
	return out
}

// Detail — элементы контекста волны с токенами, отмасштабированными под
// точную сумму wave.Total. Возвращает все элементы (лимит — на стороне
// HTTP), сгруппированные по слоям в порядке сетки.
func (a *Analysis) Detail(index int) (Wave, []Item, bool) {
	if index < 0 || index >= len(a.Waves) {
		return Wave{}, nil, false
	}
	w := a.Waves[index]
	all := make([]Item, 0, w.Cut+16)
	if w.Shape >= 0 && w.Shape < len(a.shapes) {
		all = append(all, a.shapes[w.Shape].Items...)
	}
	all = append(all, a.Items[:w.Cut]...)
	sort.SliceStable(all, func(i, j int) bool {
		oi, oj := layerOrder[all[i].Layer], layerOrder[all[j].Layer]
		if oi != oj {
			return oi < oj
		}
		return false
	})
	sum := 0.0
	for _, it := range all {
		sum += it.Est
	}
	if sum > 0 {
		scale := float64(w.Total) / sum
		var assigned int64
		maxIdx := -1
		maxTok := int64(0)
		for i := range all {
			t := int64(all[i].Est * scale)
			if t < 0 {
				t = 0
			}
			all[i].Tokens = t
			assigned += t
			if t > maxTok {
				maxTok, maxIdx = t, i
			}
		}
		if assigned != w.Total {
			if maxIdx >= 0 {
				all[maxIdx].Tokens += w.Total - assigned
			} else if w.Total > 0 {
				// Всё округлилось до нуля — отдаём сумму одной строкой,
				// чтобы таблица сходилась с заголовком.
				all = append(all, Item{Layer: "unknown", Source: "unknown",
					Op: "context", Preview: "мелкие элементы", Tokens: w.Total})
			}
		}
	} else if w.Total > 0 {
		all = append(all, Item{Layer: "unknown", Source: "unknown",
			Op: "context", Preview: "нет разбираемых элементов", Tokens: w.Total})
	}
	return w, all, true
}

func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.000Z"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// --- attachments -------------------------------------------------------

func attachmentItem(raw json.RawMessage, lineNo int) (Item, bool) {
	if len(raw) == 0 {
		return Item{}, false
	}
	var a map[string]any
	if json.Unmarshal(raw, &a) != nil {
		return Item{}, false
	}
	typ, _ := a["type"].(string)
	item := func(source, op, text string) (Item, bool) {
		return Item{
			Layer: "injected", Source: source, Op: op,
			Preview: preview(text, 180), Est: estimateText(text), Line: lineNo,
		}, true
	}
	switch typ {
	case "instructions":
		var paths []string
		var text strings.Builder
		for _, f := range sliceOfMaps(a["files"]) {
			if p, _ := f["path"].(string); p != "" {
				paths = append(paths, filepath.Base(p))
			}
			if c, _ := f["content"].(string); c != "" {
				text.WriteString(c)
				text.WriteString("\n")
			}
		}
		return item("instructions", strings.Join(paths, ", "), text.String())
	case "skill_listing":
		content, _ := a["content"].(string)
		n := len(slice(a["names"]))
		return item("skills", fmt.Sprintf("skills: %d", n), content)
	case "agent_listing_delta":
		lines := strings.Join(strSlice(a["addedLines"]), "\n")
		return item("agents", fmt.Sprintf("agents: %d", len(slice(a["addedTypes"]))), lines)
	case "deferred_tools_delta":
		lines := strings.Join(strSlice(a["addedLines"]), "\n")
		return item("tools", fmt.Sprintf("deferred: %d", len(strSlice(a["addedNames"]))), lines)
	case "environment":
		return item("environment", "snapshot", marshalLoose(a["snapshot"]))
	case "model":
		id := ""
		if m, ok := a["identity"].(map[string]any); ok {
			id, _ = m["modelId"].(string)
		}
		text, _ := a["text"].(string)
		return item("model", id, firstNonEmpty(text, marshalLoose(a)))
	case "session_context":
		return item("session", "git status", marshalLoose(a["context"]))
	case "date":
		d, _ := a["date"].(string)
		return item("date", d, d)
	case "hook_success":
		ev, _ := a["hookEvent"].(string)
		if ev != "SessionStart" && ev != "UserPromptSubmit" {
			return Item{}, false // tool/notification-хуки в контекст не входят
		}
		name, _ := a["hookName"].(string)
		text, _ := a["stdout"].(string)
		if text == "" {
			text, _ = a["content"].(string)
		}
		return item("hook:"+ev, firstNonEmpty(name, ev), text)
	case "queued_command":
		prompt, _ := a["prompt"].(string)
		return item("task", "notification", prompt)
	default:
		return Item{}, false
	}
}

func slice(v any) []any {
	s, _ := v.([]any)
	return s
}

func sliceOfMaps(v any) []map[string]any {
	raw, _ := v.([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, x := range raw {
		if m, ok := x.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func strSlice(v any) []string {
	raw, _ := v.([]any)
	out := make([]string, 0, len(raw))
	for _, x := range raw {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func marshalLoose(v any) string {
	if v == nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// --- кэш ---------------------------------------------------------------

type cacheEntry struct {
	path  string
	size  int64
	mtime time.Time
	at    time.Time
	a     *Analysis
}

var (
	cacheMu   sync.Mutex
	cacheMap  = map[string]*cacheEntry{}
	parseMu   sync.Mutex
	cacheKeep = 4
)

// CachedAnalysis разбирает транскрипт с кэшем по пути+размеру (+mtime
// для не-активных файлов): активный транскрипт растёт, но переписывается
// только append'ом, поэтому size достаточно; mtime учитываем для
// небольших файлов, которые могут перезаписываться.
func CachedAnalysis(path string) (*Analysis, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if a := cacheGet(path, fi); a != nil {
		return a, nil
	}
	parseMu.Lock()
	defer parseMu.Unlock()
	if a := cacheGet(path, fi); a != nil { // пока ждали — могли разобрать
		return a, nil
	}
	a, err := AnalyzeTranscript(path)
	if err != nil {
		return nil, err
	}
	cacheMu.Lock()
	cacheMap[path] = &cacheEntry{path: path, size: fi.Size(), mtime: fi.ModTime(), at: time.Now(), a: a}
	// Эвикция: держим не больше cacheKeep свежих разборов.
	if len(cacheMap) > cacheKeep {
		var oldest *cacheEntry
		for _, e := range cacheMap {
			if oldest == nil || e.at.Before(oldest.at) {
				oldest = e
			}
		}
		if oldest != nil && oldest.path != path {
			delete(cacheMap, oldest.path)
		}
	}
	cacheMu.Unlock()
	return a, nil
}

func cacheGet(path string, fi os.FileInfo) *Analysis {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	e, ok := cacheMap[path]
	if !ok {
		return nil
	}
	if e.size != fi.Size() {
		return nil
	}
	if fi.Size() < 4<<20 && !e.mtime.Equal(fi.ModTime()) {
		return nil
	}
	e.at = time.Now()
	return e.a
}
