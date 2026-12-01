package main

// cmd_pins.go — CLI локального API пинов:
//
//	godpack pins list [--json|--markdown] [--kind in|out] [--domain D]
//	godpack pins schema <pin>
//	godpack pins watch <pin> [--json] [--session S]
//	godpack pins call <pin> [--json BODY] [--v N]
//	godpack pins emit <pin> [--json BODY]
//	godpack pins ops <operation_id>
//
// CLI — тонкий HTTP-клиент: токен из ~/.godpack/api-token (0600), адрес —
// 127.0.0.1:<ui.port>. Никакой доменной логики здесь нет.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/pins"
)

func cmdPins(args []string) {
	if len(args) == 0 {
		pinsUsage()
		os.Exit(1)
	}
	switch args[0] {
	case "list", "ls":
		cmdPinsList(args[1:])
	case "schema":
		cmdPinsSchema(args[1:])
	case "watch":
		cmdPinsWatch(args[1:])
	case "call":
		cmdPinsCall(args[1:])
	case "emit":
		cmdPinsEmit(args[1:])
	case "ops":
		cmdPinsOps(args[1:])
	default:
		pinsUsage()
		os.Exit(1)
	}
}

func pinsUsage() {
	fmt.Fprintln(os.Stderr, `Usage: godpack pins <command> [flags]

  list [--json|--markdown] [--kind in|out] [--domain D]
       Каталог пинов (дескрипторы, схемы, провайдеры).
  schema <pin>                 Дескриптор одного пина.
  watch <pin> [--json] [--session S]
       SSE-поток событий (логический анализатор).
  call <pin> [--json BODY] [--v N]
       Вызвать выходной пин.
  emit <pin> [--json BODY]     Эмитить входной пин (внешний продюсер).
  ops <operation_id>           Статус долгой операции.

Токен читается из ~/.godpack/api-token (0600); адрес — ui.port listener'а.`)
}

func pinsBaseURL() (string, error) {
	cfg := currentConfig()
	if cfg == nil {
		return "", fmt.Errorf("конфиг не загружен")
	}
	if port := uiPort(cfg); port > 0 {
		return fmt.Sprintf("http://127.0.0.1:%d", port), nil
	}
	//: изолированный контур без discovery-файла — listener не
	// запущен; стучаться в дефолтный 8787 (чужой контур) нельзя.
	return "", fmt.Errorf("порт listener'а неизвестен (listener запущен? изоляция без ui-port discovery)")
}

func pinsToken() (string, error) {
	path := filepath.Join(paths.Home(), ".godpack", "api-token")
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("токен API не найден (%s): %v; listener запущен?", path, err)
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return "", fmt.Errorf("пустой токен API: %s", path)
	}
	return token, nil
}

func pinsRequest(method, path string, body []byte) ([]byte, int, error) {
	base, err := pinsBaseURL()
	if err != nil {
		return nil, 0, err
	}
	token, err := pinsToken()
	if err != nil {
		return nil, 0, err
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, base+path, reader)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("X-Godpack-Token", token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return raw, resp.StatusCode, err
}

func pinsCheck(status int, raw []byte) {
	if status >= 200 && status < 300 {
		return
	}
	fmt.Fprintf(os.Stderr, "Error: HTTP %d: %s\n", status, strings.TrimSpace(string(raw)))
	os.Exit(1)
}

func cmdPinsList(args []string) {
	fs := flag.NewFlagSet("pins list", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "JSON-вывод")
	asMarkdown := fs.Bool("markdown", false, "markdown-таблица")
	offline := fs.Bool("offline", false, "локальный каталог без listener'а (docs)")
	kind := fs.String("kind", "", "in|out")
	domain := fs.String("domain", "", "домен пина")
	_ = fs.Parse(args)

	var list []pins.Descriptor
	if *offline {
		bus := newPinsBus()
		list = bus.Registry().List()
		for i := range list {
			if list[i].Kind == pins.KindOut {
				if ids := bus.ProviderIDs(list[i].ID); len(ids) > 0 {
					list[i].Providers = ids
				}
			}
		}
		filtered := list[:0]
		for _, d := range list {
			if *kind != "" && string(d.Kind) != *kind {
				continue
			}
			if *domain != "" && pins.Domain(d.ID) != *domain {
				continue
			}
			filtered = append(filtered, d)
		}
		list = filtered
	} else {
		q := url.Values{}
		if *kind != "" {
			q.Set("kind", *kind)
		}
		if *domain != "" {
			q.Set("domain", *domain)
		}
		path := "/api/pins"
		if enc := q.Encode(); enc != "" {
			path += "?" + enc
		}
		raw, status, err := pinsRequest(http.MethodGet, path, nil)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			os.Exit(1)
		}
		pinsCheck(status, raw)
		if *asJSON {
			fmt.Println(string(raw))
			return
		}
		var resp struct {
			Pins []pins.Descriptor `json:"pins"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			os.Exit(1)
		}
		list = resp.Pins
	}
	if *asJSON {
		raw, _ := json.Marshal(map[string]any{"pins": list, "count": len(list)})
		fmt.Println(string(raw))
		return
	}
	if *asMarkdown {
		pinsMarkdown(list)
		return
	}
	pinsTable(list)
}

func pinsTable(list []pins.Descriptor) {
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "PIN\tKIND\tMODE\tDELIVERY\tSTABILITY\tPROVIDERS\tTITLE")
	for _, d := range list {
		providers := "-"
		if len(d.Providers) > 0 {
			providers = strings.Join(d.Providers, ",")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			d.ID, d.Kind, d.Mode, d.Delivery, d.Stability, providers, d.Title)
	}
	_ = tw.Flush()
}

func pinsMarkdown(list []pins.Descriptor) {
	fmt.Println("# godpack pins")
	fmt.Println()
	fmt.Println("Каталог генерируется командой")
	fmt.Println("`godpack pins list --markdown --offline`; не редактируйте вручную.")
	fmt.Println()
	fmt.Println("`in.*` — входы (события/состояние) для подписчиков;")
	fmt.Println("`out.*` — выходы (действия), которые можно вызвать.")
	fmt.Println()
	fmt.Println("| Pin | Kind | Mode | Delivery | Stability | Providers | Title |")
	fmt.Println("|---|---|---|---|---|---|---|")
	for _, d := range list {
		providers := "-"
		if len(d.Providers) > 0 {
			providers = strings.Join(d.Providers, ", ")
		}
		fmt.Printf("| `%s` | %s | %s | %s | %s | %s | %s |\n",
			d.ID, d.Kind, d.Mode, d.Delivery, d.Stability, providers,
			strings.ReplaceAll(d.Title, "|", "\\|"))
	}
}

func cmdPinsSchema(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Usage: godpack pins schema <pin>")
		os.Exit(1)
	}
	raw, status, err := pinsRequest(http.MethodGet, "/api/pins/"+url.PathEscape(args[0]), nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	pinsCheck(status, raw)
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, raw, "", "  "); err != nil {
		fmt.Println(string(raw))
		return
	}
	fmt.Println(pretty.String())
}

// parsePinsArgs — ручной разбор <pin> [--json BODY] [--v N]: flag.Parse
// останавливается на первом positional, поэтому --json ПОСЛЕ имени пина
// (задокументированный порядок) молча игнорировался и тело всегда было
// "{}" (papercut 2026-11-22: pins call падал со schema-ошибкой).
func parsePinsArgs(args []string) (pin, body string, version int, err error) {
	body = "{}"
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--json" && i+1 < len(args):
			i++
			body = args[i]
		case strings.HasPrefix(args[i], "--json="):
			body = strings.TrimPrefix(args[i], "--json=")
		case args[i] == "--v" && i+1 < len(args):
			i++
			version, err = strconv.Atoi(args[i])
			if err != nil {
				return "", "", 0, fmt.Errorf("--v: %w", err)
			}
		case strings.HasPrefix(args[i], "--v="):
			version, err = strconv.Atoi(strings.TrimPrefix(args[i], "--v="))
			if err != nil {
				return "", "", 0, fmt.Errorf("--v: %w", err)
			}
		case strings.HasPrefix(args[i], "--"):
			return "", "", 0, fmt.Errorf("unknown flag %s", args[i])
		case pin == "":
			pin = args[i]
		default:
			return "", "", 0, fmt.Errorf("unexpected arg %s", args[i])
		}
	}
	return pin, body, version, nil
}

func cmdPinsCall(args []string) {
	pin, bodyJSON, version, err := parsePinsArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	if pin == "" {
		fmt.Fprintln(os.Stderr, "Usage: godpack pins call <pin> [--json BODY] [--v N]")
		os.Exit(1)
	}
	if !json.Valid([]byte(bodyJSON)) {
		fmt.Fprintln(os.Stderr, "Error: --json не валидный JSON")
		os.Exit(1)
	}
	path := "/api/pins/call/" + url.PathEscape(pin)
	if version > 0 {
		path += "?v=" + strconv.Itoa(version)
	}
	raw, status, err := pinsRequest(http.MethodPost, path, []byte(bodyJSON))
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	pinsCheck(status, raw)
	fmt.Println(string(raw))
}

func cmdPinsEmit(args []string) {
	pin, bodyJSON, _, err := parsePinsArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	if pin == "" {
		fmt.Fprintln(os.Stderr, "Usage: godpack pins emit <pin> [--json BODY]")
		os.Exit(1)
	}
	if !json.Valid([]byte(bodyJSON)) {
		fmt.Fprintln(os.Stderr, "Error: --json не валидный JSON")
		os.Exit(1)
	}
	raw, status, err := pinsRequest(http.MethodPost, "/api/pins/emit/"+url.PathEscape(pin), []byte(bodyJSON))
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	pinsCheck(status, raw)
	fmt.Println(string(raw))
}

func cmdPinsWatch(args []string) {
	fs := flag.NewFlagSet("pins watch", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "печатать сырой JSON события")
	session := fs.String("session", "", "фильтр по сессии")
	_ = fs.Parse(args)
	pin := fs.Arg(0)
	if pin == "" {
		fmt.Fprintln(os.Stderr, "Usage: godpack pins watch <pin> [--json] [--session S]")
		os.Exit(1)
	}
	base, err := pinsBaseURL()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	token, err := pinsToken()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	streamURL := base + "/api/pins/stream?pin=" + url.QueryEscape(pin) + "&buffer=256"
	req, err := http.NewRequest(http.MethodGet, streamURL, nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	req.Header.Set("X-Godpack-Token", token)
	resp, err := (&http.Client{}).Do(req) // без таймаута: поток долгоживущий
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		pinsCheck(resp.StatusCode, raw)
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	event := ""
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case line == "":
			event = ""
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			pinsPrintSSE(event, strings.TrimPrefix(line, "data: "), *asJSON, *session)
		}
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func pinsPrintSSE(event, data string, asJSON bool, session string) {
	if asJSON {
		fmt.Println(data)
		return
	}
	switch event {
	case "ready":
		var ready struct {
			Pin string `json:"pin"`
		}
		_ = json.Unmarshal([]byte(data), &ready)
		fmt.Printf("# подключено к %s\n", ready.Pin)
		return
	case "gap":
		fmt.Printf("⚠ gap: %s\n", data)
		return
	}
	var ev pins.Event
	if err := json.Unmarshal([]byte(data), &ev); err != nil {
		fmt.Printf("%s  %s\n", event, data)
		return
	}
	if session != "" && ev.Session != session {
		return
	}
	payload, _ := json.Marshal(ev.Payload)
	summary := string(payload)
	if len(summary) > 160 {
		summary = summary[:160] + "…"
	}
	id := ev.Session
	if id == "" {
		id = "-"
	}
	fmt.Printf("%s  %-10s %-16s %s\n", ev.TS.Format("15:04:05"), event, id, summary)
}

func cmdPinsOps(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Usage: godpack pins ops <operation_id>")
		os.Exit(1)
	}
	raw, status, err := pinsRequest(http.MethodGet, "/api/pins/operations/"+url.PathEscape(args[0]), nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	pinsCheck(status, raw)
	fmt.Println(string(raw))
}
