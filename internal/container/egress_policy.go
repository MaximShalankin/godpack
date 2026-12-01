package container

// egress_policy.go — генерация и применение squid-политики egress-уровней
//. Конфиг больше не зашит в образ: /etc/squid/squid.conf
// в образе — однострочный include, а полный конфиг генерируется из
// политики (уровни сессий + allowlist'ы) и монтируется ro каталогом
// (EgressSpec.ConfDir → /etc/squid/godpack).
//
// Применение — без пересоздания прокси и без обрыва живых CONNECT
// (P0-пробы 2026-11-23): render → временный файл → `squid -k parse`
// в контейнере → атомарная подмена rename'ом на хосте →
// `squid -k reconfigure`; при ошибке parse старый конфиг не тронут,
// при ошибке reconfigure откатываемся на last-good.
//
// Уровни (строки — канон internal/config, container от config не
// зависит): none (только gateway) | locked (gateway + allowlist) |
// open (полный интернет через прокси).

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Уровни egress. Значения совпадают с config.EgressLevel*;
// дублируются, чтобы пакет container не зависел от config.
const (
	EgressLevelNone   = "none"
	EgressLevelLocked = "locked"
	EgressLevelOpen   = "open"
)

const (
	// EgressConfMount — точка ro-mount'а каталога политики в контейнере
	// прокси. Baked /etc/squid/squid.conf образа — include этого файла.
	EgressConfMount = "/etc/squid/godpack"
	// egressPolicyFile — имя файла сгенерированной политики (в ConfDir
	// на хосте и в EgressConfMount в контейнере).
	egressPolicyFile = "policy.conf"
	// egressPolicyTmp — временный файл для parse ДО подмены (тот же
	// каталог: rename атомарен внутри одной ФС).
	egressPolicyTmp = "policy.conf.new"
	// egressPolicyGood — последний успешно применённый конфиг (last-good).
	egressPolicyGood = "policy.conf.last-good"
)

// DefaultGatewayPort — порт gateway LiteLLM на хосте (конъюнктивный ACL:
// домен И порт). Константа топологии (была зашита в squid.conf
// образа); конфигурации пока нет — P0 проверял именно :4000.
const DefaultGatewayPort = 4000

// DefaultLockedAllowlist — curated allowlist уровня locked (проверен
// P0-пробами 2026-11-23: npm view, git ls-remote, api telegram — 200).
// Ведущая точка — синтаксис squid dstdomain «домен и все поддомены».
var DefaultLockedAllowlist = []string{
	"api.telegram.org",
	"github.com",
	".githubusercontent.com",
	"registry.npmjs.org",
	"pypi.org",
	"files.pythonhosted.org",
}

// EgressRule — per-session ACL-группа: src-IP контейнера → уровень.
type EgressRule struct {
	Session string   // имя сессии (в acl-имя попадает санитизированным)
	Level   string   // none|locked|open
	IP      string   // src IP контейнера в сети агентов
	Allow   []string // per-session доп.домены locked-allowlist
}

// SquidPolicy — вход рендерера: топология + правила. Рендер
// детерминирован (правила сортируются по имени сессии, домены
// дедуплицируются): одинаковая политика = одинаковый конфиг = один hash,
// reconciler пропускает no-op применения по hash.
type SquidPolicy struct {
	Port        int      // http_port squid; 0 = DefaultEgressPort
	GatewayHost string   // хост gateway LiteLLM (host.docker.internal)
	GatewayPort int      // порт gateway; 0 = без gateway-правила
	AllowExtra  []string // глобальное расширение locked-allowlist (container.egress_allow)
	Rules       []EgressRule
}

// RenderSquidPolicy — полный squid.conf из политики (чистая функция).
// Включает базовые директивы (dns_v4_first, http_port, access_log, cache
// deny), чтобы файл был самодостаточен для `squid -k parse -f` (P0
// проверял parse именно полного сгенерированного конфига).
//
// Порядок http_access (важен!): gateway → deny localnet → per-session
// (locked: домены И безопасные порты; open: всё) → deny all. У сессий
// уровня none правила нет — они падают в deny all, как и неизвестные
// src-IP (implicit deny).
func RenderSquidPolicy(p SquidPolicy) (string, error) {
	port := p.Port
	if port <= 0 {
		port = DefaultEgressPort
	}
	gwHost := p.GatewayHost
	if gwHost == "" {
		gwHost = "host.docker.internal"
	}
	var b strings.Builder
	b.WriteString("# godpack egress policy — СГЕНЕРИРОВАНО.\n")
	b.WriteString("# Не редактировать: reconciler пересоздаёт файл при каждом применении.\n\n")
	// host.docker.internal отдаёт AAAA первым — без dns_v4_first squid
	// висел на IPv6 до таймаута (P0 грабля 1). На squid 6.x директива
	// формально obsolete (косметический WARNING при parse, exit 0) —
	// эмпирика P0 важнее changelog.
	b.WriteString("dns_v4_first on\n\n")
	fmt.Fprintf(&b, "http_port %d\n\n", port)
	// Gateway LiteLLM на хосте — единственный разрешённый адресат на host
	// loopback. ACL конъюнктивен: домен И порт И путь (аудит
	// beta r3 L-1): контейнеру положены только инференс-роуты /v1/*, а не
	// управляющая поверхность шлюза (/ui, /key*, /model*, /sso, /routes,
	// /openapi.json). Порт plain HTTP — squid видит путь в request-URI.
	fmt.Fprintf(&b, "acl gateway dstdomain %s\n", gwHost)
	if p.GatewayPort > 0 {
		fmt.Fprintf(&b, "acl gateway_port port %d\n", p.GatewayPort)
		b.WriteString("acl gateway_paths urlpath_regex ^/v1/\n")
	}
	// Приватные/loopback/link-local адресаты — deny (LAN, сервисы хоста,
	// metadata 169.254.x). Правило стоит ПОСЛЕ gateway: gateway живёт на
	// приватном адресе и должен матчиться раньше.
	b.WriteString("\nacl localnet dst 10.0.0.0/8\n")
	b.WriteString("acl localnet dst 172.16.0.0/12\n")
	b.WriteString("acl localnet dst 192.168.0.0/16\n")
	b.WriteString("acl localnet dst 127.0.0.0/8\n")
	b.WriteString("acl localnet dst 169.254.0.0/16\n")
	b.WriteString("acl localnet dst ::1\n")
	b.WriteString("acl localnet dst fc00::/7\n")
	b.WriteString("\nacl safe_webports port 80 443\n")

	// locked-allowlist: curated дефолт + глобальные доп.домены.
	sharedAllow := dedupDomains(append(append([]string(nil), DefaultLockedAllowlist...), p.AllowExtra...))
	fmt.Fprintf(&b, "\nacl locked_domains dstdomain %s\n", strings.Join(sharedAllow, " "))

	// Per-session src-группы + per-session расширения locked-allowlist.
	// Сортировка по имени сессии — детерминизм конфига (стабильный hash).
	rules := append([]EgressRule(nil), p.Rules...)
	sort.Slice(rules, func(i, j int) bool { return rules[i].Session < rules[j].Session })
	type rendered struct {
		acl   string
		level string
		ip    string
		extra []string
	}
	var rs []rendered
	seen := map[string]bool{}
	for _, r := range rules {
		switch r.Level {
		case EgressLevelNone:
			continue // правила нет — implicit deny all в конце
		case EgressLevelLocked, EgressLevelOpen:
		default:
			return "", fmt.Errorf("container: session %q: неизвестный egress level %q", r.Session, r.Level)
		}
		if r.IP == "" {
			return "", fmt.Errorf("container: session %q: пустой IP для src-ACL", r.Session)
		}
		acl := "sess_" + SafeName(r.Session)
		if seen[acl] {
			return "", fmt.Errorf("container: acl-имя %q не уникально (сессия %q)", acl, r.Session)
		}
		seen[acl] = true
		rs = append(rs, rendered{acl: acl, level: r.Level, ip: r.IP, extra: dedupDomains(r.Allow)})
	}
	if len(rs) > 0 {
		b.WriteString("\n# per-session src-группы (reconciler следит за IP контейнеров)\n")
	}
	for _, rr := range rs {
		fmt.Fprintf(&b, "acl %s src %s/32\n", rr.acl, rr.ip)
		if rr.level == EgressLevelLocked && len(rr.extra) > 0 {
			all := dedupDomains(append(append([]string(nil), sharedAllow...), rr.extra...))
			fmt.Fprintf(&b, "acl %s_domains dstdomain %s\n", rr.acl, strings.Join(all, " "))
		}
	}

	b.WriteString("\n# Порядок правил важен: gateway → deny localnet → per-session → deny all.\n")
	if p.GatewayPort > 0 {
		b.WriteString("http_access allow gateway gateway_port gateway_paths\n")
	}
	b.WriteString("http_access deny localnet\n")
	for _, rr := range rs {
		switch rr.level {
		case EgressLevelLocked:
			acl := "locked_domains"
			if len(rr.extra) > 0 {
				acl = rr.acl + "_domains"
			}
			fmt.Fprintf(&b, "http_access allow %s %s safe_webports\n", rr.acl, acl)
		case EgressLevelOpen:
			fmt.Fprintf(&b, "http_access allow %s\n", rr.acl)
		}
	}
	b.WriteString("http_access deny all\n")

	// access_log в stdout/stderr нельзя (запись от proxy-user, FATAL —
	// P0 грабля 4). Каталог монтируется на хост (наблюдаемость).
	b.WriteString("\naccess_log daemon:/var/log/squid/access.log squid\n")
	// Прокси — фильтр, не кэш.
	b.WriteString("cache deny all\n")
	return b.String(), nil
}

// dedupDomains — дедупликация доменов с сохранением порядка.
func dedupDomains(in []string) []string {
	seen := map[string]bool{}
	out := in[:0:0]
	for _, d := range in {
		d = strings.TrimSpace(d)
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	return out
}

// SquidPolicyHash — стабильный хэш сгенерированного конфига: reconciler
// сравнивает его с применённым и пропускает no-op применения.
func SquidPolicyHash(conf string) string {
	sum := sha1.Sum([]byte(conf))
	return hex.EncodeToString(sum[:6])
}

// PolicyFilePath — host-путь активного файла политики.
func (e EgressSpec) PolicyFilePath() string {
	return filepath.Join(e.ConfDir, egressPolicyFile)
}

// EnsurePolicyFile — bootstrap-политика до первого reconcile: без файла
// include в squid.conf не резолвится и прокси не стартует. Bootstrap =
// политика без per-session правил: gateway доступен (агенты достают LLM),
// остальное deny (fail-closed, reconciler применит реальные уровни).
// Идемпотентно: существующий файл не перезаписывается.
func (e EgressSpec) EnsurePolicyFile(policy SquidPolicy) error {
	e = e.WithDefaults()
	if e.ConfDir == "" {
		return nil
	}
	if err := os.MkdirAll(e.ConfDir, 0o755); err != nil {
		return fmt.Errorf("container: mkdir egress confdir %s: %w", e.ConfDir, err)
	}
	cur := e.PolicyFilePath()
	if _, err := os.Stat(cur); err == nil {
		return nil
	}
	conf, err := RenderSquidPolicy(policy)
	if err != nil {
		return err
	}
	if err := os.WriteFile(cur, []byte(conf), 0o644); err != nil {
		return fmt.Errorf("container: bootstrap policy %s: %w", cur, err)
	}
	return nil
}

// ApplySquidPolicy — применить сгенерированный конфиг к живому прокси
// : временный файл → `squid -k parse` в контейнере →
// атомарная подмена rename'ом (внутри одного каталога ФС) →
// `squid -k reconfigure`. Parse/reconfigure не рвут живые CONNECT
// (P0-проба 1). Ошибка parse → временный файл удалён, активный конфиг не
// тронут. Ошибка reconfigure → откат на last-good (повторный reconfigure
// best-effort). При успехе активный конфиг становится last-good.
func ApplySquidPolicy(spec EgressSpec, conf string) error {
	spec = spec.WithDefaults()
	if spec.ConfDir == "" {
		return fmt.Errorf("container: egress policy требует ConfDir в спеке прокси")
	}
	if err := os.MkdirAll(spec.ConfDir, 0o755); err != nil {
		return fmt.Errorf("container: mkdir egress confdir %s: %w", spec.ConfDir, err)
	}
	tmp := filepath.Join(spec.ConfDir, egressPolicyTmp)
	cur := spec.PolicyFilePath()
	good := filepath.Join(spec.ConfDir, egressPolicyGood)
	if err := os.WriteFile(tmp, []byte(conf), 0o644); err != nil {
		return fmt.Errorf("container: write %s: %w", tmp, err)
	}
	// Parse временного файла ВНУТРИ контейнера (та же версия squid, те же
	// пути include). Каталог смонтирован ro — чтения достаточно.
	parseOut, err := dockerCmd("exec", spec.Name, "squid", "-k", "parse",
		"-f", EgressConfMount+"/"+egressPolicyTmp)
	if err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("container: squid -k parse: %w (%s) — активный конфиг не изменён",
			err, strings.TrimSpace(string(parseOut)))
	}
	if err := os.Rename(tmp, cur); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("container: подмена policy: %w", err)
	}
	reOut, err := dockerCmd("exec", spec.Name, "squid", "-k", "reconfigure")
	if err != nil {
		// last-good: вернуть последний заведомо рабочий конфиг.
		if data, rerr := os.ReadFile(good); rerr == nil {
			_ = os.WriteFile(cur, data, 0o644)
			_, _ = dockerCmd("exec", spec.Name, "squid", "-k", "reconfigure")
		}
		return fmt.Errorf("container: squid -k reconfigure: %w (%s) — откат на last-good",
			err, strings.TrimSpace(string(reOut)))
	}
	if err := copyFile(cur, good); err != nil {
		return fmt.Errorf("container: last-good snapshot: %w", err)
	}
	return nil
}

// copyFile — байтовая копия (last-good snapshot); маленькие конфиги.
func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o644)
}
