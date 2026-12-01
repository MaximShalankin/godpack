// Package canon — канон-дайджест godpack (порция 1; с
// порции 2–3 живёт здесь, в маленьком internal-пакете):
// короткий блок «что даёт godpack этому проекту». Потребители —
// main (преамбула спавна, bootstrap инстанса, AGENTS.md-шаблон, скилл
// godpack-recipes) и SessionStart-хук Claude: единый источник без
// копипасты между main-пакетом и internal/harness.
//
// Канон не превращать в changelog: новые возможности да, детали — в
// скилл/docs; строка канона ≤1 на возможность.
package canon

import "strings"

// Version — дата среза канона (порция 2). Правится руками при
// каждом изменении Block: сессия видит в преамбуле/SessionStart, свежий
// ли у неё снимок. Формат YYYY-MM-DD.
const Version = "2026-11-24"

// Header — маркер начала канона. Стабилен: идемпотентность
// WithPreamble ищет его в промпте.
const Header = "=== godpack: окружение проекта ==="

// VersionLine — строка версии канона: «канон godpack, срез YYYY-MM-DD».
const VersionLine = "канон godpack, срез " + Version

// Block — канон (порция 1): единый источник, шаблон AGENTS.md
// и скилл godpack-recipes цитируют его, не копируют.
const Block = Header + `
` + VersionLine + `
Проект под godpack: реестр сессий, у этой сессии свой Telegram-топик.
- telegram_out/ — файл, положенный сюда, уйдёт в Telegram в конце хода (PNG/JPEG — фото, прочее — документ).
- inbox/ — входящие от других проектов; протокол — скилл interproj: статусы, квитанция отправителю, архив в inbox/archive/.
- vault/ — долговременная память проекта; формат заметок — vault/00_System/vault_schema.json.
- tickets/ — тикеты проекта (ticket-NNN.md).
- GODPACK.md — заметка о проекте для реестра; поддерживай актуальной.
CLI: godpack --help. Фиче-зависимые команды приходят отдельным блоком
только для включённых в проекте фич .
Прогон сценария выполняет одна сессия-владелец (godpack run status →
owner); артефакты running-прогона чужие сессии не разбирают.`

// WithPreamble преппендит канон к стартовому промпту спавна.
// Пустой промпт → без изменений: отправлять нечего, сессия ждёт ввода
// (как в sendToTmux-ветках спавна). Идемпотентен: промпт, уже несущий
// канон, возвращается как есть (страховка от двойной проводки).
func WithPreamble(prompt string) string {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" || strings.Contains(prompt, Header) {
		return prompt
	}
	return Block + "\n\n" + prompt
}
