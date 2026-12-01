package main

// cmd_recipes.go — CLI управления прогонами сценариев.
// Подкоманды висят на `godpack run …` (наследие `godpack run [-c]` —
// запуска claude в tmux — сохранено: диспетчеризация по первому аргументу).
//
// Каждый write-маркер: append в progress.jsonl + best-effort эмит
// in.run.event в локальный API пинов (fail-open, как хуки). Прогон не
// зависит от listener'а: без него файл всё равно пишется.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/MaximShalankin/godpack/internal/paths"
	"github.com/MaximShalankin/godpack/internal/recipes"
	"github.com/MaximShalankin/godpack/internal/tmuxx"
)

// isRunSubcommand — таблица подкоманд управления прогонами (cmdRun).
var runSubcommands = map[string]bool{
	"start": true, "stage": true, "artifact": true, "problem": true,
	"finish": true, "status": true, "list": true, "gate": true,
	"ask": true, "resume": true, "check-ledger": true, "validate": true,
	"install": true, //: установка global-рецептов
}

// cmdRunCtl — диспетчер `godpack run <sub>`.
func cmdRunCtl(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Usage: godpack run start|stage|artifact|problem|finish|status|list|install …")
		os.Exit(1)
	}
	sub, rest := args[0], args[1:]
	var err error
	switch sub {
	case "start":
		err = runCtlStart(rest)
	case "stage":
		err = runCtlStage(rest)
	case "artifact":
		err = runCtlArtifact(rest)
	case "problem":
		err = runCtlProblem(rest)
	case "finish":
		err = runCtlFinish(rest)
	case "gate":
		err = runCtlGate(rest)
	case "ask":
		err = runCtlAsk(rest)
	case "resume":
		err = runCtlResume(rest)
	case "check-ledger":
		err = runCtlCheckLedger(rest)
	case "validate":
		err = runCtlValidate(rest)
	case "install":
		err = runCtlInstall(rest)
	case "status":
		err = runCtlStatus(rest)
	case "list":
		err = runCtlList(rest)
	default:
		err = fmt.Errorf("неизвестная подкоманда %q", sub)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

// runCtlValidate — сухая валидация рецепта без спавна (chess_sim C2):
// smoke-тест интеграции рецепта (strict load + warn-only валидация)
// без поднятия сессии/прогона.: резолв project>global.
func runCtlValidate(args []string) error {
	f := parseRunFlags(args, "project")
	if len(f.positional) != 1 {
		return fmt.Errorf("usage: godpack run validate <recipe> [--project DIR]")
	}
	r, _, _, err := recipes.Resolve(cwdOr(f.values["project"]), f.positional[0])
	if err != nil {
		return err
	}
	r.Normalize()
	warns := r.Validate()
	for _, w := range warns {
		fmt.Fprintf(os.Stderr, "WARNING: %s\n", w)
	}
	fmt.Printf("✅ %s: валиден (стадий %d, warnings %d)\n", f.positional[0], len(r.Stages), len(warns))
	return nil
}

// --- разбор аргументов ---

type runFlags struct {
	positional []string
	values     map[string]string
	bools      map[string]bool
}

func parseRunFlags(args []string, flagsWithValues ...string) runFlags {
	f := runFlags{values: map[string]string{}, bools: map[string]bool{}}
	valued := map[string]bool{}
	for _, v := range flagsWithValues {
		valued[v] = true
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "--") {
			f.positional = append(f.positional, a)
			continue
		}
		name, val := a[2:], ""
		if eq := strings.IndexByte(name, '='); eq >= 0 {
			name, val = name[:eq], name[eq+1:]
		}
		if valued[name] && val == "" && i+1 < len(args) {
			i++
			val = args[i]
		}
		if valued[name] {
			f.values[name] = val
		} else {
			f.bools[name] = true
		}
	}
	return f
}

func cwdOr(project string) string {
	if project != "" {
		return project
	}
	wd, err := os.Getwd()
	if err != nil {
		return "."
	}
	return wd
}

// --- эмит пина (fail-open, паттерн emitHookPin) ---

func emitRunEventPin(m recipes.Meta, p recipes.Progress) {
	payload := map[string]any{
		"run": m.RunID, "recipe": m.Recipe, "project": m.Project, "kind": p.Type,
	}
	for k, v := range map[string]string{
		"stage": p.Stage, "event": p.Event, "note": p.Note, "path": p.Path,
		"text": p.Text, "severity": p.Severity, "status": p.Status,
	} {
		if v != "" {
			payload[k] = v
		}
	}
	emitRunPayloadPin(m, payload)
}

// emitRunPayloadPin — generic best-effort эмит in.run.event (fail-open).
func emitRunPayloadPin(m recipes.Meta, payload map[string]any) {
	// Топик прогона (run.notify=own) — во всех пинах: провода рендерят
	// {{payload.thread_id}} строго, ключ обязан быть (0 → адресация по
	// сессии).
	payload["thread_id"] = m.TopicID
	cfg, err := loadConfig()
	if err != nil || cfg == nil {
		return
	}
	token, err := os.ReadFile(filepath.Join(paths.Home(), ".godpack", "api-token"))
	if err != nil {
		return
	}
	body, err := json.Marshal(map[string]any{"session": m.SID, "source": "run-cli", "payload": payload})
	if err != nil {
		return
	}
	port := uiPort(cfg)
	if port == 0 {
		return //: изоляция без discovery — чужой 8787 не трогаем
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/api/pins/emit/in.run.event", port)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("X-Godpack-Token", strings.TrimSpace(string(token)))
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 300 * time.Millisecond}
	if resp, err := client.Do(req); err == nil {
		_ = resp.Body.Close()
	}
}

// --- подкоманды ---

// runCtlStart — CLI-старт прогона: тот же путь, что у веб-кнопки
// «Прогнать» — automationRecipe (спавн/reuse сессии, доставка протокола,
// регистрация, lifecycle-пин, карточка в топик). Прежняя версия писала
// только meta+status: прогон «шёл» без агента (зомби), пин умирал на
// пустом sid. --force закрывает идущий прогон failed (superseded) и
// стартует новый, а не создаёт параллельный.
func runCtlStart(args []string) error {
	f := parseRunFlags(args, "project", "sid", "backend")
	if len(f.positional) != 1 {
		return fmt.Errorf("usage: godpack run start <recipe> [--project DIR] [--sid S] [--backend B] [--force]")
	}
	name := f.positional[0]
	cfg, err := loadConfig()
	if err != nil || cfg == nil {
		return fmt.Errorf("конфиг недоступен: %v", err)
	}
	project := cwdOr(f.values["project"])

	//: резолв project>global с пометкой источника.
	r, src, _, rerr := recipes.Resolve(project, name)
	if rerr != nil {
		return rerr
	}
	if src == recipes.SourceGlobal {
		fmt.Printf("(используется global-рецепт ~/.godpack-recipes/%s)\n", name)
	}
	// min_core_version — проверка версии ядра при старте прогона.
	if r.MinCoreVersion != "" {
		if err := checkMinCoreVersion(r.MinCoreVersion); err != nil {
			return fmt.Errorf("рецепт %s: %v", name, err)
		}
	}
	r.Normalize()
	for _, w := range r.Validate() {
		fmt.Fprintf(os.Stderr, "WARNING: %s\n", w)
	}
	session := f.values["sid"]
	if session == "" {
		session = r.Run.Session
	}
	if session == "" {
		return fmt.Errorf("не задана сессия прогона: --sid S или run.session в рецепте")
	}
	if m, ok := recipes.LastRunning(r.Name); ok {
		if !f.bools["force"] {
			return fmt.Errorf("прогон %s уже идёт (started %s); --force чтобы закрыть его и начать новый", m.RunID, m.StartedAt.Local().Format("02.01 15:04"))
		}
		if _, err := recipes.SetStatus(r.Name, m.RunID, recipes.RunStatusFailed, time.Now()); err != nil {
			return fmt.Errorf("--force: не удалось закрыть идущий прогон %s: %v", m.RunID, err)
		}
		fmt.Printf("прогон %s закрыт (--force)\n", m.RunID)
	}
	if err := automationRecipe(cfg, Automation{
		Name:  "cli:" + r.Name,
		Scope: "personal",
		Action: AutomationAction{
			Type: "recipe", Recipe: name, Session: session,
			Workdir: project, Backend: f.values["backend"],
		},
	}); err != nil {
		return err
	}
	m, ok := recipes.LastRunning(r.Name)
	if !ok {
		return fmt.Errorf("прогон не зарегистрирован (закрыт по ходу? см. run list)")
	}
	//: инициатор фиксируется, роль передаётся воркеру.
	_ = recipes.SetStartedBy(r.Name, m.RunID, describeRunCaller(callerIdentity()))
	fmt.Printf("run %s started\n\n", m.RunID)
	fmt.Print(recipes.ProtocolPrompt(r, m.RunID))
	fmt.Printf("\n=== передача роли ===\nПрогон %s выполняет сессия %q (tmux %s).\n"+
		"Вызывающая сессия работу не ведёт: не разбирай артефакты прогона и не правь код по его находкам до finish —\n"+
		"мутации прогона принимаются только от сессии-владельца, отчёт придёт после завершения.\n",
		m.RunID, m.SID, sessionName(m.SID))
	return nil
}

// resolveRunRef — «@last» (последний живой прогон, опционально --recipe)
// или literal run-id (поиск по всем рецептам).
func resolveRunRef(f runFlags) (recipes.Meta, error) {
	if len(f.positional) < 1 {
		return recipes.Meta{}, fmt.Errorf("нужен run-id или @last")
	}
	ref := f.positional[0]
	if ref == "@last" {
		if m, ok := recipes.LastRunning(f.values["recipe"]); ok {
			return m, nil
		}
		return recipes.Meta{}, fmt.Errorf("живых прогонов нет")
	}
	runs, err := recipes.ListRuns("")
	if err != nil {
		return recipes.Meta{}, err
	}
	for _, m := range runs {
		if m.RunID == ref {
			return m, nil
		}
	}
	return recipes.Meta{}, fmt.Errorf("прогон %q не найден", ref)
}

// loadRecipeOf — рецепт прогона (для проверки имён стадий); файл мог
// пропасть — это предупреждение, не ошибка.
func loadRecipeOf(m recipes.Meta) (recipes.Recipe, bool) {
	r, err := recipes.Load(m.Project, m.Recipe)
	if err != nil {
		fmt.Fprintf(os.Stderr, "WARNING: рецепт недоступен (%s/recipes/%s.json): проверка имён стадий пропущена\n", m.Project, m.Recipe)
		return recipes.Recipe{}, false
	}
	r.Normalize()
	return r, true
}

// checkRunning — прогон идёт и мутировать его вправе только владелец
// (: две сессии в одном checkout не должны править прогон
// параллельно). force — ручное вмешательство.
func checkRunning(m recipes.Meta, force bool) error {
	if m.Status != recipes.RunStatusRunning {
		return fmt.Errorf("прогон %s уже %s", m.RunID, m.Status)
	}
	return ensureRunOwner(m, force)
}

// --- владелец прогона ---

// callerIdentity — кто вызывает CLI: godpack-сессия из окружения панели
// (GODPACK_SESSION, выставляется при спавне) и/или tmux-pane.
func callerIdentity() (sess, pane string) {
	return strings.TrimSpace(os.Getenv("GODPACK_SESSION")), strings.TrimSpace(os.Getenv("TMUX_PANE"))
}

// runWorkerPane — pane tmux-сессии воркера ("" — tmux недоступен/нет сессии).
func runWorkerPane(sid string) string {
	if sid == "" {
		return ""
	}
	out, err := exec.Command(tmuxx.Bin(), "display-message", "-p", "-t", sessionName(sid), "#{pane_id}").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// ownerDecision — чистая логика допуска мутаций (тестируется без tmux).
// allow/noIdentity: noIdentity=true — идентичности нет вовсе (ручной
// терминал/listener), мутация разрешена с предупреждением.
func ownerDecision(ownerSID, workerPane, callerSID, callerPane string) (allow, noIdentity bool) {
	switch {
	case callerSID != "" && callerSID == ownerSID:
		return true, false
	case callerPane != "" && workerPane != "" && callerPane == workerPane:
		return true, false
	case callerSID == "" && callerPane == "":
		return true, true
	}
	return false, false
}

func describeRunCaller(sess, pane string) string {
	switch {
	case sess != "" && pane != "":
		return fmt.Sprintf("session:%s/pane:%s", sess, pane)
	case sess != "":
		return "session:" + sess
	case pane != "":
		return "pane:" + pane
	}
	return "pid:" + strconv.Itoa(os.Getppid())
}

// ensureRunOwner — отказ чужой сессии. Прогон принадлежит
// сессии-воркеру (meta.sid): её окружение (GODPACK_SESSION) или её pane —
// владелец; listener/ручной терминал без идентичности — разрешено (это
// доверенный путь, в т.ч. кнопки TG); любая другая идентифицированная
// сессия — отказ (--force для ручного вмешательства).
func ensureRunOwner(m recipes.Meta, force bool) error {
	if force {
		return nil
	}
	callerSID, callerPane := callerIdentity()
	allow, _ := ownerDecision(m.SID, runWorkerPane(m.SID), callerSID, callerPane)
	if allow {
		return nil
	}
	owner := "session:" + m.SID
	if f := runWorkerPane(m.SID); f != "" {
		owner += "/pane:" + f
	}
	return fmt.Errorf("прогон %s выполняет сессия %q (%s, started_by %s): чужие сессии не правят прогон — отказ для %s; ручное вмешательство — --force",
		m.RunID, m.SID, owner, m.StartedBy, describeRunCaller(callerSID, callerPane))
}

func checkStageName(r recipes.Recipe, ok bool, stage string) error {
	if !ok || stage == "" {
		return nil
	}
	for _, st := range r.Stages {
		if st.Name == stage {
			return nil
		}
	}
	return fmt.Errorf("стадия %q отсутствует в рецепте %s", stage, r.Name)
}

func runCtlStage(args []string) error {
	f := parseRunFlags(args, "recipe", "note", "summary-file", "items-file")
	if len(f.positional) != 3 {
		return fmt.Errorf("usage: godpack run stage <run|@last> start|done|skip <name> [--note T] [--summary-file F] [--items-file F]")
	}
	event, name := f.positional[1], f.positional[2]
	m, err := resolveRunRef(f)
	if err != nil {
		return err
	}
	if err := checkRunning(m, f.bools["force"]); err != nil {
		return err
	}
	switch event {
	case "start", "done", "skip":
	default:
		return fmt.Errorf("событие стадии: start|done|skip, got %q", event)
	}
	r, ok := loadRecipeOf(m)
	if err := checkStageName(r, ok, name); err != nil {
		return err
	}
	if ok && event != "skip" {
		prog, _ := recipes.ReadProgress(m.Recipe, m.RunID)
		gates, _ := recipes.ReadGateResults(m.Recipe, m.RunID)
		if v := recipes.OrderViolation(r, name, prog, gates); v != "" {
			return fmt.Errorf("порядок стадий: %s", v)
		}
	}
	if event == "done" {
		if err := runStageGates(m, r, ok, name, f.values["summary-file"], f.values["items-file"]); err != nil {
			return err // гейты красные/ждут — стадия не закрывается
		}
	}
	p := recipes.Progress{Type: recipes.ProgressStage, Stage: name, Event: event, Note: f.values["note"]}
	if err := recipes.AppendProgress(m.Recipe, m.RunID, p, time.Now()); err != nil {
		return err
	}
	emitRunEventPin(m, p)
	fmt.Printf("stage %s %s\n", name, event)
	return nil
}

// runStageGates — гейты стадии на `stage done`. Каждый
// вызов исполняет детерминированные чеки заново; human-гейт пишет pending
// и ждёт решения (`godpack run gate` / кнопки TG). Красный гейт — ошибка
// (стадия не закрывается, агент чинит и повторяет); попытки сверх кэпа
// закрывают прогон failed.
func runStageGates(m recipes.Meta, r recipes.Recipe, ok bool, stage, summaryFile, itemsFile string) error {
	if !ok {
		return nil // рецепт недоступен — гейты не знаем, warn уже напечатан
	}
	maxAttempts := r.Caps.MaxAttempts
	results, _ := recipes.ReadGateResults(m.Recipe, m.RunID)
	for _, g := range r.StageGates(stage) {
		ep := recipes.GateEpisodes(results)[g.ID]
		if g.Human {
			hs := recipes.HumanGate(results, g.ID)
			switch {
			case !hs.HasPending:
				rel := summaryFile
				if rel == "" {
					rel = g.SummaryFile // С2: дайджест уходит в чат с кнопками
				}
				gr := recipes.GateResult{
					Gate: g.ID, Stage: stage, Status: recipes.GatePending, By: "cli",
					Summary: recipes.ReadGateSummary(m.Project, rel),
					Items:   recipes.ReadGateItems(m.Project, itemsFile),
				}
				if err := recipes.AppendGateResult(m.Recipe, m.RunID, gr, time.Now()); err != nil {
					return err
				}
				//: гейт уходит владельцу — прогон паркуется.
				m = parkRunForGate(m, g.ID, stage, time.Now())
				if len(gr.Items) > 0 {
					// itemized: кнопки строит эмиттер; отдельный kind,
					// чтобы бинарный провод run-gate-ask не дублировал
					emitGatePayloadPin(m, "gate-items", gr)
					msgID, sendErr := askHumanGateKeyboard(m, gr)
					if sendErr != nil {
						// Раньше pending ставился независимо
						// от факта доставки — агент считал, что владелец
						// видит пункты, а сообщение не дошло.
						return fmt.Errorf("гейт %s: кнопки и дайджест НЕ подтверждены (%v) — сообщение могло не дойти до чата; не считай, что владелец видит пункты — повтори stage done, чтобы отправить заново", g.ID, sendErr)
					}
					if msgID > 0 {
						return fmt.Errorf("гейт %s: запрошены решения по %d пунктам (кнопки + дайджест в чате, message_id=%d) — дождись ответов и повтори stage done", g.ID, len(gr.Items), msgID)
					}
					return fmt.Errorf("гейт %s: запрошены решения по %d пунктам (кнопки + дайджест в чате) — дождись ответов и повтори stage done", g.ID, len(gr.Items))
				}
				emitGatePin(m, gr)
				return fmt.Errorf("гейт %s: запрошено решение владельца — дождись ответа и повтори stage done", g.ID)
			case hs.PlainRes == recipes.GatePass:
				m = unparkRun(m, "gate pass", time.Now())
				fmt.Printf("gate %s: pass (решение: %s)\n", g.ID, hs.PlainBy)
				continue
			case len(hs.Items) > 0 && len(hs.Verdicts) >= len(hs.Items):
				verdicts := make([]string, 0, len(hs.Items))
				for n := range hs.Items {
					v := hs.Verdicts[strconv.Itoa(n+1)]
					mark := "❌"
					if v == recipes.GatePass {
						mark = "✅"
					}
					verdicts = append(verdicts, fmt.Sprintf("%s %d", mark, n+1))
				}
				fin := recipes.GateResult{Gate: g.ID, Stage: stage, Status: recipes.GatePass, By: "owner",
					Detail: "вердикты: " + strings.Join(verdicts, " ")}
				if err := recipes.AppendGateResult(m.Recipe, m.RunID, fin, time.Now()); err != nil {
					return err
				}
				m = unparkRun(m, "gate items resolved", time.Now())
				emitGatePin(m, fin)
				fmt.Printf("gate %s: все пункты решены — %s\n", g.ID, fin.Detail)
				continue
			case len(hs.Items) > 0:
				return fmt.Errorf("гейт %s: решены %d/%d пунктов — дождись остальные кнопки и повтори stage done", g.ID, len(hs.Verdicts), len(hs.Items))
			case hs.PlainRes == recipes.GateFail:
				// отклонено — перезапрашиваем решение (агент доработал)
				gr := recipes.GateResult{Gate: g.ID, Stage: stage, Status: recipes.GatePending, By: "cli",
					Summary: recipes.ReadGateSummary(m.Project, firstNonEmpty2(summaryFile, g.SummaryFile))}
				if err := recipes.AppendGateResult(m.Recipe, m.RunID, gr, time.Now()); err != nil {
					return err
				}
				// отклонено — снова ждём владельца/доработку: парковка
				// продлевается свежим сроком.
				m = parkRunForGate(m, g.ID, stage, time.Now())
				emitGatePin(m, gr)
				return fmt.Errorf("гейт %s: владелец отклонил — доработай и повтори stage done (кнопки отправлены заново)", g.ID)
			default:
				// legacy-прогон без парковки: догоняем состояние.
				if meta, err := recipes.LoadMeta(m.Recipe, m.RunID); err == nil && !recipes.IsParked(meta, time.Now()) {
					m = parkRunForGate(m, g.ID, stage, time.Now())
				}
				return fmt.Errorf("гейт %s: жду решения владельца (кнопки отправлены) — повтори stage done после ответа", g.ID)
			}
		}
		gr := recipes.CheckGateCommand(context.Background(), g.Check, m.Project)
		gr.Gate, gr.Stage = g.ID, stage
		gr.Attempt = 1
		if ep != nil {
			gr.Attempt = ep.Attempt + 1
		}
		if err := recipes.AppendGateResult(m.Recipe, m.RunID, gr, time.Now()); err != nil {
			return err
		}
		emitGatePin(m, gr)
		if gr.Status == recipes.GatePass {
			fmt.Printf("gate %s: pass\n", g.ID)
			results = append(results, gr)
			continue
		}
		if gr.Attempt >= maxAttempts {
			return failRun(m, fmt.Sprintf("гейт %s: %d/%d попыток — прогон провален (%s)", g.ID, gr.Attempt, maxAttempts, gr.Detail))
		}
		return fmt.Errorf("гейт %s красный (попытка %d/%d): %s — исправь и повтори `stage done %s`",
			g.ID, gr.Attempt, maxAttempts, gr.Detail, stage)
	}
	return nil
}

// failRun закрывает прогон failed (карточку шлёт провод run-failed-card
// по пину; CLI живёт и без listener'а).
func failRun(m recipes.Meta, reason string) error {
	if _, err := recipes.SetStatus(m.Recipe, m.RunID, recipes.RunStatusFailed, time.Now()); err != nil {
		return err
	}
	emitRunEventPin(m, recipes.Progress{Type: recipes.ProgressStatus, Status: recipes.RunStatusFailed, Text: reason})
	return fmt.Errorf("%s", reason)
}

// emitGatePin — результат гейта в шину (провод run-gate-ask делает кнопки,
// run-failed-card — карточку провала).
func emitGatePin(m recipes.Meta, gr recipes.GateResult) {
	emitGatePayloadPin(m, "gate", gr)
}

// emitGatePayloadPin — то же с явным kind (itemized-пендинги идут как
// gate-items: их кнопки строит эмиттер, бинарный провод молчит).
func emitGatePayloadPin(m recipes.Meta, kind string, gr recipes.GateResult) {
	payload := map[string]any{
		"run": m.RunID, "recipe": m.Recipe, "project": m.Project,
		"kind": kind, "gate": gr.Gate, "status": gr.Status,
		"attempt": gr.Attempt,
	}
	if gr.Stage != "" {
		payload["stage"] = gr.Stage
	}
	if gr.Detail != "" {
		payload["detail"] = gr.Detail
	}
	payload["summary"] = gr.Summary // всегда: шаблон провода ссылается на ключ
	//: парковка — всегда ключи (шаблон run-gate-ask ссылается),
	// пустая строка означает «не припаркован».
	payload["parked_note"] = ""
	payload["parked_until"] = ""
	if meta, err := recipes.LoadMeta(m.Recipe, m.RunID); err == nil && meta.ParkedUntil != nil {
		payload["parked_until"] = meta.ParkedUntil.Format(time.RFC3339)
		payload["parked_note"] = parkedNote(meta)
	}
	emitRunPayloadPin(m, payload)
}

// askHumanGateKeyboard — itemized human-гейт (С3): кнопки
// переменного числа пунктам провод-шаблоном не собрать, поэтому эмиттер
// строит их сам и зовёт out.notify.keyboard напрямую (call-pin, fail-open).
// Сообщение = нумерованные пункты + дайджест, кнопки: по строке на пункт
// (✅ N / ❌ N) + финальная строка «все».
func askHumanGateKeyboard(m recipes.Meta, gr recipes.GateResult) (int64, error) {
	pairs := make([][2]string, 0, len(gr.Items)) // [исходный номер, текст]
	for n, item := range gr.Items {
		pairs = append(pairs, [2]string{strconv.Itoa(n + 1), item})
	}
	return askGateKeyboardItems(m, gr, pairs, "")
}

// askGateKeyboardItems — клавиатура по пунктам с ИСХОДНЫМИ номерами
// (run ask повторно шлёт только нерешённые — нумерация не меняется),
// header — доп-строка над списком.
func askGateKeyboardItems(m recipes.Meta, gr recipes.GateResult, pairs [][2]string, header string) (int64, error) {
	cfg, err := loadConfig()
	if err != nil || cfg == nil {
		err = fmt.Errorf("config недоступен")
		recordGateDelivery(m, gr, 0, 0, 0, err)
		return 0, err
	}
	token, err := os.ReadFile(filepath.Join(paths.Home(), ".godpack", "api-token"))
	if err != nil {
		recordGateDelivery(m, gr, cfg.GroupID, m.TopicID, 0, err)
		return 0, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "🚧 Гейт %s сценария %s (стадия %s), прогон %s — решения по пунктам:\n", gr.Gate, m.Recipe, gr.Stage, m.RunID)
	if header != "" {
		b.WriteString(header + "\n")
	}
	// Дайджест — фон в начале; пункты — в самом конце, впритык к кнопкам
	// (фидбек владельца 2026-11-17: информации в моменте решения не
	// хватало). Сплит SendMessageWithKeyboard везёт клавиатуру последней
	// частью — пункты гарантированно соседствуют с кнопками.
	sum := gr.Summary
	if r := []rune(sum); len(r) > recipes.SummaryLimit {
		sum = string(r[:recipes.SummaryLimit]) + "…"
	}
	b.WriteString("\n" + sum + "\n")
	if note := parkedNote(m); note != "" {
		b.WriteString(note + "\n")
	}
	b.WriteString("\nПункты решения:")
	for _, p := range pairs {
		fmt.Fprintf(&b, "\n%s. %s", p[0], p[1])
	}
	b.WriteString("\n")

	buttons := gateItemButtons(m.RunID, gr.Gate, pairs)

	msgID, sendErr := callKeyboardPin(cfg, string(token), map[string]any{
		"session": m.SID, "thread_id": m.TopicID, "text": b.String(), "buttons": buttons,
		"pin": true, // гейт виден в шапке топика, даже если его вытеснили
	})
	recordGateDelivery(m, gr, cfg.GroupID, m.TopicID, msgID, sendErr)
	if sendErr != nil {
		return 0, sendErr
	}
	return msgID, nil
}

// callKeyboardPin — вызов out.notify.keyboard через локальный web UI и
// разбор подтверждения: раньше ошибки молча
// глотались (fail-open), а 1s-таймаут срезал отправку, которая ждала
// telegram-retry_after. Возвращает message_id telegram-провайдера;
// любой не-confirmed исход — ошибка.
func callKeyboardPin(cfg *Config, token string, payload map[string]any) (int64, error) {
	body, err := json.Marshal(map[string]any{"payload": payload})
	if err != nil {
		return 0, err
	}
	port := uiPort(cfg)
	if port == 0 {
		return 0, fmt.Errorf("порт listener'а неизвестен (изоляция без ui-port discovery)")
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/api/pins/call/out.notify.keyboard", port)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("X-Godpack-Token", strings.TrimSpace(token))
	req.Header.Set("Content-Type", "application/json")
	// 60s: внутри провайдер может ждать retry_after Telegram (бюджет 45s).
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("keyboard: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var res struct {
		OK      bool   `json:"ok"`
		Error   string `json:"error"`
		Results []struct {
			Provider string         `json:"provider"`
			OK       bool           `json:"ok"`
			Error    string         `json:"error"`
			Detail   map[string]any `json:"detail"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return 0, fmt.Errorf("keyboard: битый ответ: %v", err)
	}
	for _, r := range res.Results {
		if r.Provider != "telegram" {
			continue
		}
		if !r.OK {
			return 0, fmt.Errorf("keyboard: telegram: %s", r.Error)
		}
		var msgID int64
		if v, ok := r.Detail["message_id"].(float64); ok && v > 0 {
			msgID = int64(v)
		}
		if msgID == 0 {
			return 0, fmt.Errorf("keyboard: telegram не вернул message_id — доставка не подтверждена")
		}
		return msgID, nil
	}
	if res.Error != "" {
		return 0, fmt.Errorf("keyboard: %s", res.Error)
	}
	return 0, fmt.Errorf("keyboard: telegram-провайдер не ответил — доставка не подтверждена")
}

// recordGateDelivery — sidecar gate-delivery.jsonl: факт
// доставки гейт-сообщения рядом с gate-results, fail-open.
func recordGateDelivery(m recipes.Meta, gr recipes.GateResult, chatID, threadID, messageID int64, sendErr error) {
	d := recipes.GateDelivery{
		Gate: gr.Gate, Stage: gr.Stage, Run: m.RunID,
		ChatID: chatID, ThreadID: threadID, MessageID: messageID, OK: sendErr == nil,
	}
	if sendErr != nil {
		d.Error = sendErr.Error()
	}
	_ = recipes.AppendGateDelivery(m.Recipe, m.RunID, d, time.Now())
}

// gateItemButtons — itemized-клавиатура: строка на пункт (✅ N/❌ N,
// исходные номера) + финальная «все». Общая для отправки и перевеса.
// Если часть пунктов промаркирована «⛔» (рекомендация отклонить,
// bookworm promote), кнопка «✅ все» предупреждает об их числе
// (learn_to_ignore 2026-11-23: «все» повысило и отклоняемых).
func gateItemButtons(runID, gateID string, pairs [][2]string) []any {
	buttons := make([]any, 0, len(pairs)+1)
	rejectRecs := 0
	for _, p := range pairs {
		i, label := p[0], p[1]
		if strings.HasPrefix(label, "⛔") {
			rejectRecs++
		}
		short := []rune(label)
		cut := 12
		if len(short) < cut {
			cut = len(short)
		}
		buttons = append(buttons, []any{
			map[string]any{"text": "✅ " + i + " " + string(short[:cut]), "data": fmt.Sprintf("gate:%s:%s:%s:pass", runID, gateID, i)},
			map[string]any{"text": "❌ " + i, "data": fmt.Sprintf("gate:%s:%s:%s:fail", runID, gateID, i)},
		})
	}
	allPass := "✅ все"
	if rejectRecs > 0 {
		allPass = fmt.Sprintf("✅ все (вкл. ⛔%d)", rejectRecs)
	}
	buttons = append(buttons, []any{
		map[string]any{"text": allPass, "data": fmt.Sprintf("gate:%s:%s:all:pass", runID, gateID)},
		map[string]any{"text": "❌ все", "data": fmt.Sprintf("gate:%s:%s:all:fail", runID, gateID)},
	})
	//: отложить решение, не теряя прогон.
	buttons = append(buttons, snoozeButtons(runID))
	return buttons
}

// runCtlGate — решение человеческого гейта: `godpack run gate <run|@last>
// <gate-id> pass|fail` (TG-кнопка вызывает то же самое из listener'а).
func runCtlGate(args []string) error {
	f := parseRunFlags(args, "recipe", "by", "note", "item")
	if len(f.positional) != 3 {
		return fmt.Errorf("usage: godpack run gate <run|@last> <gate-id> pass|fail [--item N|all] [--note T] [--by who]")
	}
	gateID, verdict := f.positional[1], f.positional[2]
	if verdict != recipes.GatePass && verdict != recipes.GateFail {
		return fmt.Errorf("вердикт: pass|fail, got %q", verdict)
	}
	by := f.values["by"]
	if by == "" {
		by = "manual"
	}
	m, err := resolveRunRef(f)
	if err != nil {
		return err
	}
	if err := ensureRunOwner(m, f.bools["force"]); err != nil {
		return err
	}
	results, err := recipes.ReadGateResults(m.Recipe, m.RunID)
	if err != nil {
		return err
	}
	ep := recipes.GateEpisodes(results)[gateID]
	if ep == nil || ep.Last == nil || ep.Last.Status != recipes.GatePending {
		return fmt.Errorf("гейт %s не ждёт решения (нет pending)", gateID)
	}
	item := f.values["item"]
	if item != "" && ep.Last != nil && len(ep.Last.Items) > 0 {
		if item != "all" {
			n, err := strconv.Atoi(item)
			if err != nil || n < 1 || n > len(ep.Last.Items) {
				return fmt.Errorf("item: 1..%d или all", len(ep.Last.Items))
			}
		}
	} else if item == "all" {
		item = "" // пунктов нет — «все» = весь гейт
	}
	gr := recipes.GateResult{Gate: gateID, Stage: ep.Last.Stage, Status: verdict, By: by, Detail: f.values["note"], Item: item}
	if err := recipes.AppendGateResult(m.Recipe, m.RunID, gr, time.Now()); err != nil {
		return err
	}
	if fresh, ferr := recipes.ReadGateResults(m.Recipe, m.RunID); ferr == nil && humanGateResolved(fresh, gateID) {
		m = unparkRun(m, "gate "+verdict+" ("+by+")", time.Now())
	}
	emitGatePin(m, gr)
	if item != "" {
		done := recipes.ItemVerdicts(mustGateResults(m), gateID)
		fmt.Printf("gate %s item %s %s (%s); решено %d пунктов\n", gateID, item, verdict, by, len(done))
	} else {
		fmt.Printf("gate %s %s (%s)\n", gateID, verdict, by)
	}
	return nil
}

// firstNonEmpty2 — первый непустой аргумент.
func firstNonEmpty2(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// mustGateResults — свежие результаты гейтов прогона (для счётчика пунктов).
func mustGateResults(m recipes.Meta) []recipes.GateResult {
	res, _ := recipes.ReadGateResults(m.Recipe, m.RunID)
	return res
}

func runCtlArtifact(args []string) error {
	f := parseRunFlags(args, "recipe", "path", "stage")
	if len(f.positional) != 1 || f.values["path"] == "" {
		return fmt.Errorf("usage: godpack run artifact <run|@last> --path P [--stage S]")
	}
	m, err := resolveRunRef(f)
	if err != nil {
		return err
	}
	if err := checkRunning(m, f.bools["force"]); err != nil {
		return err
	}
	r, ok := loadRecipeOf(m)
	if err := checkStageName(r, ok, f.values["stage"]); err != nil {
		return err
	}
	p := recipes.Progress{Type: recipes.ProgressArtifact, Path: f.values["path"], Stage: f.values["stage"]}
	if err := recipes.AppendProgress(m.Recipe, m.RunID, p, time.Now()); err != nil {
		return err
	}
	emitRunEventPin(m, p)
	fmt.Printf("artifact %s\n", p.Path)
	return nil
}

func runCtlProblem(args []string) error {
	f := parseRunFlags(args, "recipe", "text", "severity", "stage")
	if len(f.positional) != 1 || f.values["text"] == "" {
		return fmt.Errorf("usage: godpack run problem <run|@last> --text T [--severity info|warn|error] [--stage S]")
	}
	severity := f.values["severity"]
	if severity == "" {
		severity = "warn"
	}
	switch severity {
	case "info", "warn", "error":
	default:
		return fmt.Errorf("severity: info|warn|error, got %q", severity)
	}
	m, err := resolveRunRef(f)
	if err != nil {
		return err
	}
	if err := checkRunning(m, f.bools["force"]); err != nil {
		return err
	}
	r, ok := loadRecipeOf(m)
	if err := checkStageName(r, ok, f.values["stage"]); err != nil {
		return err
	}
	p := recipes.Progress{Type: recipes.ProgressProblem, Text: f.values["text"], Severity: severity, Stage: f.values["stage"]}
	if err := recipes.AppendProgress(m.Recipe, m.RunID, p, time.Now()); err != nil {
		return err
	}
	emitRunEventPin(m, p)
	fmt.Printf("problem [%s] %s\n", severity, p.Text)
	return nil
}

func runCtlFinish(args []string) error {
	f := parseRunFlags(args, "recipe", "status")
	if len(f.positional) != 1 {
		return fmt.Errorf("usage: godpack run finish <run|@last> [--status done|failed]")
	}
	status := f.values["status"]
	if status == "" {
		status = recipes.RunStatusDone
	}
	m, err := resolveRunRef(f)
	if err != nil {
		return err
	}
	if err := ensureRunOwner(m, f.bools["force"]); err != nil {
		return err
	}
	m2, err := recipes.SetStatus(m.Recipe, m.RunID, status, time.Now())
	if err != nil {
		return err
	}
	emitRunEventPin(m2, recipes.Progress{Type: recipes.ProgressStatus, Status: status})
	fmt.Printf("run %s %s\n", m2.RunID, status)
	return nil
}

// runSummary — сводка прогона для status/list.
type runSummary struct {
	Meta      recipes.Meta
	Stage     map[string]string // name → pending|active|done|skipped
	Artifacts int
	Problems  int
	Errors    int
}

func summarize(m recipes.Meta) runSummary {
	s := runSummary{Meta: m, Stage: map[string]string{}}
	prog, _ := recipes.ReadProgress(m.Recipe, m.RunID)
	for _, p := range prog {
		switch p.Type {
		case recipes.ProgressStage:
			switch p.Event {
			case "start":
				if s.Stage[p.Stage] == "" {
					s.Stage[p.Stage] = "active"
				}
			case "done":
				s.Stage[p.Stage] = "done"
			case "skip":
				s.Stage[p.Stage] = "skipped"
			}
		case recipes.ProgressArtifact:
			s.Artifacts++
		case recipes.ProgressProblem:
			s.Problems++
			if p.Severity == "error" {
				s.Errors++
			}
		}
	}
	return s
}

func runCtlStatus(args []string) error {
	f := parseRunFlags(args, "recipe")
	if len(f.positional) == 0 {
		return runCtlList(args)
	}
	m, err := resolveRunRef(f)
	if err != nil {
		return err
	}
	s := summarize(m)
	fmt.Printf("run %s  [%s]  рецепт %s\n", m.RunID, m.Status, m.Recipe)
	fmt.Printf("project %s  started %s", m.Project, m.StartedAt.Local().Format("02.01.2006 15:04:05"))
	if m.FinishedAt != nil {
		fmt.Printf("  finished %s", m.FinishedAt.Local().Format("15:04:05"))
	}
	fmt.Println()
	//: владелец прогона — сессия-воркер; чужие мутации запрещены.
	owner := m.SID
	if owner == "" {
		owner = "-"
	}
	if pane := runWorkerPane(m.SID); pane != "" {
		owner += " (" + pane + ")"
	}
	startedBy := m.StartedBy
	if startedBy == "" {
		startedBy = "-"
	}
	fmt.Printf("owner %s  started_by %s\n", owner, startedBy)
	prog, _ := recipes.ReadProgress(m.Recipe, m.RunID)
	stageOrder := []string{}
	r, ok := loadRecipeOf(m)
	if ok {
		for _, st := range r.Stages {
			stageOrder = append(stageOrder, st.Name)
		}
	}
	seen := map[string]bool{}
	for _, name := range stageOrder {
		seen[name] = true
		st := s.Stage[name]
		if st == "" {
			st = "pending"
		}
		fmt.Printf("  %-12s %s\n", name, st)
	}
	for name := range s.Stage { // стадии вне рецепта (переименовали?)
		if !seen[name] {
			fmt.Printf("  %-12s %s (?)\n", name, s.Stage[name])
		}
	}
	fmt.Printf("артефактов %d, проблем %d (error: %d), записей %d\n",
		s.Artifacts, s.Problems, s.Errors, len(prog))
	return nil
}

func runCtlList(args []string) error {
	f := parseRunFlags(args, "recipe", "project")
	//: `run list` теперь показывает ДОСТУПНЫЕ рецепты с
	// пометкой источника (project/global). Прогон-листинг — `run list
	// --runs` (legacy-поведение) или `run status`.
	if f.bools["runs"] {
		return runCtlListRuns(f)
	}
	project := cwdOr(f.values["project"])
	entries := recipes.ListAll(project)
	if f.values["recipe"] != "" {
		want := f.values["recipe"]
		filtered := entries[:0]
		for _, e := range entries {
			if e.Name == want {
				filtered = append(filtered, e)
			}
		}
		entries = filtered
	}
	if len(entries) == 0 {
		fmt.Println("рецептов нет")
		return nil
	}
	if f.bools["json"] {
		out, _ := json.MarshalIndent(entries, "", "  ")
		fmt.Println(string(out))
		return nil
	}
	for _, e := range entries {
		fmt.Printf("%-24s %-7s %s\n", e.Name, e.Source, e.Path)
	}
	return nil
}

// runCtlListRuns — legacy `run list` (список прогонов);
// переименован в `run list --runs`, чтобы освободить `run list` под
// список рецептов с source-пометкой.
func runCtlListRuns(f runFlags) error {
	runs, err := recipes.ListRuns(f.values["recipe"])
	if err != nil {
		return err
	}
	if len(runs) == 0 {
		fmt.Println("прогонов нет")
		return nil
	}
	if f.bools["json"] {
		out, _ := json.MarshalIndent(runs, "", "  ")
		fmt.Println(string(out))
		return nil
	}
	for _, m := range runs {
		s := summarize(m)
		done := 0
		for _, st := range s.Stage {
			if st == "done" || st == "skipped" {
				done++
			}
		}
		fmt.Printf("%s  %-9s %-10s стадии %d✓  проблем %d  %s\n",
			m.RunID, m.Status, m.Recipe, done, s.Problems,
			m.StartedAt.Local().Format("02.01 15:04"))
	}
	return nil
}

// runCtlAsk — повторная отправка кнопок pending human-гейта (кнопки
// утонули в истории или снялись ошибочно): itemized — только нерешённые
// пункты с исходными номерами; бинарный — ✅/❌ заново.
func runCtlAsk(args []string) error {
	f := parseRunFlags(args, "recipe")
	if len(f.positional) != 2 {
		return fmt.Errorf("usage: godpack run ask <run|@last> <gate-id>")
	}
	gateID := f.positional[1]
	m, err := resolveRunRef(f)
	if err != nil {
		return err
	}
	if err := ensureRunOwner(m, f.bools["force"]); err != nil {
		return err
	}
	results, err := recipes.ReadGateResults(m.Recipe, m.RunID)
	if err != nil {
		return err
	}
	hs := recipes.HumanGate(results, gateID)
	if !hs.HasPending || hs.PlainRes != "" {
		return fmt.Errorf("гейт %s не ждёт решения", gateID)
	}
	var gr recipes.GateResult
	for i := range results {
		if results[i].Gate == gateID && results[i].Status == recipes.GatePending {
			gr = results[i]
		}
	}
	if len(hs.Items) > 0 {
		pairs := make([][2]string, 0, len(hs.Items))
		for n, item := range hs.Items {
			if _, done := hs.Verdicts[strconv.Itoa(n+1)]; done {
				continue
			}
			pairs = append(pairs, [2]string{strconv.Itoa(n + 1), item})
		}
		if len(pairs) == 0 {
			return fmt.Errorf("все пункты уже решены — повтори stage done")
		}
		msgID, sendErr := askGateKeyboardItems(m, gr, pairs,
			fmt.Sprintf("повторный запрос: осталось %d из %d", len(pairs), len(hs.Items)))
		if sendErr != nil {
			return fmt.Errorf("кнопки НЕ подтверждены (%v) — повтори позже", sendErr)
		}
		fmt.Printf("кнопки отправлены (message_id=%d): осталось %d/%d пунктов\n", msgID, len(pairs), len(hs.Items))
		return nil
	}
	// бинарный re-ask
	if err := askBinaryGate(m, gr); err != nil {
		return err
	}
	fmt.Println("кнопки ✅/❌ отправлены повторно")
	return nil
}

// askBinaryGate — бинарная клавиатура напрямую (провод уже отработал
// первый раз; повтор — редкий путь).
func askBinaryGate(m recipes.Meta, gr recipes.GateResult) error {
	cfg, err := loadConfig()
	if err != nil || cfg == nil {
		return fmt.Errorf("config недоступен")
	}
	token, err := os.ReadFile(filepath.Join(paths.Home(), ".godpack", "api-token"))
	if err != nil {
		return err
	}
	msgID, err := callKeyboardPin(cfg, string(token), map[string]any{
		"session": m.SID, "thread_id": m.TopicID,
		"text": fmt.Sprintf("🚧 Гейт %s сценария %s (стадия %s), прогон %s — нужно твоё решение (повторно).\n\n%s\n%s",
			gr.Gate, m.Recipe, gr.Stage, m.RunID, gr.Summary, parkedNote(m)),
		"buttons": append(gateBinaryButtons(m.RunID, gr.Gate), snoozeButtons(m.RunID)),
		"pin":     true,
	})
	if err != nil {
		return err
	}
	_ = msgID
	return nil
}

// gateBinaryButtons — бинарная клавиатура ✅/❌ (повторный запрос).
func gateBinaryButtons(runID, gateID string) []any {
	return []any{[]any{
		map[string]any{"text": "✅ Принять", "data": fmt.Sprintf("gate:%s:%s:pass", runID, gateID)},
		map[string]any{"text": "❌ Отклонить", "data": fmt.Sprintf("gate:%s:%s:fail", runID, gateID)},
	}}
}

// runCtlCheckLedger — гейт ledger'а находок: валидация
// JSONL (формат, hash=sha256(where+title), enum'ы, дубли). Выход 0 —
// зелёный; иначе ошибки в stderr и код 1. Дефолтный путь — ./bookworm/
// ledger.jsonl (каталог прогона агента).
func runCtlCheckLedger(args []string) error {
	f := parseRunFlags(args, "path")
	path := f.values["path"]
	if path == "" {
		path = filepath.Join("bookworm", "ledger.jsonl")
	}
	errs := recipes.CheckLedgerFile(path)
	if len(errs) == 0 {
		fmt.Printf("ledger %s: ok\n", path)
		return nil
	}
	for _, e := range errs {
		fmt.Fprintf(os.Stderr, "ledger %s: %s\n", path, e)
	}
	return fmt.Errorf("ledger %s: %d ошибок", path, len(errs))
}
