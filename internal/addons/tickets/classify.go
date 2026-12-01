package tickets

// classify.go — авторазметка бесшапочных тикетов:
// файлы без строки `**Status:**` получают статус конвейером
// «эвристики → LLM → ручная сверка». Здесь — эвристики (порция 1,
// детерминированные, без записи) и вставка строки Status с
// провенанс-суффиксом (порция 3).
//
// Правила эвристик (порядок = приоритет):
// 1. маркер в заголовке: PARKED/ОТЛОЖЕН/ARCHIVED → DEFERRED;
// CANCELLED/SUPERSEDED/ОТМЕН* → CANCELLED (явный человеческий
// маркер сильнее чекбоксов);
// 2. все чекбоксы [x] (и есть хотя бы один) → DONE;
// 3. DONE/CLOSED/ГОТОВ/✅ в заголовке → DONE.
//
// Всё остальное — остаток на LLM (порция 2).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"

	tconfig "github.com/MaximShalankin/godpack/internal/config"
)

// Classification — предложение статуса для файла без строки Status.
type Classification struct {
	Migration        // From="" (строки нет), To — предложенный статус
	Reason    string // какое правило сработало (для отчёта и провенанса)
}

// ClassifyNoStatus — эвристический проход по бесшапочным тикетам
// реестра. heur — покрытые правилами, rest — остаток на LLM.
func ClassifyNoStatus(cfg *tconfig.Config) (heur, rest []Classification) {
	walkCards(cfg, func(c Card, full string) {
		if c.Status != StatusUnknown {
			return
		}
		cls := Classification{Migration: Migration{
			Project: c.Project, File: c.File, Path: full,
		}}
		if st, reason := heuristicStatus(c); st != "" {
			cls.To, cls.Reason = st, reason
			heur = append(heur, cls)
		} else {
			rest = append(rest, cls)
		}
	})
	return heur, rest
}

// titleTokens — слова заголовка в верхнем регистре (разбиение по
// не-буквам/не-цифрам: unicode-aware, «Undone» не матчится на DONE).
func titleTokens(title string) []string {
	return strings.FieldsFunc(title, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

func heuristicStatus(c Card) (status, reason string) {
	toks := titleTokens(c.Title)
	has := func(words ...string) string {
		for _, t := range toks {
			tu := strings.ToUpper(t)
			for _, w := range words {
				if tu == w {
					return w
				}
			}
		}
		return ""
	}
	if w := has("PARKED", "ОТЛОЖЕН", "ОТЛОЖЕНО", "ARCHIVED", "ARCHIVE"); w != "" {
		return "DEFERRED", "title:" + w
	}
	if w := has("CANCELLED", "CANCELED", "SUPERSEDED", "ОТМЕНЕН", "ОТМЕНЕНО", "ОТМЕНА"); w != "" {
		return "CANCELLED", "title:" + w
	}
	if c.Total > 0 && c.Done == c.Total {
		return "DONE", "checkboxes:all-done"
	}
	if w := has("DONE", "CLOSED", "ГОТОВ", "ГОТОВО"); w != "" {
		return "DONE", "title:" + w
	}
	// ✅ — не буква, токенайзер его режет; проверяем вхождением.
	if strings.Contains(c.Title, "✅") {
		return "DONE", "title:✅"
	}
	return "", ""
}

// --- Порция 2: LLM-разметка остатка через локальный ollama ---

// LLMOptions — настройки LLM-прохода.
type LLMOptions struct {
	Model     string // дефолт — interpreter.model из конфига
	BaseURL   string // дефолт — interp.OllamaDefaultURL
	Workers   int    // параллелизм (дефолт 8 — OLLAMA_NUM_PARALLEL)
	BodyRunes int    // сколько рун тела показать модели (дефолт 700)
	Limit     int    // >0 — только первые N файлов (пилот)
}

func (o *LLMOptions) withDefaults(cfg *tconfig.Config) {
	if o.Model == "" && cfg != nil {
		o.Model = cfg.Interpreter.Model
	}
	if o.BaseURL == "" {
		o.BaseURL = "http://127.0.0.1:11434/api/chat"
	}
	if o.Workers <= 0 {
		o.Workers = 8
	}
	if o.BodyRunes <= 0 {
		o.BodyRunes = 700
	}
}

// llmQuery — шов для тестов: один запрос к ollama (think:false, как у
// интерпретатора — иначе qwen3 зацикливается в thinking).
var llmQuery = func(opts LLMOptions, prompt string) (string, error) {
	reqBody, err := json.Marshal(map[string]any{
		"model":      opts.Model,
		"messages":   []map[string]string{{"role": "user", "content": prompt}},
		"think":      false,
		"stream":     false,
		"keep_alive": "10m",
		"options":    map[string]any{"temperature": 0.2, "num_predict": 48},
	})
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, opts.BaseURL, bytes.NewReader(reqBody))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	var out struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("ollama: bad reply: %.200s", body)
	}
	if out.Error != "" {
		return "", fmt.Errorf("ollama: %s", out.Error)
	}
	return out.Message.Content, nil
}

// classifyPrompt — промпт классификации одного тикета.
func classifyPrompt(c Classification, title, body string, mtime time.Time, done, total int) string {
	runes := []rune(body)
	if len(runes) > 700 {
		body = string(runes[:700]) + "…"
	}
	return fmt.Sprintf(`Ты классифицируешь старые тикеты задач. Выбери РОВНО один статус:
- DONE — работа завершена (есть итоги, результаты, отчёт о выполнении);
- IN_PROGRESS — работа явно идёт прямо сейчас (свежие записи о ходе работы);
- OPEN — не начата, но задача актуальна и ждёт исполнения;
- DEFERRED — отложена/заброшена, давно нет признаков активности;
- CANCELLED — явно отменена или заменена другой задачей.
Важно: OPEN ставь только при явных признаках актуальной незавершённой работы; давно нетронутое без признаков завершения — DEFERRED.
Ответь СТРОГО одним JSON без пояснений: {"status":"DONE","confidence":"high"} — confidence "high" только если уверен, иначе "low".

Проект: %s
Тикет: %s
Заголовок: %s
Изменён: %s
Чекбоксы: %d/%d выполнено
Текст:
%s`, c.Project, c.File, title, mtime.Format("2006-01-02"), done, total, body)
}

// llmReply — ожидаемый JSON ответа модели.
type llmReply struct {
	Status     string `json:"status"`
	Confidence string `json:"confidence"`
}

// statusSet — допустимые ответы (enum спеки).
var statusSet = map[string]bool{
	"OPEN": true, "IN_PROGRESS": true, "DONE": true,
	"DEFERRED": true, "CANCELLED": true,
}

// parseLLMReply — первый JSON-объект в ответе; статус в enum, иначе ошибка.
func parseLLMReply(s string) (llmReply, error) {
	i, j := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if i < 0 || j <= i {
		return llmReply{}, fmt.Errorf("нет JSON в ответе: %.80s", s)
	}
	var r llmReply
	if err := json.Unmarshal([]byte(s[i:j+1]), &r); err != nil {
		return llmReply{}, err
	}
	r.Status = strings.ToUpper(strings.TrimSpace(r.Status))
	if !statusSet[r.Status] {
		return llmReply{}, fmt.Errorf("статус вне enum: %q", r.Status)
	}
	return r, nil
}

// LLMClassify — разметка остатка через ollama: decided — уверенные
// (confidence high), unsure — спорные/неразобранные (списком владельцу),
// errs — ошибки запросов/чтения. Reason проставляется «llm:high|low».
func LLMClassify(cfg *tconfig.Config, items []Classification, opts LLMOptions) (decided, unsure []Classification, errs []string) {
	opts.withDefaults(cfg)
	if opts.Limit > 0 && len(items) > opts.Limit {
		items = items[:opts.Limit]
	}
	type result struct {
		idx int
		cls Classification
	}
	jobs := make(chan int)
	results := make(chan result)
	var wg sync.WaitGroup
	var mu sync.Mutex
	for w := 0; w < opts.Workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				it := items[idx]
				cls := it
				body, err := os.ReadFile(it.Path)
				if err != nil {
					mu.Lock()
					errs = append(errs, it.Project+"/"+it.File+": "+err.Error())
					mu.Unlock()
					continue
				}
				card := ParseTicket(it.Project, it.File, body)
				st, _ := os.Stat(it.Path)
				var mt time.Time
				if st != nil {
					mt = st.ModTime()
				}
				reply, err := llmQuery(opts, classifyPrompt(it, card.Title, string(body), mt, card.Done, card.Total))
				if err != nil {
					mu.Lock()
					errs = append(errs, it.Project+"/"+it.File+": "+err.Error())
					mu.Unlock()
					continue
				}
				r, err := parseLLMReply(reply)
				if err != nil {
					cls.Reason = "llm:parse-error"
					results <- result{idx, cls}
					continue
				}
				cls.To = r.Status
				if r.Confidence == "high" {
					cls.Reason = "llm:high"
				} else {
					cls.Reason = "llm:low"
				}
				results <- result{idx, cls}
			}
		}()
	}
	go func() {
		for i := range items {
			jobs <- i
		}
		close(jobs)
	}()
	go func() { wg.Wait(); close(results) }()

	collected := map[int]Classification{}
	for r := range results {
		collected[r.idx] = r.cls
	}
	for i := range items {
		cls, ok := collected[i]
		if !ok {
			continue // ошибка — уже в errs
		}
		if cls.Reason == "llm:high" {
			decided = append(decided, cls)
		} else {
			unsure = append(unsure, cls)
		}
	}
	return decided, unsure, errs
}
